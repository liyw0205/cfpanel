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
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesServicesLifecycleTokenIsolationIntentAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx, account, name := context.Background(), strings.Repeat("a", 32), "fixture"
	token, workerToken := "fixture-pages-services-token", "fixture-worker-only-token"
	base, remote := "/api/apps/accounts/legacy/pages/"+name, "/accounts/"+account+"/pages/projects/"+name
	statePath := apps.RecordPath("legacy", "pages", name)
	preview := map[string]any{"services": map[string]any{"API": map[string]any{"service": "api", "entrypoint": "Api", "environment": "production"}}, "env_vars": map[string]any{"SECRET": map[string]any{"type": "secret_text", "value": "secret-must-not-leak"}}, "custom": true}
	production := map[string]any{"services": map[string]any{"PROD": map[string]any{"service": "api-prod"}}}
	writes, serviceReads, mode := 0, 0, "normal"
	var mu sync.Mutex
	project := func() map[string]any {
		return map[string]any{"id": "project-1", "name": name, "production_branch": "main", "uses_functions": true, "source": nil, "deployment_configs": map[string]any{"preview": preview, "production": production}}
	}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var result any
		switch {
		case r.Method == "GET" && r.URL.Path == "/accounts/"+account+"/workers/scripts":
			serviceReads++
			if r.Header.Get("Authorization") != "Bearer "+token && r.Header.Get("Authorization") != "Bearer "+workerToken {
				t.Error("unexpected target-list Token")
			}
			if mode == "denied" && r.Header.Get("Authorization") == "Bearer "+token {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
				return
			}
			if mode == "drift" {
				preview["custom"] = "changed"
			}
			result = []map[string]any{{"id": "api"}, {"id": "api-next"}, {"id": "api-prod"}}
		case r.Method == "GET" && r.URL.Path == "/accounts/"+account+"/pages/projects":
			result = []any{project()}
		case r.Method == "GET" && r.URL.Path == remote:
			if mode == "unreadable" {
				w.WriteHeader(503)
				return
			}
			result = project()
		case r.Method == "PATCH" && r.URL.Path == remote:
			writes++
			data, err := a.Store.Read(statePath, 64<<10)
			record, parseErr := apps.ParseRecord(statePath, data)
			if err != nil || parseErr != nil || record.Schema != 18 || record.PagesConfigIntent == nil || !record.PagesConfigIntent.ServiceWrite || a.Config().SchemaVersion != 42 {
				t.Error("service intent not durable before PATCH", err, parseErr)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				return
			}
			var body map[string]map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || len(body["deployment_configs"]) != 1 {
				t.Error("invalid service PATCH")
			}
			for environment, patch := range body["deployment_configs"] {
				env := preview
				if environment == "production" {
					env = production
				} else if environment != "preview" {
					t.Error("invalid environment")
				}
				if len(patch) != 1 || patch["services"] == nil {
					t.Error("unchanged Pages config replayed", patch)
				}
				bindings, _ := env["services"].(map[string]any)
				if bindings == nil {
					bindings = map[string]any{}
					env["services"] = bindings
				}
				changes, _ := patch["services"].(map[string]any)
				for key, raw := range changes {
					if raw == nil {
						delete(bindings, key)
						continue
					}
					fields := raw.(map[string]any)
					if fields["environment"] != "production" || len(fields) != 3 {
						t.Error("incomplete service replacement", fields)
					}
					if fields["entrypoint"] == nil {
						delete(fields, "entrypoint")
					}
					bindings[key] = fields
				}
				if len(bindings) == 0 {
					delete(env, "services")
				}
			}
			if mode == "accepted-unreadable" {
				mode = "unreadable"
			}
			if mode == "lost" {
				w.WriteHeader(503)
				return
			}
			result = project()
		default:
			t.Error("unexpected target invocation or lifecycle mutation", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if !strings.Contains(r.URL.Path, "/workers/scripts") && r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("Pages operation used wrong effective Token")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", account, token, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", account, workerToken, "workers", 0, nil, true, false); err != nil {
		t.Fatal(err)
	}
	list := "/api/apps/accounts/legacy/worker-services?provider=pages"
	if response := call(s, "GET", list, "", nil, "", ""); response.Code != 401 {
		t.Fatal("unauthenticated Pages target listing")
	}
	mode = "denied"
	if response := call(s, "GET", list, "", cookie, "", ""); response.Code == 200 {
		t.Fatal("Pages list borrowed working Workers override")
	}
	if response := call(s, "GET", "/api/apps/accounts/legacy/worker-services", "", cookie, "", ""); response.Code != 200 {
		t.Fatal("Workers override not preserved")
	}
	mode = "normal"
	if response := call(s, "GET", list, "", cookie, "", ""); response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), token) {
		t.Fatal("unsafe Pages target listing", response.Body)
	}
	if response := call(s, "GET", "/api/apps/accounts/legacy/worker-services?provider=dns", "", cookie, "", ""); response.Code != 400 {
		t.Fatal("invalid provider accepted", response.Code)
	}
	refresh := func() apps.PagesSnapshot {
		t.Helper()
		current, err := a.Apps.RefreshPages(ctx, "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	current := refresh()
	if _, err := a.Apps.AdoptPages(ctx, "legacy", name, current.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	request := func(body map[string]any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", base+"/config", string(data), cookie, csrf, "http://panel.test")
		var task tasks.Task
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal(response.Code, response.Body)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	body := func(environment, binding, action, service string) map[string]any {
		current := refresh()
		return map[string]any{"confirmName": name, "revision": current.Record.Revision, "fingerprint": current.Project.Fingerprint, "environment": environment, "services": []cloudflareapi.WorkerServiceChange{{Name: binding, Action: action, Service: service}}}
	}
	mode = "denied"
	if task := request(body("preview", "API", "set", "api-next")); task.State != "failed" || writes != 0 {
		t.Fatal("denied Pages Token used Workers override", task)
	}
	mode = "normal"
	if task := request(body("preview", "API", "set", "missing")); task.State != "failed" || writes != 0 {
		t.Fatal("missing Worker reached PATCH", task)
	}
	input := body("preview", "API", "set", "api-next")
	mode = "drift"
	if task := request(input); task.State != "failed" || writes != 0 {
		t.Fatal("post-target-check drift overwritten", task)
	}
	mode = "normal"
	hook := a.Apps.BeforePagesServices
	a.Apps.BeforePagesServices = func() error { return errors.New("fixture local save failure") }
	if task := request(body("preview", "API", "set", "api-next")); task.State != "failed" || writes != 0 {
		t.Fatal("local failure reached cloud", task)
	}
	a.Apps.BeforePagesServices = hook
	if task := request(body("preview", "API", "set", "api-next")); task.State != "succeeded" || task.Result["configSaved"] != true || writes != 1 {
		t.Fatal("service replacement not verified", task)
	}
	if preview["services"].(map[string]any)["API"].(map[string]any)["entrypoint"] != nil || production["services"].(map[string]any)["PROD"].(map[string]any)["service"] != "api-prod" || preview["env_vars"].(map[string]any)["SECRET"].(map[string]any)["value"] != "secret-must-not-leak" {
		t.Fatal("unchanged config lost or entrypoint not cleared")
	}
	mode = "denied"
	count := serviceReads
	if task := request(body("preview", "API", "delete", "")); task.State != "succeeded" || serviceReads != count || preview["services"] != nil {
		t.Fatal("unbind demanded Worker permissions or failed null-map recovery", task)
	}
	mode = "normal"
	input = body("preview", "API", "set", "api")
	mode = "lost"
	if task := request(input); task.State != "succeeded" || task.Result["configSaved"] != true {
		t.Fatal("observable lost response not reconciled", task)
	}
	mode = "normal"
	input = body("preview", "API", "set", "api-next")
	mode = "accepted-unreadable"
	if task := request(input); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatal("unknown service write not protected", task)
	}
	data, _ := a.Store.Read(statePath, 64<<10)
	record, err := apps.ParseRecord(statePath, data)
	if err != nil || record.PagesConfigIntent == nil || !record.PagesConfigIntent.ServiceWrite {
		t.Fatal("service intent lost", err)
	}
	record.Schema = 17
	old, _ := json.Marshal(record)
	if _, err := apps.ParseRecord(statePath, old); err == nil {
		t.Fatal("old schema accepted service intent")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.64.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("service backup invalid", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 41
	files["config.json"], _ = json.Marshal(cfg)
	bad, _ := backup.Pack(files, "v0.63.0")
	if _, err := a.ValidateBackup(bad); err == nil {
		t.Fatal("old config accepted service record")
	}
	count = writes
	if task := request(input); task.State != "failed" || writes != count {
		t.Fatal("unknown write replayed", task)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal(err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	if current, _ := a.Apps.CachedPages("legacy", name); current.Record == nil || current.Record.PagesConfigIntent == nil || writes != count {
		t.Fatal("backup restore replayed or lost service intent")
	}
	mode = "normal"
	if current := refresh(); current.Record.PagesConfigIntent != nil || writes != count {
		t.Fatal("read-only recovery did not reconcile service intent")
	}
	if task := request(body("production", "PROD", "set", "api-next")); task.State != "succeeded" || preview["services"].(map[string]any)["API"].(map[string]any)["service"] != "api-next" {
		t.Fatal("production save changed preview", task)
	}
	mode = "reject"
	if task := request(body("production", "PROD", "set", "api")); task.State != "failed" {
		t.Fatal("definite rejection not failed", task)
	}
	mode = "normal"
	if current := refresh(); current.Record.PagesConfigIntent != nil {
		t.Fatal("definite rejection retained pending intent")
	}
	for _, path := range []string{base, base + "/config", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), token) || strings.Contains(response.Body.String(), "secret-must-not-leak") {
			t.Fatal("service logs/summary leaked credentials", path)
		}
	}
}
