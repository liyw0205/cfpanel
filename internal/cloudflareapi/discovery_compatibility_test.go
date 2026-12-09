package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestWorkerDiscoveryUsesCurrentNamesAndReadsEveryPage(t *testing.T) {
	for _, mode := range []string{"complete", "no-metadata", "duplicate", "null", "later-failure", "later-permission"} {
		t.Run(mode, func(t *testing.T) {
			reads := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/workers/workers") || r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("order_by") != "name" || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Errorf("unexpected discovery request %s", r.URL)
				}
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if page == 2 && (mode == "later-failure" || mode == "later-permission") {
					status := http.StatusServiceUnavailable
					if mode == "later-permission" {
						status = http.StatusForbidden
					}
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
					return
				}
				batch := []any{}
				count := 1
				if mode == "no-metadata" && page == 1 {
					count = 100
				}
				for i := 0; i < count; i++ {
					index := (page-1)*100 + i
					if page == 2 && mode == "duplicate" {
						index = 0
					}
					batch = append(batch, map[string]any{"id": fmt.Sprintf("%032x", index+1), "name": fmt.Sprintf("existing-worker-%03d", index), "created_on": "2026-01-01T00:00:00Z", "updated_on": "2026-12-09T00:00:00Z"})
				}
				var result any = batch
				if mode == "null" {
					result = nil
				}
				envelope := map[string]any{"success": true, "result": result}
				if mode != "no-metadata" {
					envelope["result_info"] = map[string]int{"page": page, "total_pages": 2, "total_count": 2}
				}
				_ = json.NewEncoder(w).Encode(envelope)
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.DiscoverApplications(context.Background(), "fixture-token", strings.Repeat("a", 32), "workers")
			if mode == "complete" || mode == "no-metadata" {
				expected := 2
				if mode == "no-metadata" {
					expected = 101
				}
				if err != nil || len(items) != expected || reads != 2 || items[0].Name != "existing-worker-000" || items[0].ModifiedAt != "2026-12-09T00:00:00Z" {
					t.Fatalf("missing account Workers: %d reads=%d err=%v", len(items), reads, err)
				}
			} else if err == nil || items != nil {
				t.Fatal("partial or malformed discovery was accepted", mode)
			}
		})
	}
}

func TestWorkerDiscoveryPermissionCompatibilityRequiresCompleteAuthorizedLegacyList(t *testing.T) {
	for _, mode := range []string{"authorized", "empty", "denied", "invalid-token", "malformed", "null", "later-failure"} {
		t.Run(mode, func(t *testing.T) {
			accountID := strings.Repeat("a", 32)
			currentReads, legacyReads := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer account-token-fixture" {
					t.Error("compatibility used a different credential or a mutation")
				}
				switch r.URL.Path {
				case "/accounts/" + accountID + "/workers/workers":
					currentReads++
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
				case "/accounts/" + accountID + "/workers/scripts":
					legacyReads++
					switch mode {
					case "empty":
						_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
					case "denied", "invalid-token":
						status := http.StatusForbidden
						if mode == "invalid-token" {
							status = http.StatusUnauthorized
						}
						w.WriteHeader(status)
						_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
					case "malformed":
						_, _ = w.Write([]byte(`{"success":`))
					case "null":
						_, _ = w.Write([]byte(`{"success":true,"result":null}`))
					default:
						if mode == "later-failure" {
							if r.URL.Query().Get("page") == "2" {
								w.WriteHeader(http.StatusServiceUnavailable)
								_, _ = w.Write([]byte(`{"success":false}`))
								return
							}
							_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"classic-worker"}],"result_info":{"page":1,"total_pages":2,"total_count":2}}`))
							return
						}
						_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"classic-worker","tag":"legacy-tag","etag":"legacy-etag","has_modules":true}]}`))
					}
				default:
					t.Error("compatibility changed the selected account", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			result, err := client.DiscoverApplicationList(context.Background(), "account-token-fixture", accountID, "workers")
			expectedLegacyReads := 1
			if mode == "later-failure" {
				expectedLegacyReads = 2
			}
			if currentReads != 1 || legacyReads != expectedLegacyReads {
				t.Fatal("unexpected compatibility requests", currentReads, legacyReads)
			}
			if mode == "authorized" || mode == "empty" {
				if err != nil || result.Items == nil || result.Source != "scripts" || !result.Limited {
					t.Fatal("authorized legacy index not identified", result, err)
				}
				if mode == "authorized" && (len(result.Items) != 1 || result.Items[0].Name != "classic-worker" || result.Items[0].Tag != "legacy-tag" || result.Items[0].ETag != "legacy-etag") {
					t.Fatal("legacy identity was lost", result.Items)
				}
			} else if err == nil || result.Items != nil || result.Source != "" || result.Limited {
				t.Fatal("failed or partial legacy list was accepted", result, err)
			}
		})
	}
}

func TestWorkerDiscoveryFallsBackOnlyForUnsupportedCurrentEndpoint(t *testing.T) {
	for _, mode := range []string{"unsupported", "forbidden", "unauthorized", "network-error", "invalid-404", "invalid-current", "empty"} {
		t.Run(mode, func(t *testing.T) {
			legacyReads := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/scripts") {
					legacyReads++
					_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"classic-worker","etag":"legacy-etag","tag":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","has_modules":true}]}`))
					return
				}
				switch mode {
				case "empty":
					_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
				case "invalid-current":
					_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]}`))
				case "invalid-404":
					w.WriteHeader(404)
					_, _ = w.Write([]byte("not JSON"))
				default:
					status := map[string]int{"unsupported": 404, "forbidden": 403, "unauthorized": 401, "network-error": 503}[mode]
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":7003}]}`))
				}
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.DiscoverApplications(context.Background(), "fixture-token", strings.Repeat("a", 32), "workers")
			if mode == "unsupported" {
				if err != nil || legacyReads != 1 || len(items) != 1 || items[0].Name != "classic-worker" || items[0].ETag != "legacy-etag" {
					t.Fatalf("legacy fallback: %+v %d %v", items, legacyReads, err)
				}
			} else if mode == "empty" {
				if err != nil || legacyReads != 0 || len(items) != 0 {
					t.Fatal("complete empty account was not accepted")
				}
			} else if err == nil || items != nil || legacyReads != 0 {
				t.Fatal("failure silently downgraded to a legacy list", mode)
			}
		})
	}
}
