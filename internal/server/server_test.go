package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/liyw0205/cfpanel/internal/app"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func testServer(t *testing.T) (*app.App, *Server, *http.Cookie, string) {
	return testServerMode(t, true)
}

func testServerMode(t *testing.T, legacyManagement bool) (*app.App, *Server, *http.Cookie, string) {
	t.Helper()
	t.Setenv("PREFIX", "")
	a, err := app.Open(t.TempDir(), "v0.1.0-dev")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	s := New(a, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("CFPanel")}})
	s.legacyManagement = legacyManagement
	b, _ := json.Marshal(map[string]string{"token": "test-token-123", "tokenConfirm": "test-token-123"})
	w := call(s, "POST", "/api/auth/setup", string(b), nil, "", "http://panel.test")
	if w.Code != 200 {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	var session struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session cookie")
	}
	return a, s, cookies[0], session.CSRF
}

func call(s *Server, method, target, body string, cookie *http.Cookie, csrf, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://panel.test"+target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestFirstSetupWithoutInitializationCode(t *testing.T) {
	a, err := app.Open(t.TempDir(), "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	s := New(a, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("CFPanel")}})
	w := call(s, "POST", "/api/auth/setup", `{"token":"1234567","tokenConfirm":"1234567"}`, nil, "", "http://panel.test")
	if w.Code != 400 || !a.Auth.NeedsSetup() {
		t.Fatalf("short token changed setup: %d %s", w.Code, w.Body)
	}
	w = call(s, "POST", "/api/auth/setup", `{"token":"12345678","tokenConfirm":"12345678"}`, nil, "", "http://panel.test")
	if w.Code != 200 || a.Auth.NeedsSetup() {
		t.Fatalf("8-character token must configure without a code: %d %s", w.Code, w.Body)
	}
	w = call(s, "POST", "/api/auth/setup", `{"token":"replacement-token","tokenConfirm":"replacement-token"}`, nil, "", "http://panel.test")
	if w.Code != 409 {
		t.Fatalf("configured token could be replaced through setup: %d %s", w.Code, w.Body)
	}
	w = call(s, "POST", "/api/auth/login", `{"token":"12345678"}`, nil, "", "http://panel.test")
	if w.Code != 200 {
		t.Fatalf("original token no longer logs in: %d %s", w.Code, w.Body)
	}
}

func TestAuthenticationAndCSRF(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	for _, target := range []string{"/api/config", "/api/tasks", "/api/cloudflare/status", "/api/tunnels", "/api/tunnels/11111111-2222-4333-8444-555555555555/logs/events"} {
		if w := call(s, "GET", target, "", nil, "", ""); w.Code != 401 {
			t.Fatalf("anonymous %s: %d", target, w.Code)
		}
	}
	if w := call(s, "POST", "/api/auth/logout", "{}", cookie, "", ""); w.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	if w := call(s, "POST", "/api/auth/logout", "{}", cookie, csrf, "https://other.test"); w.Code != 403 {
		t.Fatal("cross origin accepted")
	}
	if w := call(s, "POST", "/api/auth/logout", "{}", cookie, csrf, "http://panel.test"); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := call(s, "GET", "/api/config", "", cookie, "", ""); w.Code != 401 {
		t.Fatal("logged-out session accepted")
	}
}

func TestRemovedCloudflareManagementEndpointsAreUnavailable(t *testing.T) {
	_, s, cookie, csrf := testServerMode(t, false)
	for _, target := range []string{
		"/api/apps/token",
		"/api/apps/accounts/legacy/applications?provider=workers",
		"/api/cloudflare/accounts/legacy/dns-token",
		"/api/cloudflare/accounts/legacy/zones?page=1",
		"/api/cloudflare/accounts/legacy/zones/11111111111111111111111111111111/records",
		"/api/tunnels/11111111-2222-4333-8444-555555555555/dns/scan",
		"/api/tunnels/11111111-2222-4333-8444-555555555555/dns/create",
	} {
		if response := call(s, http.MethodGet, target, "", cookie, csrf, ""); response.Code != http.StatusNotFound {
			t.Errorf("removed endpoint %s returned %d: %s", target, response.Code, response.Body)
		}
	}
	response := call(s, http.MethodPost, "/api/tunnels/11111111-2222-4333-8444-555555555555/dns", `{"revision":1,"domain":"not a domain"}`, cookie, csrf, "http://panel.test")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("cloudflared tunnel DNS route was removed with DNS management: %d %s", response.Code, response.Body)
	}
}

func TestPanelUpdateAPIRequiresAuthAndExplicitRestart(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	if w := call(s, "GET", "/api/panel-update/history", "", nil, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous update history: %d", w.Code)
	}
	if w := call(s, "GET", "/api/panel-update/history", "", cookie, "", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("authenticated update history: %d %s", w.Code, w.Body)
	}
	if w := call(s, "GET", "/api/panel-update/state", "", nil, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous update state: %d", w.Code)
	}
	if w := call(s, "GET", "/api/panel-update/state", "", cookie, "", ""); w.Code != http.StatusOK {
		t.Fatalf("authenticated update state: %d %s", w.Code, w.Body)
	}
	if w := call(s, "POST", "/api/panel-update/install", `{"version":"v0.2.0","source":"direct"}`, cookie, csrf, "http://panel.test"); w.Code != http.StatusBadRequest {
		t.Fatalf("update without restart confirmation: %d %s", w.Code, w.Body)
	}
}

func TestExternalConfigValidationAndRevision(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	c := a.Config()
	c.Cloudflared.BinaryMode = "external"
	c.Cloudflared.ExternalPath = "/test/cloudflared"
	if _, _, err := a.Patch(c, true); err != nil {
		t.Fatal(err)
	}
	c = a.PublicConfig()
	c.Server.Port = 0
	b, _ := json.Marshal(c)
	if w := call(s, "PATCH", "/api/config", string(b), cookie, csrf, ""); w.Code != 400 {
		t.Fatalf("invalid external config: %d %s", w.Code, w.Body)
	}
	c = a.PublicConfig()
	b, _ = json.Marshal(c)
	if w := call(s, "PATCH", "/api/config", string(b), cookie, csrf, ""); w.Code != 200 {
		t.Fatalf("external path preserved: %d", w.Code)
	}
	if w := call(s, "PATCH", "/api/config", string(b), cookie, csrf, ""); w.Code != 409 {
		t.Fatalf("stale revision: %d", w.Code)
	}
}

func TestRuntimeDriverCannotChangeWithManagedTunnels(t *testing.T) {
	a, _, _, _ := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", Revision: 1, Ownership: "managed", RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	for _, update := range []func(*config.Config){
		func(c *config.Config) { c.Runtime.Mode = "systemd" },
		func(c *config.Config) { c.Runtime.SystemdScope = "system" },
	} {
		current := a.Config()
		update(&current)
		if _, _, err := a.Patch(current, false); !errors.Is(err, tasks.ErrBusy) {
			t.Fatalf("runtime driver change was not rejected: %v", err)
		}
	}
	if c := a.Config(); c.Runtime.Mode != "process" || c.Runtime.SystemdScope != "user" {
		t.Fatalf("rejected runtime change mutated config: %+v", c.Runtime)
	}
}

func TestSourceRejectedBeforeTask(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	w := call(s, "POST", "/api/cloudflared/install", `{"source":"unknown","version":"2026.11.2","restartRunning":true}`, cookie, csrf, "")
	if w.Code != 400 {
		t.Fatalf("invalid source: %d", w.Code)
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("invalid request created a task")
	}
}

func TestUpdateKeepingTunnelsStoppedRequiresConfirmation(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	a.Cloudflared.AssetName = "fixture-binary"
	w := call(s, "POST", "/api/cloudflared/install", `{"source":"direct","restartRunning":false}`, cookie, csrf, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "confirmation") || len(a.Tasks.List()) != 0 {
		t.Fatalf("missing stop confirmation accepted: %d %s", w.Code, w.Body)
	}
}
