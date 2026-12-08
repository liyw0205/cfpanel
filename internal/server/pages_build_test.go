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

func TestPagesGitBuildHistoryAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, token, name := strings.Repeat("a", 32), "fixture-effective-token", "fixture"
	base := "/api/apps/accounts/legacy/pages/" + name
	remote := "/accounts/" + accountID + "/pages/projects"
	file := apps.RecordPath("legacy", "pages", name)
	build := map[string]any{"build_command": "npm run build", "root_dir": "/", "destination_dir": "dist", "build_caching": true, "web_analytics_token": "analytics-must-not-leak"}
	source := map[string]any{"type": "github", "config": map[string]any{"owner": "fixture", "repo_name": "project", "production_deployments_enabled": false}}
	configs := map[string]any{"production": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "secret-must-not-leak"}}}, "preview": map[string]any{"custom": true}}
	mode, projectID, writes, lists, logReads := "normal", "project-1", 0, 0, 0
	var mu sync.Mutex
	project := func() map[string]any {
		return map[string]any{"id": projectID, "name": name, "source": source, "production_branch": "main", "uses_functions": true, "build_config": build, "deployment_configs": configs}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("effective token not used")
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
			data, _ := a.Store.Read(file, 64<<10)
			record, err := apps.ParseRecord(file, data)
			if err != nil || record.Schema != 14 || record.PagesConfigIntent == nil || !record.PagesConfigIntent.BuildWrite || a.Config().SchemaVersion != 18 {
				t.Error("build intent not persisted before write", err)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				return
			}
			var input map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 || input["build_config"] == nil {
				t.Error("build PATCH rewrote unrelated config")
			}
			if input["build_config"]["web_analytics_token"] != "analytics-must-not-leak" {
				t.Error("analytics configuration lost")
			}
			if mode != "lost-unapplied" {
				build = input["build_config"]
			}
			if mode == "lost" || mode == "lost-unapplied" {
				w.WriteHeader(500)
				return
			}
			if mode == "accepted-unreadable" {
				mode = "unreadable"
			}
			result = project()
		case strings.HasSuffix(r.URL.Path, "/deployments") && r.Method == "GET":
			lists++
			if mode == "history-unreadable" {
				w.WriteHeader(503)
				return
			}
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("env") != "preview" {
				t.Error("history query wrong")
			}
			result = []map[string]any{{"id": "deployment-1", "environment": "preview", "latest_stage": map[string]string{"name": "build", "status": "active"}, "deployment_trigger": map[string]any{"metadata": map[string]string{"branch": "feature", "commit_hash": strings.Repeat("b", 40)}}}}
		case strings.HasSuffix(r.URL.Path, "/deployments/deployment-1") && r.Method == "GET":
			result = map[string]string{"id": "deployment-1", "environment": "preview"}
		case strings.HasSuffix(r.URL.Path, "/history/logs") && r.Method == "GET":
			logReads++
			result = map[string]any{"data": []map[string]string{{"ts": "2026-12-08T01:00:00Z", "line": token + " secret-must-not-leak analytics-must-not-leak build diagnostic"}}, "total": 1, "includes_container_logs": true}
		default:
			t.Error("unexpected operation", r.Method, r.URL.Path)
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
	request := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatal(path, response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	body := func(command string) map[string]any {
		t.Helper()
		current := refresh()
		return map[string]any{"confirmName": name, "fingerprint": current.Project.Fingerprint, "revision": current.Record.Revision, "environment": "production", "build": map[string]string{"command": command}}
	}
	input := body("npm run generate")
	hook := a.Apps.BeforePagesBuild
	a.Apps.BeforePagesBuild = func() error { return errors.New("fixture persistence failure") }
	if task := request(base+"/build", input); task.State != "failed" || writes != 0 {
		t.Fatal("save failure wrote cloud", task)
	}
	a.Apps.BeforePagesBuild = hook
	if task := request(base+"/build", input); task.State != "succeeded" || task.Result["buildSaved"] != true || task.Result["deploymentCreated"] != false {
		t.Fatal("build save failed", task)
	}
	if source["config"].(map[string]any)["production_deployments_enabled"] != false || configs["preview"].(map[string]any)["custom"] != true {
		t.Fatal("Git or environment settings lost")
	}
	input = body("npm run late-drift")
	count := writes
	a.Apps.BeforePagesBuild = func() error {
		mu.Lock()
		build["destination_dir"] = "changed-after-persistence"
		mu.Unlock()
		return hook()
	}
	if task := request(base+"/build", input); task.State != "failed" || writes != count {
		t.Fatal("post-persistence drift reached cloud write", task)
	}
	a.Apps.BeforePagesBuild = hook
	input = body("npm run stale")
	build["destination_dir"] = "changed-remotely"
	count = writes
	if task := request(base+"/build", input); task.State != "failed" || writes != count {
		t.Fatal("stale build overwritten", task)
	}
	mode = "lost"
	if task := request(base+"/build", body("npm run observable")); task.State != "succeeded" {
		t.Fatal("observable lost response not recovered", task)
	}
	mode = "accepted-unreadable"
	if task := request(base+"/build", body("npm run deferred")); task.State != "partial" {
		t.Fatal("unreadable write not pending", task)
	}
	mode = "normal"
	count = writes
	if snapshot = refresh(); snapshot.Record.PagesConfigIntent != nil || writes != count {
		t.Fatal("read-only recovery failed")
	}
	mode = "lost-unapplied"
	if task := request(base+"/build", body("npm run never-replay")); task.State != "partial" {
		t.Fatal("unapplied uncertain write not protected", task)
	}
	mode = "normal"
	count = writes
	snapshot = refresh()
	if snapshot.Record.PagesConfigIntent == nil || !snapshot.Record.PagesConfigIntent.BuildWrite {
		t.Fatal("build intent cleared without evidence")
	}
	if task := request(base+"/build", body("npm run bypass")); task.State != "failed" || writes != count {
		t.Fatal("pending build bypassed", task)
	}
	if err := a.Apps.ForgetPages(context.Background(), "legacy", name, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesConfigPending) {
		t.Fatal("forget bypassed build", err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := backup.Pack(files, "v0.28.0")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.ValidateBackup(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(context.Background(), archive); err != nil {
		t.Fatal("pending backup rejected", err)
	}
	if writes != count {
		t.Fatal("restore replayed build")
	}
	a.Apps.Client.BaseURL = upstream.URL
	var cfg map[string]any
	_ = json.Unmarshal(files["config.json"], &cfg)
	cfg["schemaVersion"] = 17
	files["config.json"], _ = json.Marshal(cfg)
	incompatible, _ := backup.Pack(files, "v0.27.0")
	if _, err := a.ValidateBackup(incompatible); err == nil {
		t.Fatal("record14 restored into config17")
	}
	snapshot = refresh()
	if task := request(base+"/build/acknowledge", map[string]any{"confirmName": name, "revision": snapshot.Record.Revision, "fingerprint": snapshot.Project.Fingerprint}); task.State != "succeeded" || writes != count {
		t.Fatal("acceptance replayed build", task)
	}
	mode = "reject"
	if task := request(base+"/build", body("npm run rejected")); task.State != "failed" {
		t.Fatal("rejection not failed", task)
	}
	mode = "normal"
	if refresh().Record.PagesConfigIntent != nil {
		t.Fatal("definite rejection kept pending")
	}
	response := call(s, "GET", base+"/deployments?environment=preview&page=1", "", cookie, "", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"cacheMiss":true`) || lists != 0 {
		t.Fatal("cache GET made network request")
	}
	if task := request(base+"/deployments/refresh", map[string]any{"environment": "preview", "page": 1, "automatic": true}); task.State != "succeeded" {
		t.Fatal("history refresh failed", task)
	}
	response = call(s, "GET", base+"/deployments?environment=preview&page=1", "", cookie, "", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "deployment-1") {
		t.Fatal("history missing")
	}
	mode = "history-unreadable"
	if task := request(base+"/deployments/refresh", map[string]any{"environment": "preview", "page": 1}); task.State != "failed" {
		t.Fatal("history failure not logged")
	}
	response = call(s, "GET", base+"/deployments?environment=preview&page=1", "", cookie, "", "")
	if !strings.Contains(response.Body.String(), "deployment-1") {
		t.Fatal("failed history refresh erased cache")
	}
	mode = "normal"
	if task := request(base+"/deployments/deployment-1/logs/refresh", map[string]any{"automatic": true}); task.State != "succeeded" || logReads != 1 {
		t.Fatal("logs refresh failed", task)
	}
	for _, path := range []string{base + "/build", base + "/deployments/deployment-1/logs", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 {
			t.Fatal(path, response.Code)
		}
		if strings.Contains(response.Body.String(), "must-not-leak") || strings.Contains(response.Body.String(), token) {
			t.Fatal("sensitive value leaked", path)
		}
		if path == "/api/tasks" && strings.Contains(response.Body.String(), "build diagnostic") {
			t.Fatal("raw build output persisted in task")
		}
	}
	projectID = "replacement"
	if _, err := a.Apps.RefreshPagesHistory(context.Background(), "legacy", name, "preview", 1); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("replacement project trusted", err)
	}
	projectID = "project-1"
	a.Apps.Invalidate()
	if logs, err := a.Apps.CachedPagesLogs("legacy", name, "deployment-1"); err != nil || !logs.CacheMiss || len(logs.Data) != 0 {
		t.Fatal("invalidated private logs retained", logs, err)
	}
}

func TestPagesHistoryGlobalTokenAndAccountOverride(t *testing.T) {
	a, _, _, _ := testServer(t)
	ctx := context.Background()
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	expectedToken := "shared-pages-token"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		if r.Method != "GET" || len(parts) < 5 || parts[1] != "accounts" || parts[2] != first && parts[2] != second || parts[3] != "pages" || parts[4] != "projects" || r.Header.Get("Authorization") != "Bearer "+expectedToken {
			t.Error("unexpected account or credential", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		project := map[string]any{"id": "project-" + parts[2], "name": "fixture", "source": nil, "production_branch": "main", "uses_functions": false, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
		deployment := map[string]string{"id": "deployment-1", "environment": "production"}
		var result any
		switch {
		case len(parts) == 5:
			result = []any{project}
		case len(parts) == 6:
			result = project
		case len(parts) == 7 && parts[6] == "deployments":
			result = []any{deployment}
		case len(parts) == 8:
			result = deployment
		case len(parts) == 10 && parts[9] == "logs":
			result = map[string]any{"data": []map[string]string{{"ts": "2026-12-08T01:00:00Z", "line": expectedToken + " completed"}}, "total": 1, "includes_container_logs": false}
		default:
			t.Error("unexpected history request", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", first, expectedToken, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	profile, err := a.Accounts.Create("Second Pages account")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.Bind(ctx, profile.ID, second, "pages"); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if snapshot, err := a.Apps.RefreshPagesHistory(ctx, profile.ID, "fixture", "production", 1); err != nil || len(snapshot.Items) != 1 {
			t.Fatal("bound account history unavailable", snapshot, err)
		}
		if snapshot, err := a.Apps.RefreshPagesLogs(ctx, profile.ID, "fixture", "deployment-1"); err != nil || len(snapshot.Data) != 1 || snapshot.Data[0].Line != "[REDACTED] completed" {
			t.Fatal("bound account logs unavailable or unredacted", err)
		}
	}
	check()
	expectedToken = "private-pages-token"
	if err := a.Apps.Configure(ctx, profile.ID, second, expectedToken, "pages", 0, false); err != nil {
		t.Fatal(err)
	}
	if cached, err := a.Apps.CachedPagesLogs(profile.ID, "fixture", "deployment-1"); err != nil || !cached.CacheMiss {
		t.Fatal("override retained old logs", err)
	}
	check()
	if err := a.Apps.Clear(profile.ID, 1); err != nil {
		t.Fatal(err)
	}
	expectedToken = "shared-pages-token"
	check()
}
