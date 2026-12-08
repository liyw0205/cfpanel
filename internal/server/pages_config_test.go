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

func TestPagesConfigLifecycleRecoveryAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, name, token := strings.Repeat("a", 32), "fixture", "fixture-global-token"
	base := "/api/apps/accounts/legacy/pages/" + name
	remote := "/accounts/" + accountID + "/pages/projects"
	file := apps.RecordPath("legacy", "pages", name)
	text := func(value string) map[string]any { return map[string]any{"type": "plain_text", "value": value} }
	production := map[string]any{"env_vars": map[string]any{"PROD": text("production-original")}, "compatibility_date": "2026-12-01"}
	variables := map[string]any{"KEEP": text("keep-original"), "REMOVE": text("remove-original"), "SECRET": map[string]any{"type": "secret_text", "value": "secret-must-not-leak"}, "EXT": map[string]any{"type": "plain_text", "value": "extension", "extra": true}}
	preview := map[string]any{"env_vars": variables, "compatibility_date": "2026-12-01", "compatibility_flags": []string{"nodejs_compat"}, "kv_namespaces": map[string]any{"KV": map[string]string{"namespace_id": strings.Repeat("b", 32)}}, "custom": map[string]any{"preserve": true}, "wrangler_config_hash": ""}
	projectID, mode, writes := "project-1", "normal", 0
	var mu sync.Mutex
	project := func() map[string]any {
		return map[string]any{"id": projectID, "name": name, "production_branch": "main", "source": map[string]string{"type": "github"}, "uses_functions": true, "deployment_configs": map[string]any{"production": production, "preview": preview}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect effective token")
		}
		var result any
		switch {
		case r.URL.Path == remote && r.Method == "GET":
			result = []any{project()}
		case r.URL.Path == remote+"/"+name && r.Method == "GET":
			if mode == "unreadable" {
				w.WriteHeader(503)
				return
			}
			result = project()
		case r.URL.Path == remote+"/"+name && r.Method == "PATCH":
			writes++
			data, err := a.Store.Read(file, 64<<10)
			record, parseErr := apps.ParseRecord(file, data)
			if err != nil || parseErr != nil || record.PagesConfigIntent == nil || record.Schema != 10 || a.Config().SchemaVersion != 14 {
				t.Error("configuration intent not durable before PATCH", err, parseErr)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"message":"secret-must-not-leak"}]}`))
				return
			}
			var input map[string]map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || len(input["deployment_configs"]) != 1 || input["deployment_configs"]["preview"] == nil {
				t.Error("not a single-environment PATCH")
			}
			patch := input["deployment_configs"]["preview"]
			if _, ok := patch["kv_namespaces"]; ok {
				t.Error("resources rewritten")
			}
			if _, ok := patch["custom"]; ok {
				t.Error("unknown configuration rewritten")
			}
			for key, value := range patch {
				if key != "env_vars" {
					preview[key] = value
					continue
				}
				for key, value := range value.(map[string]any) {
					if value == nil {
						delete(variables, key)
					} else {
						fields := value.(map[string]any)
						if fields["type"] == "secret_text" {
							fields["value"] = "masked-secret"
						}
						variables[key] = fields
					}
				}
			}
			if mode == "lost" {
				w.WriteHeader(500)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			if mode == "accepted-unreadable" {
				mode = "unreadable"
			}
			result = project()
		default:
			t.Error("unexpected Cloudflare operation", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, token, "pages", 0, true); err != nil {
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
	refresh()
	request := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	body := func(changes []map[string]any) map[string]any {
		t.Helper()
		current := refresh()
		return map[string]any{"confirmName": name, "revision": current.Record.Revision, "fingerprint": current.Project.Fingerprint, "environment": "preview", "variables": changes}
	}
	set := func(name, kind, value string) []map[string]any {
		return []map[string]any{{"name": name, "action": "set", "type": kind, "value": value}}
	}
	response := call(s, "GET", base+"/config", "", cookie, "", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "keep-original") || strings.Contains(response.Body.String(), "secret-must-not-leak") {
		t.Fatal("editor value visibility incorrect", response.Body)
	}
	originalHook := a.Apps.BeforePagesConfigWrite
	a.Apps.BeforePagesConfigWrite = func() error { return errors.New("fixture save failure") }
	if task := request(base+"/config", body(set("NEW", "plain_text", "not-written"))); task.State != "failed" || writes != 0 {
		t.Fatal("local persistence failure wrote to Cloudflare", task)
	}
	a.Apps.BeforePagesConfigWrite = originalHook
	input := body(append(set("NEW", "plain_text", "new-original"), map[string]any{"name": "REMOVE", "action": "delete"}))
	input["compatibilityDate"], input["compatibilityFlags"], input["alwaysUseLatest"] = "2026-12-07", []string{}, false
	if task := request(base+"/config", input); task.State != "succeeded" || task.Result["configSaved"] != true || task.Result["requiresDeployment"] != true {
		t.Fatal("configuration save failed", task)
	}
	if variables["KEEP"].(map[string]any)["value"] != "keep-original" || variables["REMOVE"] != nil || variables["SECRET"].(map[string]any)["value"] != "secret-must-not-leak" || production["env_vars"].(map[string]any)["PROD"].(map[string]any)["value"] != "production-original" {
		t.Fatal("unmodified variables/environment lost")
	}
	// Stale local/remote state and unknown extensions never reach PATCH.
	count := writes
	input = body(set("NEW", "plain_text", "stale"))
	preview["custom"] = map[string]any{"preserve": "changed"}
	if task := request(base+"/config", input); task.State != "failed" || writes != count {
		t.Fatal("stale remote configuration overwritten")
	}
	if task := request(base+"/config", body(set("EXT", "plain_text", "overwrite"))); task.State != "failed" || writes != count {
		t.Fatal("unknown extension overwritten")
	}
	if task := request(base+"/config", body(set("KV", "plain_text", "collision"))); task.State != "failed" || writes != count {
		t.Fatal("resource namespace collision accepted")
	}
	// Missing Secret values are still editable, but not proof of a new plaintext.
	variables["SECRET"] = map[string]any{"type": "secret_text"}
	mode = "lost"
	if task := request(base+"/config", body(set("SECRET", "secret_text", "new-secret-must-not-leak"))); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatal("unknown Secret write treated as proven", task)
	}
	snapshot = refresh()
	count = writes
	if snapshot.Record.PagesConfigIntent == nil || snapshot.Record.PagesConfigIntent.Accepted || !snapshot.Record.PagesConfigIntent.SecretWrite {
		t.Fatal("Secret uncertainty lost")
	}
	if task := request(base+"/config", body(set("NEW", "plain_text", "blocked"))); task.State != "failed" || writes != count {
		t.Fatal("unknown write replayed")
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, true, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesConfigPending) {
		t.Fatal("readoption bypassed protection", err)
	}
	if err := a.Apps.ForgetPages(context.Background(), "legacy", name, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesConfigPending) {
		t.Fatal("forget bypassed protection", err)
	}
	if task := request(base+"/deploy", map[string]any{"confirmName": name, "revision": snapshot.Record.Revision, "fingerprint": snapshot.Project.Fingerprint, "environment": "production", "branch": "main", "artifact": map[string]any{"files": []map[string]string{{"name": "index.html", "content": "Zml4dHVyZQ=="}}}}); task.State != "failed" || writes != count {
		t.Fatal("deployment bypassed protection", task)
	}
	if task := request(base+"/domains/attach", map[string]any{"confirmName": name, "revision": snapshot.Record.Revision, "projectFingerprint": snapshot.Project.Fingerprint, "hostname": "site.example.com"}); task.State != "failed" || writes != count {
		t.Fatal("domain bypassed protection", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.24.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal(err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 13
	files["config.json"], _ = json.Marshal(cfg)
	bad, _ := backup.Pack(files, "v0.23.0")
	if _, err := a.ValidateBackup(bad); err == nil {
		t.Fatal("old schema accepted configuration intent")
	}
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	snapshot, _ = a.Apps.CachedPages("legacy", name)
	if snapshot.Record.PagesConfigIntent == nil || writes != count {
		t.Fatal("restore lost intent or replayed remote write")
	}
	projectID = "replacement"
	if _, err := a.Apps.RefreshPages(context.Background(), "legacy", name); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("replacement project recovered old intent")
	}
	if err := a.Apps.AcknowledgePagesConfig(context.Background(), "legacy", name, strings.Repeat("f", 64), snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("replacement project acknowledged")
	}
	projectID, mode = "project-1", "normal"
	snapshot = refresh()
	if task := request(base+"/config/acknowledge", map[string]any{"confirmName": name, "revision": snapshot.Record.Revision, "fingerprint": snapshot.Project.Fingerprint}); task.State != "succeeded" || writes != count {
		t.Fatal("acknowledge replayed PATCH", task)
	}
	// Accepted write recovers read-only after temporary read failure.
	mode = "accepted-unreadable"
	if task := request(base+"/config", body(set("SECRET", "secret_text", "accepted-secret-must-not-leak"))); task.State != "partial" {
		t.Fatal("unreadable result not pending", task)
	}
	mode = "normal"
	count = writes
	snapshot = refresh()
	if snapshot.Record.PagesConfigIntent != nil || writes != count {
		t.Fatal("accepted write failed read-only recovery")
	}
	// Plaintext has observable value evidence even when the response was lost.
	mode = "lost"
	if task := request(base+"/config", body(set("NEW", "plain_text", "lost-normal"))); task.State != "succeeded" {
		t.Fatal("observable plaintext write failed recovery", task)
	}
	mode = "reject"
	if task := request(base+"/config", body(set("NEW", "plain_text", "rejected-normal"))); task.State != "failed" {
		t.Fatal("definite rejection left pending", task)
	}
	mode = "normal"
	snapshot = refresh()
	if snapshot.Record.PagesConfigIntent != nil {
		t.Fatal("definite rejection retained intent")
	}
	// Wrangler-owned settings and ordinary variables remain untouched; Secrets keep hash.
	preview["wrangler_config_hash"] = "fixture-hash"
	count = writes
	if task := request(base+"/config", body(set("NEW", "plain_text", "forbidden"))); task.State != "failed" || writes != count {
		t.Fatal("Wrangler normal variable changed")
	}
	input = body(nil)
	input["compatibilityDate"] = "2026-12-08"
	if task := request(base+"/config", input); task.State != "failed" || writes != count {
		t.Fatal("Wrangler compatibility setting changed")
	}
	if task := request(base+"/config", body(set("SECRET", "secret_text", "wrangler-secret-must-not-leak"))); task.State != "succeeded" || preview["wrangler_config_hash"] != "fixture-hash" {
		t.Fatal("Wrangler Secret save failed", task)
	}
	for _, path := range []string{base, base + "/config", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 {
			t.Fatal(path, response.Code)
		}
		for _, value := range []string{"must-not-leak", "masked-secret", token} {
			if strings.Contains(response.Body.String(), value) {
				t.Fatal("sensitive value leaked", path, value)
			}
		}
		if path != base+"/config" && strings.Contains(response.Body.String(), "keep-original") {
			t.Fatal("plaintext leaked outside editor")
		}
	}
	data, _ := a.Store.Read(file, 64<<10)
	if strings.Contains(string(data), "must-not-leak") || strings.Contains(string(data), "keep-original") {
		t.Fatal("values persisted in intent")
	}
}
