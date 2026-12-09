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
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestGlobalTokenUsesEachBoundAccountAndKeepsIndependentOverrides(t *testing.T) {
	a, _, _, _ := testServer(t)
	ctx := context.Background()
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		if r.Method != "GET" || len(parts) != 5 || parts[1] != "accounts" || parts[3] != "workers" || parts[4] != "scripts" && parts[4] != "workers" || (parts[2] != first && parts[2] != second) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		item := map[string]string{"id": parts[2] + "-" + token}
		if parts[4] == "workers" {
			item = map[string]string{"id": parts[2], "name": parts[2] + "-" + token}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{item}})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", first, "shared-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	profile, err := a.Accounts.Create("Second account")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.Bind(ctx, profile.ID, second, "workers"); err != nil {
		t.Fatal(err)
	}
	check := func(id, identity, token string) {
		t.Helper()
		snapshot, err := a.Apps.Refresh(ctx, id, "workers")
		if err != nil || len(snapshot.Items) != 1 || snapshot.Items[0].Name != identity+"-"+token {
			t.Fatalf("wrong credential or account for %s: %+v %v", id, snapshot, err)
		}
	}
	check(profile.ID, second, "shared-token")
	if err := a.Apps.Bind(ctx, profile.ID, first, "workers"); !errors.Is(err, cloudflared.ErrAccountConflict) {
		t.Fatalf("changed a fixed account identity: %v", err)
	}
	if err := a.Apps.Configure(ctx, profile.ID, second, "private-token", "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.Configure(ctx, "legacy", first, "new-shared-token", "workers", 1, true); err != nil {
		t.Fatal(err)
	}
	check(profile.ID, second, "private-token")
	check("legacy", first, "new-shared-token")
	if err := a.Apps.Configure(ctx, "legacy", first, "stale-token", "workers", 1, true); !errors.Is(err, apps.ErrRevision) {
		t.Fatalf("stale form overwrote global token: %v", err)
	}
	check("legacy", first, "new-shared-token")
	if err := a.Apps.Clear(profile.ID, 1); err != nil {
		t.Fatal(err)
	}
	check(profile.ID, second, "new-shared-token")
}

func TestAPIOnlyAccountGlobalTokenOverridesAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	identity := strings.Repeat("a", 32)
	var reads atomic.Int32
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != "GET" || r.URL.Path != "/accounts/"+identity+"/workers/scripts" {
			t.Errorf("unexpected cloud mutation or scope %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if r.Header.Get("Authorization") == "Bearer forbidden-token" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"forbidden-token"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{map[string]string{"id": "existing-worker", "created_on": "2026-01-01T00:00:00Z"}}})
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
	setBody := func(token string, revision int64) map[string]any {
		return map[string]any{"profileId": "legacy", "accountId": identity, "token": token, "provider": "workers", "revision": revision}
	}
	task := request("PUT", "/api/apps/token", setBody("global-test-token", 0))
	if task.State != "succeeded" {
		t.Fatalf("global configure: %+v", task)
	}
	profile, _ := a.Accounts.Profile("legacy")
	if profile.AccountID != identity || a.Cloudflare.Status().CertificatePresent || a.Config().SchemaVersion != 3 {
		t.Fatal("API-only identity/schema not configured")
	}
	result := call(s, "GET", "/api/apps/accounts/legacy/applications?provider=workers", "", cookie, csrf, "")
	if result.Code != 200 || !strings.Contains(result.Body.String(), "existing-worker") {
		t.Fatalf("missing application cache: %s", result.Body)
	}
	for _, route := range []string{"/applications", "/applications/"} {
		if w := call(s, "GET", route, "", nil, "", ""); w.Code != 200 {
			t.Fatalf("deep link %s: %d", route, w.Code)
		}
	}
	before := reads.Load()
	unauth := call(s, "PUT", "/api/apps/token", `{}`, nil, "", "")
	if unauth.Code != 401 || reads.Load() != before {
		t.Fatal("unauthorized request reached API")
	}
	noCSRF := call(s, "PUT", "/api/apps/token", `{}`, cookie, "", "http://panel.test")
	if noCSRF.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	task = request("PUT", "/api/apps/token", setBody("forbidden-token", 1))
	if task.State != "failed" || strings.Contains(task.Error, "forbidden-token") {
		t.Fatalf("forbidden result: %+v", task)
	}
	global, _ := cloudflareapi.ReadGlobalToken(a.Store)
	if global.Token != "global-test-token" {
		t.Fatal("failed verification replaced credential")
	}
	task = request("PUT", "/api/apps/accounts/legacy/token", setBody("override-test-token", 0))
	if task.State != "succeeded" {
		t.Fatalf("override: %+v", task)
	}
	task = request("PUT", "/api/apps/token", setBody("replacement-global-token", 1))
	if task.State != "succeeded" {
		t.Fatalf("replace global: %+v", task)
	}
	accounts, _ := a.Apps.ListAccounts()
	if len(accounts) != 1 || accounts[0].Source != "override" {
		t.Fatal("global replaced override")
	}
	task = request("DELETE", "/api/apps/accounts/legacy/token", map[string]any{"confirm": true, "revision": 1})
	if task.State != "succeeded" {
		t.Fatalf("clear override: %+v", task)
	}
	accounts, _ = a.Apps.ListAccounts()
	if accounts[0].Source != "global" {
		t.Fatal("override did not fall back to global")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.13.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatalf("new token backup invalid: %v", err)
	}
	task = request("DELETE", "/api/apps/token", map[string]any{"confirm": true, "revision": 2})
	if task.State != "succeeded" {
		t.Fatalf("clear global: %+v", task)
	}
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	global, err = cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil || global.Token != "replacement-global-token" {
		t.Fatal("backup lost global credential")
	}
	if state, err := a.Apps.Cached("legacy", "workers"); err != nil || !state.CacheMiss {
		t.Fatalf("restore retained stale app cache: %+v %v", state, err)
	}
	for _, path := range []string{"/api/apps/accounts", "/api/apps/token", "/api/cloudflare/accounts", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, csrf, "")
		if response.Code != 200 {
			t.Fatalf("%s %d", path, response.Code)
		}
		for _, secret := range []string{"global-test-token", "override-test-token", "replacement-global-token", "forbidden-token"} {
			if strings.Contains(response.Body.String(), secret) {
				t.Fatalf("secret in %s", path)
			}
		}
	}
	if info, err := os.Stat(a.Store.Path(cloudflareapi.GlobalTokenPath)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe token file permissions")
	}
	oldFiles := map[string][]byte{"config.json": files["config.json"]}
	oldPacked, err := backup.Pack(oldFiles, "v0.12.4")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(context.Background(), oldPacked); err != nil {
		t.Fatal(err)
	}
	if global, err := cloudflareapi.ReadGlobalToken(a.Store); err != nil || global.Token != "" {
		t.Fatal("restoring older backup retained global token")
	}
	if _, err := a.Apps.Refresh(context.Background(), "legacy", "workers"); err != apps.ErrTokenRequired {
		t.Fatalf("missing token still usable: %v", err)
	}
}
