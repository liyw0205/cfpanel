package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerDeleteLifecycleAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID, name := strings.Repeat("a", 32), "delete-fixture"
	tag, etag, expectedToken := strings.Repeat("b", 32), "original-etag", "global-delete-fixture"
	visible, listFailed, writes, mode := true, false, 0, ""
	recordPath := apps.RecordPath("legacy", "workers", name)
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedToken {
			t.Error("wrong effective token")
			w.WriteHeader(403)
			return
		}
		send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
		prefix := "/accounts/" + accountID + "/workers"
		script := prefix + "/scripts/" + name
		service := prefix + "/services/" + name
		switch {
		case r.Method == "DELETE" && r.URL.Path == script:
			writes++
			if r.URL.Query().Get("force") != "false" {
				t.Error("force deletion")
			}
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if err != nil || parseErr != nil || record.DeleteIntent == nil || record.DeleteIntent.Tag != tag || record.DeleteIntent.Plan == nil || record.Schema != 9 || a.Config().SchemaVersion != 23 {
				t.Error("missing durable identity/intent/schema before DELETE")
			}
			switch mode {
			case "reject":
				w.WriteHeader(403)
			case "unknown":
				w.WriteHeader(503)
			case "lost":
				visible = false
				w.WriteHeader(503)
			case "unreadable":
				visible, listFailed = false, true
				w.WriteHeader(204)
			default:
				visible = false
				w.WriteHeader(204)
			}
		case r.Method != "GET":
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		case r.URL.Path == prefix+"/scripts":
			if listFailed {
				w.WriteHeader(403)
				return
			}
			items := []map[string]any{}
			if visible {
				items = append(items, map[string]any{"id": name, "tag": tag, "etag": etag, "has_modules": true})
			}
			send(items)
		case r.URL.Path == script+"/settings":
			send(map[string]any{"compatibility_date": "2026-12-01", "bindings": []any{map[string]any{"name": "DATA", "type": "kv_namespace", "namespace_id": strings.Repeat("d", 32)}, map[string]any{"name": "SECRET", "type": "secret_text", "text": "must-not-leak-secret"}}})
		case r.URL.Path == script+"/content/v2":
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("cf-entrypoint", "worker.js")
			_, _ = w.Write([]byte("export default { fetch() { return new Response('fixture') } }"))
		case r.URL.Path == service:
			environments := []any{map[string]string{"environment": "production"}}
			if mode == "environment" {
				environments = append(environments, map[string]string{"environment": "staging"})
			}
			send(map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": map[string]string{"id": name, "tag": tag, "etag": etag}}, "environments": environments})
		case r.URL.Path == service+"/environments/production/routes":
			if mode == "route-partial" {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}, "result_info": map[string]int{"total_count": 1}})
				return
			}
			items := []map[string]any{}
			if mode == "routes" {
				items = append(items, map[string]any{"id": strings.Repeat("c", 32), "pattern": "example.com/*", "script": name, "zone_name": "example.com"})
			}
			send(items)
		case r.URL.Path == prefix+"/domains":
			items := []any{}
			if mode == "domain" {
				items = append(items, map[string]string{"id": strings.Repeat("f", 32), "hostname": "example.com", "zone_id": strings.Repeat("e", 32), "zone_name": "example.com", "service": name, "environment": "production"})
			}
			send(items)
		case r.URL.Path == prefix+"/durable_objects/namespaces":
			if mode == "do-unreadable" {
				w.WriteHeader(403)
				return
			}
			items := []map[string]string{}
			if mode == "do" {
				items = append(items, map[string]string{"id": strings.Repeat("e", 32), "script": name, "class": "Store", "name": "fixture-data"})
			}
			send(items)
		case r.URL.Path == script+"/references":
			incoming := []any{}
			if mode == "dependent" {
				incoming = append(incoming, map[string]string{"name": "SERVICE", "service": "other-worker", "environment": "production"})
			}
			send(map[string]any{"services": map[string]any{"incoming": incoming, "outgoing": []any{}}})
		case r.URL.Path == prefix+"/tails/by-consumer/"+name:
			send([]any{})
		case r.URL.Path == script+"/subdomain":
			send(map[string]bool{"enabled": true, "previews_enabled": false})
		case r.URL.Path == prefix+"/subdomain":
			send(map[string]string{"subdomain": "fixture-account"})
		default:
			t.Errorf("unexpected read %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, expectedToken, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	expectedToken = "override-delete-fixture"
	if err := a.Apps.Configure(ctx, "legacy", accountID, expectedToken, "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	adopt := func() {
		t.Helper()
		worker, err := a.Apps.RefreshWorker(ctx, "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, worker.Worker.Fingerprint); err != nil {
			t.Fatal(err)
		}
	}
	adopt()
	base := "/api/apps/accounts/legacy/workers/" + name + "/deletion"
	submit := func(action string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", base+"/"+action, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	read := func() apps.WorkerDeleteSnapshot {
		t.Helper()
		response := call(s, "GET", base, "", cookie, "", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), "must-not-leak-secret") || strings.Contains(response.Body.String(), expectedToken) {
			t.Fatalf("unsafe preview %d %s", response.Code, response.Body)
		}
		var snapshot apps.WorkerDeleteSnapshot
		if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	request := func(snapshot apps.WorkerDeleteSnapshot) apps.WorkerDeleteRequest {
		return apps.WorkerDeleteRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Preview.Fingerprint}
	}
	if response := call(s, "GET", base, "", nil, "", ""); response.Code != 401 {
		t.Fatal("unauthenticated preview")
	}
	if response := call(s, "POST", base+"/delete", `{}`, cookie, "", "http://panel.test"); response.Code != 403 {
		t.Fatal("missing csrf accepted")
	}
	if response := call(s, "POST", base+"/delete", `{}`, cookie, csrf, "http://panel.test"); response.Code != 400 {
		t.Fatal("missing confirmation accepted")
	}
	for _, blocked := range []string{"routes", "route-partial", "domain", "environment", "do", "do-unreadable", "dependent"} {
		mode = blocked
		if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" {
			t.Fatal(task)
		}
		snapshot := read()
		if len(snapshot.Preview.Blockers) == 0 {
			t.Fatal("unsafe preview not blocked", blocked)
		}
		if task := submit("delete", request(snapshot)); task.State != "failed" || writes != 0 {
			t.Fatal("unsafe deletion executed", blocked, task)
		}
	}
	mode = ""
	if task := submit("refresh", map[string]bool{"automatic": false}); task.State != "succeeded" {
		t.Fatal(task)
	}
	clean := read()
	if len(clean.Preview.Blockers) != 0 || len(clean.Preview.Preserved) != 1 || clean.Preview.Dev == nil {
		t.Fatal(clean)
	}
	etag = "externally-changed"
	if task := submit("delete", request(clean)); task.State != "failed" || writes != 0 {
		t.Fatal("stale preview deleted", task)
	}
	_ = submit("refresh", map[string]bool{"automatic": false})
	mode = "reject"
	if task := submit("delete", request(read())); task.State != "failed" || writes != 1 || read().Record.DeleteIntent != nil {
		t.Fatal("explicit rejection not released", task)
	}
	mode = "unknown"
	if task := submit("delete", request(read())); task.State != "partial" || task.Result["verifyRequired"] != true || writes != 2 || read().Record.DeleteIntent == nil {
		t.Fatal("unknown deletion not locked", task)
	}
	unresolved := read()
	if task := submit("delete", request(unresolved)); task.State != "failed" || writes != 2 {
		t.Fatal("unknown deletion replayed", task)
	}
	if err := a.Apps.ForgetWorker(ctx, "legacy", name, unresolved.Record.Revision); !errors.Is(err, apps.ErrDeletePending) {
		t.Fatal("forget bypassed deletion", err)
	}
	if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, unresolved.Record.Fingerprint); !errors.Is(err, apps.ErrDeletePending) {
		t.Fatal("adoption bypassed deletion", err)
	}
	if _, err := a.Apps.ReadWorkerEditor(ctx, "legacy", name); !errors.Is(err, apps.ErrDeletePending) {
		t.Fatal("editor bypassed deletion", err)
	}
	access := call(s, "POST", "/api/apps/accounts/legacy/workers/"+name+"/access/workers-dev/configure", `{"confirmName":"`+name+`","revision":`+strconv.FormatInt(unresolved.Record.Revision, 10)+`,"fingerprint":"`+strings.Repeat("f", 64)+`","enabled":false,"previews":false}`, cookie, csrf, "http://panel.test")
	var accessTask tasks.Task
	_ = json.Unmarshal(access.Body.Bytes(), &accessTask)
	if access.Code != 202 || waitForTask(t, a.Tasks, accessTask.ID).State != "failed" || writes != 2 {
		t.Fatal("access bypassed deletion")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.20.0")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := a.ValidateBackup(packed)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal(err)
	}
	record, err := apps.ParseRecord(recordPath, restored[recordPath])
	if err != nil || record.DeleteIntent == nil || record.DeleteIntent.Tag != tag {
		t.Fatal("backup lost deletion identity", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 9
	files["config.json"], _ = json.Marshal(cfg)
	oldSchema, _ := backup.Pack(files, "v0.19.0")
	if _, err := a.ValidateBackup(oldSchema); err == nil {
		t.Fatal("delete intent accepted under old schema")
	}
	tag, etag, mode = strings.Repeat("c", 32), "replacement-etag", ""
	_ = submit("refresh", map[string]bool{"automatic": false})
	if snapshot := read(); snapshot.Outcome != "replaced" || snapshot.Record.DeleteIntent == nil || writes != 2 {
		t.Fatal("replacement was acted on", snapshot)
	}
	if task := submit("acknowledge", request(read())); task.State != "succeeded" || read().Record.DeleteIntent != nil || writes != 2 {
		t.Fatal("local acceptance changed remote", task)
	}
	_ = submit("refresh", map[string]bool{"automatic": false})
	mode = "lost"
	if task := submit("delete", request(read())); task.State != "succeeded" || task.Result["deleted"] != true || writes != 3 {
		t.Fatal("lost response not verified read-only", task)
	}
	if _, err := a.Store.Read(recordPath, 64<<10); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted record remained", err)
	}
	visible, mode = true, ""
	adopt()
	_ = submit("refresh", map[string]bool{"automatic": false})
	mode = "unreadable"
	if task := submit("delete", request(read())); task.State != "partial" || read().Record.DeleteIntent == nil || writes != 4 {
		t.Fatal("unreadable list released deletion", task)
	}
	// Reloading a manager after interruption reads the intent, not a cached task.
	reloaded := apps.New(a.Store, a.Accounts)
	reloaded.Client = a.Apps.Client
	if snapshot, err := reloaded.CachedWorkerDelete("legacy", name); err != nil || snapshot.Record.DeleteIntent == nil || !snapshot.CacheMiss {
		t.Fatal("restart lost durable deletion", snapshot, err)
	}
	listFailed = false
	if snapshot, err := reloaded.RefreshWorkerDelete(ctx, "legacy", name); err != nil || snapshot.Outcome != "absent" || snapshot.Record != nil || writes != 4 {
		t.Fatal("restart recovery not read-only", snapshot, err)
	}
}
