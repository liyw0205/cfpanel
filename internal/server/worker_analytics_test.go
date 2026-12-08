package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestWorkerAnalyticsAuthenticationCredentialsAndCache(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	account, token, calls := strings.Repeat("c", 32), "global-analytics-fixture", 0
	if err := a.Accounts.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	credential := cloudflareapi.TokenCredential{Schema: 1, AccountID: account, Token: token, Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	denied := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong provider Token or mutation attempted")
		}
		if denied {
			_, _ = w.Write([]byte(`{"errors":[{"message":"access denied secret-fixture-echo"}],"data":null}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"accountTag": account, "summary": []any{}, "series": []any{}, "statuses": []any{}}}}}})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	base := "/api/apps/accounts/legacy/workers/example/analytics"
	if response := call(s, "GET", base, "", nil, "", ""); response.Code != 401 || calls != 0 {
		t.Fatal("anonymous analytics allowed", response.Code)
	}
	for _, path := range []string{base + "?range=90d", "/api/apps/accounts/missing/workers/example/analytics"} {
		if response := call(s, "GET", path, "", cookie, csrf, ""); response.Code < 400 || calls != 0 {
			t.Fatal("invalid scope reached API")
		}
	}
	if response := call(s, "POST", base, "{}", cookie, csrf, "http://panel.test"); response.Code != 404 || calls != 0 {
		t.Fatal("analytics accepts arbitrary mutations")
	}
	var first cloudflareapi.WorkerAnalytics
	for i := 0; i < 2; i++ {
		response := call(s, "GET", base, "", cookie, csrf, "")
		var value cloudflareapi.WorkerAnalytics
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &value) != nil || response.Header().Get("Cache-Control") != "no-store" || bytes.Contains(response.Body.Bytes(), []byte(token)) || value.Cached != (i == 1) || calls != 1 {
			t.Fatalf("cache response %d: %s", response.Code, response.Body)
		}
		if i == 0 {
			first = value
		} else if !value.CheckedAt.Equal(first.CheckedAt) {
			t.Fatal("cache rewrote original checked time")
		}
	}
	// An enabled Workers override invalidates the global credential's cached data.
	token = "worker-analytics-fixture"
	credential.Token = token
	if err := a.Store.WriteJSON("cloudflare/workers-token.json", credential); err != nil {
		t.Fatal(err)
	}
	if response := call(s, "GET", base, "", cookie, csrf, ""); response.Code != 200 || calls != 2 {
		t.Fatalf("override did not replace cache: %d %s", response.Code, response.Body)
	}
	// Failure does not remove the saved token or modify its services.
	denied = true
	before, _ := a.Store.Read("cloudflare/workers-token.json", 64<<10)
	for i := 0; i < 2; i++ {
		response := call(s, "GET", base+"?range=1h", "", cookie, csrf, "")
		if response.Code != 502 || strings.Contains(response.Body.String(), "secret-fixture-echo") || !strings.Contains(response.Body.String(), "Account Analytics Read") || calls != 3 {
			t.Fatalf("analytics failure: %d %s", response.Code, response.Body)
		}
	}
	after, _ := a.Store.Read("cloudflare/workers-token.json", 64<<10)
	if !bytes.Equal(before, after) {
		t.Fatal("analytics altered Token configuration")
	}
	denied = false
	disabled := false
	credential.Schema = 2
	credential.Enabled = &disabled
	if err := a.Store.WriteJSON("cloudflare/workers-token.json", credential); err != nil {
		t.Fatal(err)
	}
	token = "global-analytics-fixture"
	if response := call(s, "GET", base, "", cookie, csrf, ""); response.Code != 200 || calls != 4 {
		t.Fatal("disabled override did not fall back to global", response.Code)
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("analytics created a mutation task")
	}
}
