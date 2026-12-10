package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

// Older lifecycle fixtures implement the script index, not the current Worker index.
func legacyWorkerDiscoveryFixture(handler http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/workers/workers") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":7003}]}`))
			return
		}
		handler(w, r)
	})
}

func TestAccountTokenWorkerDiscoveryUsesCompatibleAccess(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	identity := strings.Repeat("a", 32)
	currentReads, legacyReads := 0, 0
	denyLegacy := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer account-token-fixture" {
			t.Error("wrong credential or cloud mutation")
		}
		if r.URL.Path == "/zones" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}, "result_info": map[string]int{"page": 1, "per_page": cloudflared.DNSZonePageSize, "total_pages": 1, "total_count": 0}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/workers/workers") {
			currentReads++
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":7003}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") {
			legacyReads++
			if denyLegacy {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"existing-worker","tag":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","has_modules":true}]}`))
			return
		}
		t.Error("unexpected endpoint", r.URL.Path)
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"success":false}`))
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	request := func(path, method, body string) tasks.Task {
		t.Helper()
		response := call(s, method, path, body, cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("request %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	task := request("/api/apps/token", "PUT", `{"profileId":"legacy","accountId":"`+identity+`","token":"account-token-fixture","revision":0,"services":["dns","workers"]}`)
	if task.State != "succeeded" || task.Result["saved"] != true {
		t.Fatal("account Token not saved", task)
	}
	// Validation and refresh must use the same discovery policy, not different APIs.
	if currentReads != 1 || legacyReads != 1 {
		t.Fatal("save did not verify current/compatible discovery", currentReads, legacyReads)
	}
	checks, _ := json.Marshal(task.Result["checks"])
	var verified []apps.TokenScopeCheck
	if err := json.Unmarshal(checks, &verified); err != nil || len(verified) != 2 || verified[1].State != "verified" || !verified[1].DiscoveryLimited || verified[1].Message == "" {
		t.Fatal("compatible Token validation did not report its discovery scope", string(checks), err)
	}
	refresh := request("/api/apps/accounts/legacy/refresh", "POST", `{"provider":"workers","automatic":false}`)
	if refresh.State != "succeeded" {
		t.Fatal("saved readable Token cannot refresh Workers", refresh)
	}
	cached, err := a.Apps.Cached("legacy", "workers")
	if err != nil || len(cached.Items) != 1 || cached.Items[0].Name != "existing-worker" || cached.CacheMiss {
		t.Fatal("compatible Worker not displayed", cached, err)
	}
	encoded, _ := json.Marshal(cached)
	var flags map[string]any
	_ = json.Unmarshal(encoded, &flags)
	if flags["discoverySource"] != "scripts" || flags["discoveryLimited"] != true || refresh.Result["discoveryLimited"] != true {
		t.Fatal("legacy-only discovery presented as a complete modern index", flags, refresh.Result)
	}
	global, _ := cloudflareapi.ReadGlobalToken(a.Store)
	if global.Revision != 1 || global.Services == nil || strings.Join(*global.Services, ",") != "dns,workers" {
		t.Fatal("fallback changed Token/scopes")
	}
	denyLegacy = true
	failed := request("/api/apps/accounts/legacy/refresh", "POST", `{"provider":"workers","automatic":false}`)
	if failed.State != "failed" {
		t.Fatal("both denied was mistaken for an empty list", failed)
	}
	cached, err = a.Apps.Cached("legacy", "workers")
	if err != nil || len(cached.Items) != 1 {
		t.Fatal("permission failure erased prior list", err)
	}
	for _, task := range a.Tasks.List() {
		data, _ := json.Marshal(task)
		if strings.Contains(string(data), "account-token-fixture") {
			t.Fatal("Token leaked into tasks")
		}
	}
	if err := a.Apps.ClearGlobal(global.Revision + 1); err != apps.ErrRevision {
		t.Fatal("revision guard changed", err)
	}
}

func TestWorkerCompatibilityFailureDoesNotShrinkGlobalScopes(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			a, _, _, _ := testServer(t)
			accountID := strings.Repeat("a", 32)
			legacyStatus := http.StatusOK
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
					t.Error("invalid compatibility request")
				}
				if strings.HasSuffix(r.URL.Path, "/workers/workers") {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":7003}]}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/workers/scripts") && legacyStatus != http.StatusOK {
					w.WriteHeader(legacyStatus)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}, "result_info": map[string]int{"page": 1, "per_page": cloudflared.DNSZonePageSize, "total_pages": 1, "total_count": 0}})
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
			ctx := context.Background()
			initial, err := a.Apps.ConfigureGlobalToken(ctx, "legacy", accountID, "previous-token-fixture", 0, []string{"dns", "workers"})
			if err != nil || !initial.Saved {
				t.Fatal("initial compatible Token was rejected", err)
			}
			legacyStatus = status
			result, err := a.Apps.ConfigureGlobalToken(ctx, "legacy", accountID, "candidate-token-fixture", 1, []string{"dns", "workers"})
			if err == nil || result.Saved || result.InvalidToken != (status == http.StatusUnauthorized) || len(result.Checks) != 2 {
				t.Fatal("legacy failure was downgraded to partial permission success", result, err)
			}
			want := "unavailable"
			if status == http.StatusUnauthorized {
				want = "invalid"
			}
			if result.Checks[1].State != want {
				t.Fatal("legacy failure incorrectly classified", result.Checks)
			}
			global, err := cloudflareapi.ReadGlobalToken(a.Store)
			if err != nil || global.Token != "previous-token-fixture" || global.Revision != 1 || global.Services == nil || strings.Join(*global.Services, ",") != "dns,workers" {
				t.Fatal("temporary or invalid-token failure discarded the saved scope", err)
			}
		})
	}
}
