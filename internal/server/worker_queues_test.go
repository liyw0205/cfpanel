package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerQueuesCreateEditUnbindAndReadOnlyRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx, account, queueID, nextID := context.Background(), strings.Repeat("c", 32), strings.Repeat("b", 32), strings.Repeat("d", 32)
	base, statePath := "/api/apps/accounts/legacy/workers", apps.RecordPath("legacy", "workers", "producer")
	version, writes, mode := 0, 0, "success"
	source, bindings := "export default {}", []map[string]string{}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-queue-token" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/") {
			t.Error("wrong scope/token")
			w.WriteHeader(403)
			return
		}
		if strings.Contains(r.URL.Path, "/queues/") {
			if r.Method != http.MethodGet {
				t.Error("queue or messages mutated")
				w.WriteHeader(405)
				return
			}
			if mode == "denied" {
				w.WriteHeader(403)
				return
			}
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			name := "jobs"
			if id == nextID {
				name = "next-jobs"
			}
			if mode == "renamed" {
				name = "renamed"
			}
			if id != queueID && id != nextID {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": cloudflareapi.Queue{ID: id, Name: name}})
			return
		}
		if r.Method == http.MethodPut {
			writes++
			data, err := a.Store.Read(statePath, 64<<10)
			record, parseErr := apps.ParseRecord(statePath, data)
			if err != nil || parseErr != nil || record.Schema != 19 || record.Status != "deploying" || a.Config().SchemaVersion != 38 {
				t.Error("write preceded durable schema-protected intent")
			}
			if version > 0 {
				if r.URL.Query().Get("bindings_inherit") != "strict" {
					t.Error("strict inheritance missing")
				}
				if _, err := a.Apps.ReadWorkerHistory("legacy", "producer", record.TaskID); err != nil {
					t.Error("write preceded snapshot", err)
				}
			}
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, err := reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			var metadata struct {
				Bindings []map[string]string `json:"bindings"`
			}
			if json.NewDecoder(part).Decode(&metadata) != nil {
				t.Error("invalid metadata")
				return
			}
			old := map[string]map[string]string{}
			for _, item := range bindings {
				old[item["name"]] = item
			}
			bindings = nil
			for _, item := range metadata.Bindings {
				if item["queue_id"] != "" || item["queueId"] != "" {
					t.Error("local ID sent in undocumented upload field")
				}
				if item["type"] == "inherit" {
					item = old[item["name"]]
				}
				bindings = append(bindings, item)
			}
			part, err = reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			body, _ := io.ReadAll(part)
			source = string(body)
			version++
			if mode == "lost" {
				w.WriteHeader(503)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Error("unexpected mutation")
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			items := []map[string]any{}
			if version > 0 {
				items = append(items, map[string]any{"id": "producer", "etag": fmt.Sprint(version), "has_modules": true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
		case strings.HasSuffix(r.URL.Path, "/settings"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"compatibility_date": "2026-01-01", "bindings": bindings}})
		case strings.HasSuffix(r.URL.Path, "/versions"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
		default:
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("cf-entrypoint", "index.js")
			_, _ = io.WriteString(w, source)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", account, "fixture-queue-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	submit := func(url string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, url, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := map[string]any{"name": "producer", "confirmName": "producer", "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: queueID}}}
	for _, denied := range []string{"denied", "renamed"} {
		mode = denied
		if task := submit(base, create); task.State != "failed" || writes != 0 {
			t.Fatal("unverified queue reached upload", task)
		}
	}
	data, _ := json.Marshal(create)
	response := callWithKey(s, http.MethodPost, base, string(data), cookie, csrf, "queue-create-key")
	var keyed tasks.Task
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &keyed) != nil {
		t.Fatal(response.Body)
	}
	waitForTask(t, a.Tasks, keyed.ID)
	for _, changed := range []cloudflareapi.UploadBinding{{Name: "JOBS", Type: "queue", QueueName: "next-jobs", QueueID: queueID}, {Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: nextID}} {
		create["bindings"] = []cloudflareapi.UploadBinding{changed}
		changedBody, _ := json.Marshal(create)
		if response := callWithKey(s, http.MethodPost, base, string(changedBody), cookie, csrf, "queue-create-key"); response.Code != 409 {
			t.Fatal("queue name/ID reused idempotency identity", response.Code)
		}
	}
	create["bindings"] = []cloudflareapi.UploadBinding{{Name: "JOBS", Type: "queue", QueueName: "jobs", QueueID: queueID}}
	mode = "success"
	hook := a.Apps.BeforeWorkerQueues
	a.Apps.BeforeWorkerQueues = func() error { return errors.New("fixture schema failure") }
	if task := submit(base, create); task.State != "failed" || writes != 0 {
		t.Fatal("schema failure reached upload")
	}
	a.Apps.BeforeWorkerQueues = hook
	if task := submit(base, create); task.State != "succeeded" || writes != 1 {
		t.Fatal("queue creation not verified", task)
	}
	data, _ = a.Store.Read(statePath, 64<<10)
	record, err := apps.ParseRecord(statePath, data)
	if err != nil || record.Intent.Bindings[0].QueueID != queueID {
		t.Fatal("queue identity not durable", err)
	}
	old := record
	old.Schema = 18
	data, _ = json.Marshal(old)
	if _, err := apps.ParseRecord(statePath, data); err == nil {
		t.Fatal("new intent accepted under old schema")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.60.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("backup rejected", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 37
	files["config.json"], _ = json.Marshal(cfg)
	packed, _ = backup.Pack(files, "v0.59.0")
	if _, err := a.ValidateBackup(packed); err == nil {
		t.Fatal("new queue state accepted under old config")
	}
	editor, err := a.Apps.ReadWorkerEditor(ctx, "legacy", "producer")
	if err != nil || !editor.Worker.Bindings[0].QueueEditable || editor.Worker.Bindings[0].QueueName != "jobs" {
		t.Fatal("queue editor missing", err)
	}
	request := apps.WorkerUpdateRequest{ConfirmName: "producer", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Queues: []cloudflareapi.WorkerQueueChange{{Name: "JOBS", Action: "set", QueueName: "next-jobs", QueueID: nextID}}}}
	mode = "lost"
	if task := submit(base+"/producer/update", request); task.State != "partial" || writes != 2 {
		t.Fatal("lost response reported success", task)
	}
	if task := submit(base+"/producer/update", request); task.State != "failed" || writes != 2 {
		t.Fatal("unknown write replayed")
	}
	mode = "renamed"
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "producer")
	if err != nil || snapshot.Record.Status != "unknown" || writes != 2 {
		t.Fatal("queue identity drift accepted", err)
	}
	mode = "success"
	snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", "producer")
	if err != nil || snapshot.Record.Status != "ready" || writes != 2 {
		t.Fatal("read-only recovery failed", err)
	}
	editor, err = a.Apps.ReadWorkerEditor(ctx, "legacy", "producer")
	if err != nil {
		t.Fatal(err)
	}
	request.Revision, request.Fingerprint = editor.Revision, editor.Fingerprint
	request.Queues = []cloudflareapi.WorkerQueueChange{{Name: "JOBS", Action: "delete"}}
	mode = "denied"
	if task := submit(base+"/producer/update", request); task.State != "succeeded" || writes != 3 || len(bindings) != 0 {
		t.Fatal("explicit unbind failed", task)
	}
}
