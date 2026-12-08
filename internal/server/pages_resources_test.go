package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesResourcesLifecycleAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	account, name, token := strings.Repeat("a", 32), "fixture", "fixture-pages-resource-token"
	kv, db := strings.Repeat("b", 32), "445e2955-951a-43f8-a35b-a4d0c8138f63"
	base, remote := "/api/apps/accounts/legacy/pages/"+name, "/accounts/"+account+"/pages/projects/"+name
	preview := map[string]any{"env_vars": map[string]any{"SECRET": map[string]any{"type": "secret_text", "value": "secret-must-not-leak"}}, "kv_namespaces": map[string]any{"KV": map[string]any{"namespace_id": kv}}, "custom": true}
	production := map[string]any{"env_vars": map[string]any{"PROD": map[string]any{"type": "plain_text", "value": "production-original"}}}
	writes, reads, mode, selected := 0, 0, "normal", "preview"
	var mu sync.Mutex
	project := func() map[string]any {
		return map[string]any{"id": "project-1", "name": name, "production_branch": "main", "uses_functions": true, "source": nil, "deployment_configs": map[string]any{"preview": preview, "production": production}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect effective token")
		}
		var result any
		switch {
		case r.Method == "GET" && r.URL.Path == "/accounts/"+account+"/pages/projects":
			result = []any{project()}
		case r.Method == "GET" && r.URL.Path == remote:
			if mode == "unreadable" {
				w.WriteHeader(503)
				return
			}
			result = project()
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/storage/kv/namespaces/"):
			reads++
			if mode == "missing" {
				w.WriteHeader(404)
				return
			}
			if mode == "drift" {
				preview["custom"] = "changed"
			}
			result = map[string]string{"id": kv, "title": "fixture KV"}
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/d1/database/"):
			reads++
			result = map[string]string{"uuid": db, "name": "fixture DB"}
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/r2/buckets/"):
			reads++
			if r.Header.Get("Cf-R2-Jurisdiction") != "" {
				t.Error("unexpected default R2 scope")
			}
			result = map[string]string{"name": "fixture-bucket", "jurisdiction": "default"}
		case r.Method == "PATCH" && r.URL.Path == remote:
			writes++
			data, err := a.Store.Read(apps.RecordPath("legacy", "pages", name), 64<<10)
			record, parseErr := apps.ParseRecord(apps.RecordPath("legacy", "pages", name), data)
			if err != nil || parseErr != nil || record.Schema != 11 || record.PagesConfigIntent == nil || !record.PagesConfigIntent.ResourceWrite || a.Config().SchemaVersion != 15 {
				t.Error("resource intent not durable before write", err, parseErr)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				return
			}
			var input map[string]map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || len(input["deployment_configs"]) != 1 {
				t.Error("invalid PATCH")
			}
			patch := input["deployment_configs"][selected]
			if patch == nil {
				t.Error("wrong environment")
			}
			env := preview
			if selected == "production" {
				env = production
			}
			for key, value := range patch {
				if key == "wrangler_config_hash" {
					env[key] = value
					continue
				}
				if key == "env_vars" || key == "custom" {
					t.Error("unmodified configuration resubmitted")
				}
				bindings, _ := env[key].(map[string]any)
				if bindings == nil {
					bindings = map[string]any{}
					env[key] = bindings
				}
				for name, value := range value.(map[string]any) {
					if value == nil {
						delete(bindings, name)
					} else {
						fields := value.(map[string]any)
						if key == "r2_buckets" && fields["jurisdiction"] == nil {
							delete(fields, "jurisdiction")
						}
						bindings[name] = fields
					}
				}
				if len(bindings) == 0 {
					delete(env, key)
				}
			}
			if mode == "lost" {
				w.WriteHeader(500)
				return
			}
			if mode == "accepted-unreadable" {
				mode = "unreadable"
			}
			result = project()
		default:
			t.Error("unexpected cloud operation", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", account, token, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	refresh := func() apps.PagesSnapshot {
		t.Helper()
		snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := refresh()
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	set := func(name, kind, id string) []map[string]any {
		return []map[string]any{{"name": name, "type": kind, "action": "set", "resource": id}}
	}
	request := func(resources []map[string]any) tasks.Task {
		t.Helper()
		current := refresh()
		body, _ := json.Marshal(map[string]any{"confirmName": name, "revision": current.Record.Revision, "fingerprint": current.Project.Fingerprint, "environment": selected, "resources": resources})
		response := call(s, "POST", base+"/config", string(body), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatal(response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	for _, failure := range []string{"missing", "drift"} {
		mode = failure
		if task := request(set("NEW", "kv_namespace", kv)); task.State != "failed" || writes != 0 {
			t.Fatal("failed verification reached PATCH", failure, task)
		}
	}
	mode = "normal"
	hook := a.Apps.BeforePagesResources
	a.Apps.BeforePagesResources = func() error { return errors.New("fixture persistence failure") }
	if task := request(set("NEW", "kv_namespace", kv)); task.State != "failed" || writes != 0 {
		t.Fatal("persistence failure reached PATCH", task)
	}
	a.Apps.BeforePagesResources = hook
	input := append(set("DB", "d1", db), set("BUCKET", "r2_bucket", "fixture-bucket")...)
	if task := request(input); task.State != "succeeded" || task.Result["requiresDeployment"] != true {
		t.Fatal("resource binding failed", task)
	}
	if preview["kv_namespaces"] == nil || production["env_vars"].(map[string]any)["PROD"].(map[string]any)["value"] != "production-original" {
		t.Fatal("unmodified state lost")
	}
	count := reads
	mode = "lost"
	if task := request([]map[string]any{{"name": "KV", "type": "kv_namespace", "action": "delete"}}); task.State != "succeeded" || preview["kv_namespaces"] != nil || reads != count {
		t.Fatal("observable unbind failed recovery or read resource contents", task)
	}
	mode = "accepted-unreadable"
	if task := request(set("KV", "kv_namespace", kv)); task.State != "partial" {
		t.Fatal("unknown write not protected", task)
	}
	mode = "normal"
	data, _ := a.Store.Read(apps.RecordPath("legacy", "pages", name), 64<<10)
	record, err := apps.ParseRecord(apps.RecordPath("legacy", "pages", name), data)
	if err != nil || record.PagesConfigIntent == nil {
		t.Fatal("pending intent lost", err)
	}
	record.Schema = 10
	legacy, _ := json.Marshal(record)
	if _, err := apps.ParseRecord(apps.RecordPath("legacy", "pages", name), legacy); err == nil {
		t.Fatal("old record accepted resource normalization intent")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.25.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal(err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 14
	files["config.json"], _ = json.Marshal(cfg)
	bad, _ := backup.Pack(files, "v0.24.0")
	if _, err := a.ValidateBackup(bad); err == nil {
		t.Fatal("old schema accepted new resource intent")
	}
	count = writes
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	if current, _ := a.Apps.CachedPages("legacy", name); current.Record == nil || current.Record.PagesConfigIntent == nil || writes != count {
		t.Fatal("restore replayed or discarded intent")
	}
	if current := refresh(); current.Record.PagesConfigIntent != nil || writes != count {
		t.Fatal("read-only resource recovery failed")
	}
	mode, selected = "normal", "production"
	if task := request(set("PROD_KV", "kv_namespace", kv)); task.State != "succeeded" || preview["kv_namespaces"].(map[string]any)["KV"] == nil {
		t.Fatal("production changed preview", task)
	}
	mode = "reject"
	if task := request(set("PROD_KV", "kv_namespace", kv)); task.State != "failed" {
		t.Fatal("rejection not failed", task)
	}
	mode = "normal"
	if current := refresh(); current.Record.PagesConfigIntent != nil {
		t.Fatal("definite rejection kept intent")
	}
	for _, path := range []string{base, base + "/config", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), token) || strings.Contains(response.Body.String(), "secret-must-not-leak") {
			t.Fatal("sensitive value leaked", path)
		}
	}
}
