package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestScopedTokenRoutesPreserveDisabledValuesAndSeparatePlatforms(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	identity := strings.Repeat("a", 32)
	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected remote mutation: %s", r.Method)
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		var result any
		switch {
		case strings.HasSuffix(r.URL.Path, "/workers/workers"):
			result = []any{map[string]string{"id": identity, "name": token}}
		case strings.HasSuffix(r.URL.Path, "/workers/scripts"):
			result = []any{map[string]string{"id": token}}
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			result = []any{map[string]string{"id": "project-id", "name": token, "subdomain": "fixture"}}
		case strings.HasSuffix(r.URL.Path, "/pages/projects/fixture"):
			if token != "pages-token-fixture" {
				t.Error("Pages details used wrong token")
			}
			result = map[string]any{"id": "project-id", "name": "fixture", "production_branch": "main", "source": nil, "uses_functions": false, "deployment_configs": map[string]any{"production": map[string]any{"env_vars": map[string]any{}}, "preview": map[string]any{"env_vars": map[string]any{}}}}
		case strings.HasSuffix(r.URL.Path, "/storage/kv/namespaces"):
			result = []any{map[string]string{"id": strings.Repeat("b", 32), "title": token}}
		default:
			t.Errorf("unexpected URL: %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	request := func(method, path string, body any) tasks.Task {
		t.Helper()
		encoded, _ := json.Marshal(body)
		response := call(s, method, path, string(encoded), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	global := func(token string, revision int64, services []string) tasks.Task {
		return request("PUT", "/api/apps/token", map[string]any{"profileId": "legacy", "accountId": identity, "token": token, "revision": revision, "services": services})
	}
	set := func(provider, token string, revision int64, enabled bool) tasks.Task {
		return request("PUT", "/api/apps/accounts/legacy/"+provider+"/token", map[string]any{"accountId": identity, "token": token, "revision": revision, "enabled": enabled})
	}
	check := func(provider, token string) {
		t.Helper()
		result, err := a.Apps.Refresh(context.Background(), "legacy", provider)
		if err != nil || len(result.Items) != 1 || result.Items[0].Name != token {
			t.Fatalf("%s chose wrong token: %+v %v", provider, result, err)
		}
	}
	if task := global("global-token-fixture", 0, []string{"workers", "pages"}); task.State != "succeeded" {
		t.Fatalf("global save: %+v", task)
	}
	if a.Config().SchemaVersion != 20 {
		t.Fatal("new settings did not upgrade config schema")
	}
	for _, service := range []string{"workers", "pages"} {
		response := call(s, "GET", "/api/apps/accounts/legacy/"+service+"/token", "", cookie, "", "")
		if response.Code != 200 {
			t.Fatalf("Token setting shadowed an application named token: %s %d %s", service, response.Code, response.Body)
		}
	}
	if task := set("pages", "", 0, true); task.State != "failed" {
		t.Fatal("empty override enabled")
	}
	if task := set("workers", "worker-token-fixture", 0, true); task.State != "succeeded" {
		t.Fatalf("workers override: %+v", task)
	}
	if task := set("pages", "pages-token-fixture", 0, false); task.State != "succeeded" {
		t.Fatalf("save disabled: %+v", task)
	}
	check("workers", "worker-token-fixture")
	check("pages", "global-token-fixture")
	before := reads.Load()
	if task := set("pages", "", 1, true); task.State != "succeeded" {
		t.Fatalf("enable saved: %+v", task)
	}
	if reads.Load() != before {
		t.Fatal("switch unexpectedly required remote verification")
	}
	check("pages", "pages-token-fixture")
	project, err := a.Apps.RefreshPages(context.Background(), "legacy", "fixture")
	if err != nil || project.Project == nil {
		t.Fatalf("Pages read failed with independent token: %v", err)
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", "fixture", project.Project.Fingerprint, false, 0); err != nil {
		t.Fatalf("Pages persistence checked Workers token: %v", err)
	}
	resources, err := a.Apps.ListWorkerResources(context.Background(), "legacy", "kv_namespace", "", "pages")
	if err != nil || len(resources.Items) != 1 || resources.Items[0].Name != "pages-token-fixture" {
		t.Fatalf("Pages resources used Workers token: %+v %v", resources, err)
	}
	if task := set("workers", "", 1, false); task.State != "succeeded" {
		t.Fatalf("disable: %+v", task)
	}
	check("workers", "global-token-fixture")
	if task := global("", 1, []string{"pages"}); task.State != "succeeded" {
		t.Fatalf("scope change: %+v", task)
	}
	if _, err := a.Apps.Refresh(context.Background(), "legacy", "workers"); !errors.Is(err, apps.ErrTokenRequired) {
		t.Fatalf("disabled global service still usable: %v", err)
	}
	if task := set("workers", "", 2, true); task.State != "succeeded" {
		t.Fatalf("reenable: %+v", task)
	}
	check("workers", "worker-token-fixture")
	if task := set("workers", "", 2, false); task.State != "failed" {
		t.Fatal("stale toggle accepted")
	}
	if task := request("DELETE", "/api/apps/accounts/legacy/pages/token", map[string]any{"confirm": true, "revision": 2}); task.State != "succeeded" {
		t.Fatalf("clear pages: %+v", task)
	}
	check("pages", "global-token-fixture")
	before = reads.Load()
	if task := global("", 2, []string{}); task.State != "succeeded" {
		t.Fatalf("disable all global services: %+v", task)
	}
	if reads.Load() != before {
		t.Fatal("scope-only save contacted Cloudflare")
	}
	status := call(s, "GET", "/api/apps/accounts", "", cookie, "", "")
	var public struct {
		Global map[string]json.RawMessage `json:"global"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &public); err != nil || string(public.Global["services"]) != "[]" || string(public.Global["configured"]) != "true" {
		t.Fatalf("empty scopes not preserved in public status: %s %v", status.Body, err)
	}
	if _, err := a.Apps.Refresh(context.Background(), "legacy", "pages"); !errors.Is(err, apps.ErrTokenRequired) {
		t.Fatalf("empty scope still used global Token: %v", err)
	}
	response := call(s, "PUT", "/api/apps/token", `{"profileId":"legacy","accountId":"`+identity+`","token":"replacement-token-fixture","revision":3,"services":[]}`, cookie, csrf, "http://panel.test")
	if response.Code != 400 || reads.Load() != before {
		t.Fatalf("new Token with no service was not rejected before verification: %d %s", response.Code, response.Body)
	}
	if status.Code != 200 || strings.Contains(status.Body.String(), "token-fixture") {
		t.Fatalf("Token escaped public status: %s", status.Body)
	}
	for _, task := range a.Tasks.List() {
		encoded, _ := json.Marshal(task)
		if strings.Contains(string(encoded), "token-fixture") {
			t.Fatal("Token escaped task log")
		}
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	if files["cloudflare/workers-token.json"] == nil || files["cloudflare/pages-token.json"] == nil {
		t.Fatal("backup omitted scoped credentials")
	}
	zip, err := backup.Pack(files, "v0.30.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(zip); err != nil {
		t.Fatalf("scoped backup rejected: %v", err)
	}
	before = reads.Load()
	if response := call(s, "PUT", "/api/apps/accounts/legacy/pages/token", "{}", nil, "", ""); response.Code != 401 || reads.Load() != before {
		t.Fatal("unauthenticated scoped route reached remote API")
	}
}

func TestScopedTokenBackupRestorePreservesScopesAndDropsAbsentOverrides(t *testing.T) {
	a, _, _, _ := testServer(t)
	ctx := context.Background()
	identity := strings.Repeat("a", 32)
	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet {
			t.Error("backup test mutated Cloudflare")
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", identity, "legacy-shared-fixture", "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	pack := func() []byte {
		t.Helper()
		files, err := backup.Collect(a.Store)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := backup.Pack(files, "v0.30.0")
		if err != nil {
			t.Fatal(err)
		}
		return archive
	}
	old := pack()
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "global-scoped-fixture", "workers", 0, []string{"pages"}, false, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "worker-scoped-fixture", "workers", 1, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "pages-scoped-fixture", "pages", 1, nil, true, false); err != nil {
		t.Fatal(err)
	}
	scoped := pack()
	before := reads.Load()
	if err := a.RestoreBackup(ctx, old); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"cloudflare/api-token.json", "cloudflare/workers-token.json", "cloudflare/pages-token.json"} {
		if _, err := a.Store.Read(path, 64<<10); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old restore left new override: %s %v", path, err)
		}
	}
	items, err := a.Apps.ListAccounts()
	if err != nil || !items[0].Tokens["workers"].Enabled || !items[0].Tokens["pages"].Enabled {
		t.Fatalf("legacy restore did not recover shared override: %+v %v", items, err)
	}
	if err := a.RestoreBackup(ctx, scoped); err != nil {
		t.Fatal(err)
	}
	global, err := cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil || !global.Allows("pages") || global.Allows("workers") || global.Allows("dns") || global.Token != "global-scoped-fixture" {
		t.Fatalf("restore lost global scopes: %v", err)
	}
	items, err = a.Apps.ListAccounts()
	if err != nil || !items[0].Tokens["workers"].Saved || items[0].Tokens["workers"].Enabled || items[0].Tokens["workers"].Configured || !items[0].Tokens["pages"].Enabled || items[0].Tokens["pages"].Source != "override" {
		t.Fatalf("restore lost independent Token state: %+v %v", items, err)
	}
	if a.Config().SchemaVersion != 20 || reads.Load() != before {
		t.Fatal("restore downgraded config or contacted Cloudflare")
	}
}

func TestLegacyApplicationOverrideMigratesOnePlatformAtATime(t *testing.T) {
	a, _, _, _ := testServer(t)
	identity := strings.Repeat("a", 32)
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"success":true,"result":[]}`)) }))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", identity, "legacy-shared-token", "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "", "pages", 1, nil, false, false); err != nil {
		t.Fatal(err)
	}
	items, err := a.Apps.ListAccounts()
	if err != nil || !items[0].Tokens["workers"].Enabled || items[0].Tokens["pages"].Enabled || !items[0].Tokens["pages"].Saved {
		t.Fatalf("legacy migration affected other platform: %+v %v", items, err)
	}
	legacy, err := a.Store.Read("cloudflare/app-token.json", 64<<10)
	if err != nil || !strings.Contains(string(legacy), "legacy-shared-token") {
		t.Fatal("legacy credential destroyed")
	}
	global, _ := cloudflareapi.ReadGlobalToken(a.Store)
	if global.Token != "" {
		t.Fatal("local migration changed global credential")
	}
}
