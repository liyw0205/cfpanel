package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestQueueOperationsLifecycleRecoveryAndProtection(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx, account := context.Background(), strings.Repeat("a", 32)
	base := "/api/apps/accounts/legacy/queues"
	mode, writes := "success", 0
	queues := map[string]map[string]any{}
	var credential cloudflareapi.TokenCredential
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-queue-admin" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/") {
			t.Error("scope/token")
			w.WriteHeader(403)
			return
		}
		respond := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") || strings.HasSuffix(r.URL.Path, "/pages/projects") {
			respond([]any{})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/consumers") {
			respond([]any{})
			return
		}
		if r.Method == "POST" || r.Method == "PATCH" || r.Method == "DELETE" {
			writes++
			data, err := a.Store.Read(apps.QueueOperationPath("legacy"), 1<<20)
			file, parseErr := apps.ParseQueueOperationFile(apps.QueueOperationPath("legacy"), data)
			if err != nil || parseErr != nil || len(file.Items) == 0 || file.Items[len(file.Items)-1].Status != "pending" || a.Config().SchemaVersion != 39 {
				t.Error("write preceded durable intent/schema")
			}
			if mode == "denied" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
		}
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if r.Method == "POST" {
			var body struct {
				Name         string                      `json:"queue_name"`
				Jurisdiction string                      `json:"jurisdiction"`
				Settings     cloudflareapi.QueueSettings `json:"settings"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id = fmt.Sprintf("%032x", writes)
			settings := cloudflareapi.QueueSettings{}
			delay, retention, paused := 0, 86400, false
			settings.DeliveryDelay = &delay
			settings.MessageRetentionPeriod = &retention
			settings.DeliveryPaused = &paused
			settings = cloudflareapi.MergeQueueSettings(settings, body.Settings)
			queues[id] = map[string]any{"queue_id": id, "queue_name": body.Name, "jurisdiction": body.Jurisdiction, "created_on": time.Now().UTC().Format(time.RFC3339Nano), "settings": settings, "producers_total_count": 0, "consumers_total_count": 0, "producers": []any{}, "consumers": []any{}}
			if mode == "lost-create" {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			respond(queues[id])
			return
		}
		if id == "queues" {
			if mode == "token-drift" {
				changed := credential
				changed.Token, changed.Revision = "fixture-changed-admin", changed.Revision+1
				if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, changed); err != nil {
					t.Error(err)
				}
			}
			items := []any{}
			for _, queue := range queues {
				items = append(items, queue)
			}
			respond(items)
			return
		}
		queue, ok := queues[id]
		if !ok {
			if mode == "lost-delete" {
				w.WriteHeader(503)
			} else {
				w.WriteHeader(404)
			}
			_, _ = w.Write([]byte(`{"success":false}`))
			return
		}
		if r.Method == "PATCH" {
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body) != 1 || body["settings"] == nil {
				t.Error("patch overwrote other fields")
			}
			var settings cloudflareapi.QueueSettings
			_ = json.Unmarshal(body["settings"], &settings)
			queue["settings"] = settings
			if mode == "lost-update" {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
		}
		if r.Method == "DELETE" {
			delete(queues, id)
			if mode == "lost-delete" {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			respond(nil)
			return
		}
		respond(queue)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", account, "fixture-queue-admin", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.ReadJSON(cloudflareapi.GlobalTokenPath, &credential); err != nil {
		t.Fatal(err)
	}
	submit := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submit %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := func(name string) tasks.Task {
		return submit(base, apps.QueueCreateRequest{Provider: "workers", Name: name, ConfirmName: name})
	}
	if response := call(s, "POST", base, `{"provider":"workers","name":"jobs","confirmName":"jobs"}`, nil, "", "http://panel.test"); response.Code != 401 || writes != 0 {
		t.Fatal("anonymous write")
	}
	hook := a.Apps.BeforeQueueWrite
	a.Apps.BeforeQueueWrite = func() error { return errors.New("fixture schema upgrade failure") }
	if task := create("jobs"); task.State != "failed" || writes != 0 {
		t.Fatal("schema failure reached queue creation", task)
	}
	a.Apps.BeforeQueueWrite = hook
	mode = "token-drift"
	if task := create("jobs"); task.State != "failed" || writes != 0 {
		t.Fatal("changed Token reached queue creation", task)
	}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	mode = "success"
	created := create("jobs")
	if created.State != "succeeded" || created.Result["queueVerified"] != true || writes != 1 {
		t.Fatal("create", created)
	}
	file, err := a.Apps.ListQueueOperations("legacy")
	if err != nil || len(file.Owned) != 1 {
		t.Fatal("ownership missing", err)
	}
	id := file.Owned[0].QueueID
	read := func() cloudflareapi.Queue {
		t.Helper()
		value, err := a.Apps.ReadQueues(ctx, "legacy", "workers", id)
		if err != nil {
			t.Fatal(err)
		}
		return value.Items[0]
	}
	queue := read()
	delay, retention, paused := 0, 60, true
	request := apps.QueueUpdateRequest{Provider: "workers", ConfirmName: "jobs", Fingerprint: queue.Fingerprint, Settings: cloudflareapi.QueueSettings{DeliveryDelay: &delay, MessageRetentionPeriod: &retention, DeliveryPaused: &paused}}
	originalSettings := queues[id]["settings"]
	queues[id]["settings"] = map[string]any{"delivery_delay": 0, "future_setting": "never-forward"}
	if task := submit(base+"/"+id+"/update", request); task.State != "failed" || writes != 1 {
		t.Fatal("unknown queue settings overwritten", task)
	}
	queues[id]["settings"] = originalSettings
	if task := submit(base+"/"+id+"/update", request); task.State != "failed" || writes != 1 {
		t.Fatal("retention reduction without confirmation", task)
	}
	request.ConfirmRetentionLoss = true
	if task := submit(base+"/"+id+"/update", request); task.State != "succeeded" || task.Result["queueVerified"] != true || writes != 2 {
		t.Fatal("update", task)
	}
	if task := submit(base+"/"+id+"/update", request); task.State != "failed" || writes != 2 {
		t.Fatal("stale fingerprint allowed", task)
	}
	queue = read()
	mode = "lost-update"
	paused = false
	request.Fingerprint = queue.Fingerprint
	request.Settings = cloudflareapi.QueueSettings{DeliveryPaused: &paused}
	lost := submit(base+"/"+id+"/update", request)
	if lost.State != "failed" || lost.Result["verifyRequired"] != true || writes != 3 {
		t.Fatal("lost update", lost)
	}
	if task := submit(base+"/"+id+"/update", request); task.State != "failed" || writes != 3 {
		t.Fatal("unknown replay", task)
	}
	if err := a.Apps.HasPendingResourceCreates(); err == nil {
		t.Fatal("pending queue not protecting restore")
	}
	mode = "success"
	resolved := submit(base+"/operations/resolve", apps.QueueResolution{IntentID: lost.ID, ConfirmName: "jobs"})
	if resolved.State != "succeeded" || resolved.Result["queueVerified"] != true || writes != 3 {
		t.Fatal("read-only recovery", resolved)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := backup.Pack(files, "v0.61.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(archive); err != nil {
		t.Fatal("backup rejected", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 38
	files["config.json"], _ = json.Marshal(cfg)
	oldArchive, err := backup.Pack(files, "v0.60.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(oldArchive); err == nil {
		t.Fatal("old schema accepted queue journal")
	}
	if err := a.Store.Remove(apps.QueueOperationPath("legacy")); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, archive); err != nil {
		t.Fatal("queue backup restore failed", err)
	}
	file, err = a.Apps.ListQueueOperations("legacy")
	if err != nil || len(file.Owned) != 1 || file.Owned[0].QueueID != id || writes != 3 {
		t.Fatal("local restore lost ownership or mutated cloud", file, err)
	}
	preview, err := a.Apps.PreviewQueueDelete(ctx, "legacy", "workers", id)
	if err != nil || len(preview.Blockers) != 0 || !preview.ScanComplete {
		t.Fatal("delete preview", preview, err)
	}
	queues[id]["producers_total_count"] = 1
	blocked, err := a.Apps.PreviewQueueDelete(ctx, "legacy", "workers", id)
	if err != nil || len(blocked.Blockers) == 0 {
		t.Fatal("associated deletion allowed", err)
	}
	queues[id]["producers_total_count"] = 0
	mode = "lost-delete"
	deleted := submit(base+"/"+id+"/delete", apps.QueueUpdateRequest{Provider: "workers", ConfirmName: "jobs", Fingerprint: preview.Fingerprint, ConfirmDataLoss: true})
	if deleted.State != "failed" || deleted.Result["verifyRequired"] != true || writes != 4 || len(queues) != 0 {
		t.Fatal("unknown delete", deleted)
	}
	file, err = a.Apps.ListQueueOperations("legacy")
	if err != nil || len(file.Owned) != 1 || file.Items[len(file.Items)-1].Status != "pending" {
		t.Fatal("unknown delete lost intent/ownership", file, err)
	}
	mode = "success"
	resolvedDelete := submit(base+"/operations/resolve", apps.QueueResolution{IntentID: deleted.ID, ConfirmName: "jobs"})
	if resolvedDelete.State != "succeeded" || resolvedDelete.Result["queueDeleted"] != true || writes != 4 {
		t.Fatal("delete recovery replayed remote write", resolvedDelete)
	}
	mode = "lost-create"
	unknown := create("uncertain")
	if unknown.State != "failed" || writes != 5 {
		t.Fatal("unknown create", unknown)
	}
	if task := create("uncertain"); task.State != "failed" || writes != 5 {
		t.Fatal("unknown create replay", task)
	}
	mode = "success"
	check := submit(base+"/operations/resolve", apps.QueueResolution{IntentID: unknown.ID, ConfirmName: "uncertain"})
	if check.State != "succeeded" || check.Result["verifyRequired"] != true || writes != 5 {
		t.Fatal("candidate query", check)
	}
	candidate := ""
	for key := range queues {
		candidate = key
	}
	accepted := submit(base+"/operations/resolve", apps.QueueResolution{IntentID: unknown.ID, ConfirmName: "uncertain", CandidateID: candidate})
	if accepted.State != "succeeded" || accepted.Result["accepted"] != true || writes != 5 {
		t.Fatal("candidate accept", accepted)
	}
	file, err = a.Apps.ListQueueOperations("legacy")
	if err != nil || len(file.Owned) != 0 {
		t.Fatal("same-name candidate got deletion ownership", err)
	}
	preview, err = a.Apps.PreviewQueueDelete(ctx, "legacy", "workers", candidate)
	if err != nil || len(preview.Blockers) == 0 {
		t.Fatal("unowned delete allowed", err)
	}
	mode = "denied"
	denied := create("rejected")
	file, err = a.Apps.ListQueueOperations("legacy")
	if denied.State != "failed" || denied.Result["verifyRequired"] != false || err != nil || file.Items[len(file.Items)-1].Status != "rejected" || writes != 6 {
		t.Fatal("definite rejection kept pending intent", denied, file, err)
	}
}
