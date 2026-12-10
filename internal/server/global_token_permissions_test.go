package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestGlobalTokenPermissionsCollectAllScopesAndPreservePreviousOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statuses  []int
		malformed bool
		saved     bool
		invalid   bool
		services  string
	}{
		{"partial-permission", []int{403, 200, 403}, false, true, false, "pages"},
		{"all-denied", []int{403, 403, 403}, false, false, false, ""},
		{"invalid-token", []int{401, 401, 401}, false, false, true, ""},
		{"invalid-despite-readable-scope", []int{200, 401, 403}, false, false, true, "dns"},
		{"temporary-upstream", []int{200, 503, 200}, false, false, false, "dns,workers"},
		{"rate-limit", []int{200, 429, 200}, false, false, false, "dns,workers"},
		{"malformed-forbidden", []int{200, 403, 200}, true, false, false, "dns,workers"},
		{"malformed-dns-forbidden", []int{403, 200, 200}, true, false, false, "pages,workers"},
		{"incomplete-result", []int{200, 200, 200}, false, false, false, "dns,workers"},
		{"missing-resource", []int{200, 404, 200}, false, false, false, "dns,workers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			identity := strings.Repeat("a", 32)
			seen := map[string]int{}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("Token verification mutated Cloudflare")
				}
				service := "workers"
				index := 2
				if r.URL.Path == "/zones" {
					service, index = "dns", 0
				} else if strings.HasSuffix(r.URL.Path, "/pages/projects") {
					service, index = "pages", 1
				}
				candidate := r.Header.Get("Authorization") == "Bearer candidate-secret-fixture"
				if candidate {
					seen[service]++
					if tc.name == "incomplete-result" && service == "pages" {
						_, _ = w.Write([]byte(`{"success":true,"result":null}`))
						return
					}
					if tc.statuses[index] != 200 {
						w.WriteHeader(tc.statuses[index])
						if tc.malformed {
							_, _ = w.Write([]byte("incomplete candidate-secret-fixture"))
						} else {
							_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"candidate-secret-fixture"}]}`))
						}
						return
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{}, "result_info": map[string]any{"page": 1, "per_page": cloudflared.DNSZonePageSize, "total_pages": 1, "total_count": 0}})
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
			if err := a.Apps.ConfigureToken(context.Background(), "legacy", identity, "previous-secret-fixture", "workers", 0, []string{"workers"}, false, true); err != nil {
				t.Fatal(err)
			}
			previous, _ := cloudflareapi.ReadGlobalToken(a.Store)
			response := call(s, "PUT", "/api/apps/token", `{"profileId":"legacy","accountId":"`+identity+`","token":"candidate-secret-fixture","revision":1,"services":["dns","pages","workers"]}`, cookie, csrf, "http://panel.test")
			if response.Code != 202 {
				t.Fatalf("request: %d %s", response.Code, response.Body)
			}
			var started tasks.Task
			_ = json.Unmarshal(response.Body.Bytes(), &started)
			finished := waitForTask(t, a.Tasks, started.ID)
			if (finished.State == "succeeded") != tc.saved || finished.Result["saved"] != tc.saved {
				t.Fatalf("wrong save outcome: %+v", finished)
			}
			encoded, _ := json.Marshal(finished.Result)
			var result struct {
				Services     []string `json:"services"`
				InvalidToken bool     `json:"invalidToken"`
				Checks       []struct {
					Service string `json:"service"`
					State   string `json:"state"`
				} `json:"checks"`
			}
			_ = json.Unmarshal(encoded, &result)
			if len(result.Checks) != 3 || strings.Join(result.Services, ",") != tc.services || result.InvalidToken != tc.invalid {
				t.Fatalf("incomplete scope result: %s", encoded)
			}
			for _, service := range []string{"dns", "pages", "workers"} {
				expected := 1
				if service == "workers" && (tc.statuses[2] == http.StatusOK || tc.statuses[2] == http.StatusForbidden && !tc.malformed) {
					expected = 2 // Current metadata and legacy script indexes are both checked.
				}
				if seen[service] != expected {
					t.Fatalf("scope %s discovery requests: want %d, got %v", service, expected, seen)
				}
			}
			for i, check := range result.Checks {
				if tc.malformed && tc.statuses[i] == 403 && check.State != "unavailable" {
					t.Fatal("malformed response was mistaken for missing permission")
				}
			}
			current, err := cloudflareapi.ReadGlobalToken(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			if tc.saved {
				if current.Token != "candidate-secret-fixture" || current.Revision != 2 || strings.Join(*current.Services, ",") != tc.services || current.VerifiedService != "pages" {
					t.Fatalf("wrong saved credential: revision=%d services=%v", current.Revision, current.Services)
				}
			} else if current.Token != previous.Token || current.Revision != previous.Revision || !current.CheckedAt.Equal(previous.CheckedAt) || strings.Join(*current.Services, ",") != "workers" {
				t.Fatal("failed validation changed previous credential")
			}
			for _, task := range a.Tasks.List() {
				encoded, _ := json.Marshal(task)
				if strings.Contains(string(encoded), "secret-fixture") {
					t.Fatal("Token or upstream echo leaked into tasks")
				}
			}
		})
	}
}

func TestGlobalTokenNewlyEnabledScopesVerifyWithoutReenteringSavedToken(t *testing.T) {
	a, _, _, _ := testServer(t)
	identity := strings.Repeat("a", 32)
	seen := map[string]int{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer saved-token-fixture" || r.Method != http.MethodGet {
			t.Error("scope verification used wrong credential or mutated Cloudflare")
		}
		seen[r.URL.Path]++
		if r.URL.Path == "/zones" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	if err := a.Apps.ConfigureToken(context.Background(), "legacy", identity, "saved-token-fixture", "workers", 0, []string{"workers"}, false, true); err != nil {
		t.Fatal(err)
	}
	clear(seen)
	result, err := a.Apps.ConfigureGlobalToken(context.Background(), "legacy", identity, "", 1, []string{"dns", "pages", "workers"})
	if err != nil || !result.Saved || strings.Join(result.Services, ",") != "pages,workers" || len(result.Checks) != 2 || seen["/zones"] != 1 || seen["/accounts/"+identity+"/pages/projects"] != 1 || len(seen) != 2 {
		t.Fatalf("new scopes not verified or already enabled scopes rechecked: %+v %v %v", result, err, seen)
	}
	global, _ := cloudflareapi.ReadGlobalToken(a.Store)
	if global.Token != "saved-token-fixture" || global.Revision != 2 || strings.Join(*global.Services, ",") != "pages,workers" {
		t.Fatal("scope save lost the saved Token")
	}
	clear(seen)
	result, err = a.Apps.ConfigureGlobalToken(context.Background(), "legacy", identity, "", 2, []string{})
	if err != nil || !result.Saved || len(seen) != 0 || len(result.Services) != 0 {
		t.Fatal("disabling all scopes contacted Cloudflare or failed")
	}
}

func TestGlobalTokenPermissionResultDoesNotBypassRevisionOrChangeIndependentToken(t *testing.T) {
	a, _, _, _ := testServer(t)
	identity := strings.Repeat("a", 32)
	ctx := context.Background()
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Header.Get("Authorization") == "Bearer denied-independent-fixture" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "previous-global-fixture", "workers", 0, []string{"workers"}, false, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "previous-independent-fixture", "workers", 0, nil, true, false); err != nil {
		t.Fatal(err)
	}
	before := reads
	result, err := a.Apps.ConfigureGlobalToken(ctx, "legacy", identity, "candidate-global-fixture", 0, []string{"workers"})
	if !errors.Is(err, apps.ErrRevision) || result.Saved || reads != before {
		t.Fatal("stale revision reached verification or saved")
	}
	guard := a.Apps.BeforeGlobalWrite
	a.Apps.BeforeGlobalWrite = func() error {
		if guard != nil {
			if err := guard(); err != nil {
				return err
			}
		}
		current, err := cloudflareapi.ReadGlobalToken(a.Store)
		if err != nil {
			return err
		}
		current.Revision++
		return a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, current)
	}
	result, err = a.Apps.ConfigureGlobalToken(ctx, "legacy", identity, "candidate-global-fixture", 1, []string{"workers", "pages"})
	if !errors.Is(err, apps.ErrRevision) || result.Saved || len(result.Checks) != 2 {
		t.Fatalf("late conflict bypassed save guard: %+v %v", result, err)
	}
	global, _ := cloudflareapi.ReadGlobalToken(a.Store)
	if global.Token != "previous-global-fixture" || global.Revision != 2 {
		t.Fatal("late conflict replaced saved global Token")
	}
	if err := a.Apps.ConfigureToken(ctx, "legacy", identity, "denied-independent-fixture", "workers", 1, nil, true, false); err == nil {
		t.Fatal("independent Token silently accepted denied permissions")
	}
	independent, err := a.Store.Read("cloudflare/workers-token.json", 64<<10)
	if err != nil || !strings.Contains(string(independent), "previous-independent-fixture") || strings.Contains(string(independent), "denied-independent-fixture") {
		t.Fatal("failed independent validation discarded previous Token")
	}
}
