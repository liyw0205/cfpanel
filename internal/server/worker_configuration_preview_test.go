package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerConfigurationPreviewHTTP(t *testing.T) {
	for _, mode := range []string{"same", "changed", "source-drift", "token", "revision", "account", "replacement", "domain-conflict", "dns-conflict", "route-conflict", "zone-denied", "upstream", "cancel", "unmanaged", "pending"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			account, zone, name, token := strings.Repeat("a", 32), strings.Repeat("b", 32), "routing-worker", "routing-fixture-token"
			prefix := "/accounts/" + account + "/workers"
			script := prefix + "/scripts/" + name
			fixture := &workerRoutingFixture{}
			previewing, altered, schedules, zoneReads := false, false, 0, 0
			var record *apps.Record
			var cancelRead context.CancelFunc
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					fixture.writes.Add(1)
					w.WriteHeader(400)
					return
				}
				send := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
				if previewing && mode == "upstream" {
					w.WriteHeader(403)
					return
				}
				switch r.URL.Path {
				case prefix + "/scripts":
					tag := strings.Repeat("c", 32)
					if previewing && mode == "replacement" {
						tag = strings.Repeat("f", 32)
					}
					send([]any{map[string]any{"id": name, "tag": tag, "etag": "fixture-etag", "has_modules": false}})
				case script:
					w.Header().Set("Content-Type", "application/javascript")
					code := "addEventListener('fetch', event => event.respondWith(new Response('private-original')))"
					if previewing && (mode == "changed" || mode == "source-drift" && schedules > 0) {
						code += "; // private-changed"
					}
					_, _ = io.WriteString(w, code)
				case script + "/schedules":
					schedules++
					if previewing && cancelRead != nil {
						cancelRead()
					}
					if previewing && !altered {
						altered = true
						switch mode {
						case "token":
							var credential apps.Credential
							if err := a.Store.ReadJSON(cloudflareapi.GlobalTokenPath, &credential); err != nil {
								t.Error(err)
							}
							credential.Token = "routing-fixture-replaced"
							if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
								t.Error(err)
							}
						case "revision":
							updated := *record
							updated.Revision++
							if err := a.Store.WriteJSON(apps.RecordPath("legacy", "workers", name), updated); err != nil {
								t.Error(err)
							}
						case "account":
							if err := a.Store.WriteJSON("cloudflare/accounts/registry.json", map[string]any{"schema": 1, "legacyAccountId": strings.Repeat("f", 32), "profiles": []any{}}); err != nil {
								t.Error(err)
							}
							if err := a.Accounts.Reload(); err != nil {
								t.Error(err)
							}
						}
					}
					send(map[string]any{"schedules": []any{map[string]string{"cron": "0 0 * * *"}}})
				case "/zones/" + zone:
					if previewing {
						zoneReads++
					}
					if previewing && mode == "zone-denied" && zoneReads == 3 {
						w.WriteHeader(403)
						return
					}
					send(map[string]any{"id": zone, "name": "example.com", "status": "active", "account": map[string]string{"id": account}})
				case prefix + "/domains":
					if previewing && (mode == "domain-conflict" || mode == "dns-conflict") {
						if mode == "dns-conflict" {
							send([]any{})
							return
						}
						// Complete routing omits domains belonging to a different Worker.
						send([]any{map[string]any{"id": strings.Repeat("e", 32), "hostname": "app.example.com", "service": "other-worker", "environment": "production", "zone_id": zone, "zone_name": "example.com"}})
						return
					}
					fixture.serve(w, r)
				case "/zones/" + zone + "/dns_records":
					send([]any{map[string]string{"id": "fixture-dns", "name": "app.example.com"}})
				case prefix + "/services/" + name:
					if previewing && mode == "replacement" {
						send(map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": map[string]string{"id": name, "tag": strings.Repeat("f", 32), "etag": "fixture-etag"}}, "environments": []any{map[string]string{"environment": "production"}}})
						return
					}
					fixture.serve(w, r)
				case prefix + "/services/" + name + "/environments/production/routes":
					if previewing && mode == "route-conflict" {
						send([]any{})
						return
					}
					fixture.serve(w, r)
				case "/zones/" + zone + "/workers/routes":
					if previewing && mode == "route-conflict" {
						send([]any{map[string]string{"id": strings.Repeat("d", 32), "pattern": "example.com/*", "script": "other-worker"}})
						return
					}
					fixture.serve(w, r)
				default:
					fixture.serve(w, r)
				}
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			ctx := context.Background()
			if err := a.Apps.Configure(ctx, "legacy", account, token, "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			current, err := a.Apps.RefreshWorker(ctx, "legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			adopted, err := a.Apps.AdoptWorker(ctx, "legacy", name, current.Worker.Fingerprint)
			if err != nil {
				t.Fatal(err)
			}
			record = &adopted
			base := "/api/apps/accounts/legacy/workers/" + name + "/history"
			body, _ := json.Marshal(apps.WorkerConfigurationRequest{ConfirmName: name, Revision: record.Revision})
			response := call(s, "POST", base, string(body), cookie, csrf, "http://panel.test")
			var started tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &started) != nil {
				t.Fatal(response.Code, response.Body)
			}
			if done := waitForTask(t, a.Tasks, started.ID); done.State != "succeeded" {
				t.Fatal(done)
			}
			path := base + "/" + started.ID + "/preview"
			beforeReads := fixture.reads.Load()
			for _, request := range []struct {
				method, path  string
				status        int
				authenticated bool
			}{
				{"GET", path, 401, false}, {"POST", path, 404, true}, {"GET", base + "/invalid/preview", 400, true}, {"GET", base + "/" + started.ID + "/other", 404, true},
			} {
				c := cookie
				if !request.authenticated {
					c = nil
				}
				if result := call(s, request.method, request.path, `{}`, c, csrf, "http://panel.test"); result.Code != request.status {
					t.Fatal("auth/method", result.Code, result.Body)
				}
			}
			if fixture.reads.Load() != beforeReads {
				t.Fatal("invalid request read cloud")
			}
			if mode == "unmanaged" {
				if err := a.Store.Remove(apps.RecordPath("legacy", "workers", name)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "pending" {
				record.Schema = 25
				record.CronIntent = &apps.WorkerCronIntent{Fingerprint: strings.Repeat("8", 64), TaskID: strings.Repeat("2", 24), CreatedAt: record.UpdatedAt}
				if err := a.Store.WriteJSON(apps.RecordPath("legacy", "workers", name), record); err != nil {
					t.Fatal(err)
				}
			}
			recordBefore, _ := a.Store.Read(apps.RecordPath("legacy", "workers", name), 1<<20)
			historyBefore, _ := json.Marshal(a.Tasks.List())
			previewing, schedules = true, 0
			if mode == "cancel" {
				reads := fixture.reads.Load()
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				if _, err := a.Apps.PreviewWorkerConfiguration(cancelled, "legacy", name, started.ID); err != context.Canceled {
					t.Fatal("cancel ignored", err)
				}
				if fixture.reads.Load() != reads {
					t.Fatal("pre-cancelled preview read cloud")
				}
				live, cancel := context.WithCancel(ctx)
				defer cancel()
				cancelRead = cancel
				if _, err := a.Apps.PreviewWorkerConfiguration(live, "legacy", name, started.ID); !errors.Is(err, context.Canceled) {
					t.Fatal("in-flight cancel ignored", err)
				}
				if fixture.writes.Load() != 0 {
					t.Fatal("cancelled preview wrote cloud")
				}
				return
			}
			response = call(s, "GET", path, "", cookie, "", "")
			if mode == "source-drift" || mode == "token" || mode == "revision" || mode == "account" || mode == "upstream" || mode == "unmanaged" || mode == "pending" {
				if response.Code < 400 || strings.Contains(response.Body.String(), `"changes"`) {
					t.Fatal("unsafe preview returned", response.Code, response.Body)
				}
			} else {
				var preview apps.WorkerConfigurationPreview
				if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &preview) != nil || preview.CheckedAt.IsZero() || len(preview.Fingerprint) != 64 || preview.Revision != record.Revision {
					t.Fatal("incomplete preview", response.Code, response.Body)
				}
				if mode == "same" {
					for _, change := range preview.Changes {
						if change.Action != "same" {
							t.Fatal("fabricated change", change)
						}
					}
				}
				codes := map[string]string{"replacement": "worker_replaced", "domain-conflict": "domain_conflict", "dns-conflict": "domain_unverified", "route-conflict": "route_conflict", "zone-denied": "zone_unverified"}
				if code := codes[mode]; code != "" {
					found := false
					for _, issue := range preview.Issues {
						found = found || issue.Code == code
					}
					if !found {
						t.Fatal("target issue omitted", mode, preview)
					}
				}
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("preview permits caching")
			}
			for _, value := range []string{token, "private-original", "private-changed", "private-routing-fixture", "canRestore", "addEventListener", "versionMetadata"} {
				if strings.Contains(response.Body.String(), value) {
					t.Fatal("preview leaked private content or replay permission", value)
				}
			}
			recordAfter, _ := a.Store.Read(apps.RecordPath("legacy", "workers", name), 1<<20)
			historyAfter, _ := json.Marshal(a.Tasks.List())
			if mode != "revision" && !bytes.Equal(recordBefore, recordAfter) || !bytes.Equal(historyBefore, historyAfter) || fixture.writes.Load() != 0 {
				t.Fatal("preview changed records, task log or cloud")
			}
			items, err := a.Apps.WorkerHistory("legacy", name)
			if mode != "account" && (err != nil || len(items) != 1 || items[0].ID != started.ID) {
				t.Fatal("preview changed history", err, items)
			}
			cached, err := a.Apps.CachedWorkerRouting("legacy", name)
			if mode != "token" && mode != "account" && (err != nil || !cached.CacheMiss || cached.State != nil) {
				t.Fatal("preview populated routing cache", err)
			}
		})
	}
}
