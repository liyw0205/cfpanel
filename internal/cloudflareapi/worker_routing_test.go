package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestWorkerRoutingCompleteReadAndDrift(t *testing.T) {
	for _, mode := range []string{"complete", "empty", "pagination", "unknown-domain", "unknown-route", "legacy-pattern", "domain-drift", "route-drift", "dev-drift", "unknown-drift", "tag-drift", "partial-routes", "failed-domain-page", "foreign-zone", "unmatched-route", "unindexed-zone-route", "multiple-environments", "address-unavailable"} {
		t.Run(mode, func(t *testing.T) {
			account, zone, tag, routeID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32), strings.Repeat("d", 32)
			name, passes, writes := "routing-fixture", 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture" {
					writes++
					w.WriteHeader(400)
					return
				}
				prefix := "/accounts/" + account + "/workers"
				service := prefix + "/services/" + name
				send := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
				pattern := "example.com/*"
				if mode == "legacy-pattern" {
					pattern = "example.com/api/*/v1"
				}
				if mode == "route-drift" && passes > 1 {
					pattern = "example.com/api/*"
				}
				switch r.URL.Path {
				case prefix + "/scripts":
					passes++
					identity := tag
					if mode == "tag-drift" && passes > 1 {
						identity = strings.Repeat("e", 32)
					}
					send([]any{map[string]any{"id": name, "tag": identity, "etag": "fixture-etag", "has_modules": true}})
				case prefix + "/scripts/" + name + "/settings":
					send(map[string]any{"bindings": []any{}, "compatibility_date": "2026-12-01"})
				case service:
					envs := []any{map[string]string{"environment": "production"}}
					if mode == "multiple-environments" {
						envs = append(envs, map[string]string{"environment": "staging"})
					}
					send(map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": map[string]string{"id": name, "tag": tag, "etag": "fixture-etag"}}, "environments": envs})
				case service + "/environments/production/routes":
					items := []any{map[string]any{"id": routeID, "pattern": pattern, "script": name, "zone_id": zone, "zone_name": "example.com"}}
					if mode == "empty" {
						items = []any{}
					}
					if mode == "partial-routes" {
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"total_pages": 2}})
					} else {
						send(items)
					}
				case prefix + "/domains":
					page, _ := strconv.Atoi(r.URL.Query().Get("page"))
					item := map[string]any{"id": strings.Repeat("f", 32), "hostname": "app.example.com", "zone_id": zone, "zone_name": "example.com", "service": name, "environment": "production", "enabled": true, "previews_enabled": false}
					if mode == "domain-drift" && passes > 1 {
						item["enabled"] = false
					}
					if mode == "unknown-domain" || mode == "unknown-drift" {
						item["future"] = map[string]any{"api_token": "private-fixture", "value": 1}
						if mode == "unknown-drift" && passes > 1 {
							item["future"] = map[string]any{"api_token": "private-fixture", "value": 2}
						}
					}
					items := []any{item}
					if mode == "empty" {
						items = []any{}
					}
					if mode == "pagination" || mode == "failed-domain-page" {
						if page == 1 {
							item["service"] = "other-worker"
							item["id"] = strings.Repeat("9", 32)
						} else if mode == "failed-domain-page" {
							w.WriteHeader(403)
							return
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": page, "total_pages": 2, "total_count": 2}})
					} else {
						send(items)
					}
				case "/zones/" + zone:
					owner := account
					if mode == "foreign-zone" {
						owner = strings.Repeat("1", 32)
					}
					send(map[string]any{"id": zone, "name": "example.com", "account": map[string]string{"id": owner}})
				case "/zones/" + zone + "/workers/routes":
					item := map[string]any{"id": routeID, "pattern": pattern, "script": name}
					if mode == "unknown-route" {
						item["future"] = "private-fixture"
					}
					if mode == "unmatched-route" {
						item["script"] = "other-worker"
					}
					var otherScript any
					if mode == "unindexed-zone-route" {
						otherScript = name
					}
					send([]any{item, map[string]any{"id": strings.Repeat("2", 32), "pattern": "example.com/private/*", "script": otherScript}})
				case prefix + "/scripts/" + name + "/subdomain":
					send(map[string]bool{"enabled": !(mode == "dev-drift" && passes > 1), "previews_enabled": false})
				case prefix + "/subdomain":
					if mode == "address-unavailable" {
						w.WriteHeader(403)
						return
					}
					send(map[string]string{"subdomain": "fixture"})
				default:
					t.Errorf("unexpected read %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			state, err := client.ReadWorkerRoutingState(context.Background(), "fixture", account, name)
			ok := mode == "complete" || mode == "empty" || mode == "pagination" || mode == "unknown-domain" || mode == "unknown-route" || mode == "legacy-pattern" || mode == "address-unavailable"
			if !ok {
				if err == nil || state.Fingerprint != "" {
					t.Fatalf("unsafe baseline returned: %+v %v", state, err)
				}
			} else {
				if err != nil || state.Name != name || state.Tag != tag || state.Fingerprint == "" || state.Domains == nil || state.Routes == nil || passes != 2 {
					t.Fatalf("complete baseline: %+v %v", state, err)
				}
				if mode != "empty" && (len(state.Domains) != 1 || len(state.Routes) != 1 || state.Routes[0].ZoneID != zone) {
					t.Fatalf("lost account-scoped associations: %+v", state)
				}
				if mode == "unknown-domain" && state.Domains[0].Editable || (mode == "unknown-route" || mode == "legacy-pattern") && state.Routes[0].Editable {
					t.Fatal("unsupported associations writable")
				}
				data, _ := json.Marshal(state)
				if strings.Contains(string(data), "private-fixture") || strings.Contains(string(data), "api_token") {
					t.Fatal("unknown raw fields leaked")
				}
			}
			if writes != 0 {
				t.Fatal("routing read mutated upstream")
			}
		})
	}
}
