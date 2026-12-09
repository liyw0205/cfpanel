package server

import (
	"archive/zip"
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
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerDeletionPlanSnapshotAndRecovery(t *testing.T) {
	for _, scenario := range []string{"success", "service-worker", "domain-lost", "route-lost", "route-rejected", "route-unknown", "worker-lost", "worker-unknown", "snapshot-failed", "preview-drift", "step-drift", "replacement", "absent-with-route", "absent-cleared"} {
		t.Run(scenario, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			ctx := context.Background()
			account, name := strings.Repeat("a", 32), "cleanup-worker"
			tag, etag, token := strings.Repeat("b", 32), "fixture-etag", "fixture-deletion-token"
			zone, domainID, routeID := strings.Repeat("c", 32), strings.Repeat("d", 32), strings.Repeat("e", 32)
			visible, domain, route := true, true, true
			pattern, mode := "example.com/api/*", ""
			writes := []string{}
			originalSource := "export default { fetch() { return new Response('before deletion') } }"
			modules := scenario != "service-worker"
			scriptType := "modules"
			if !modules {
				originalSource = "addEventListener('fetch', event => event.respondWith(new Response('original')));"
				scriptType = "service_worker"
			}
			recordPath := apps.RecordPath("legacy", "workers", name)
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("wrong token")
					w.WriteHeader(403)
					return
				}
				send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
				prefix := "/accounts/" + account + "/workers"
				script, service := prefix+"/scripts/"+name, prefix+"/services/"+name
				if r.Method != http.MethodGet {
					kind := ""
					switch r.URL.Path {
					case prefix + "/domains/" + domainID:
						kind = "domain"
					case "/zones/" + zone + "/workers/routes/" + routeID:
						kind = "route"
					case script:
						kind = "worker"
						if r.URL.Query().Get("force") != "false" || domain || route {
							t.Error("Worker deleted before confirmed association cleanup")
						}
					default:
						t.Errorf("unrelated resource modified: %s %s", r.Method, r.URL.Path)
						w.WriteHeader(400)
						return
					}
					if r.Method != http.MethodDelete {
						t.Error("not a DELETE")
					}
					data, err := a.Store.Read(recordPath, 64<<10)
					record, parseErr := apps.ParseRecord(recordPath, data)
					if err != nil || parseErr != nil || record.Schema != 9 || a.Config().SchemaVersion != 23 || record.DeleteIntent == nil || record.DeleteIntent.Plan == nil {
						t.Error("missing durable deletion plan", err, parseErr)
						w.WriteHeader(500)
						return
					}
					plan := record.DeleteIntent.Plan
					detail, err := a.Apps.ReadWorkerHistory("legacy", name, plan.SnapshotID)
					encoded, _ := json.Marshal(detail)
					if err != nil || detail.Entry.Purpose != "delete" || detail.ScriptType != scriptType || detail.Deletion == nil || len(detail.Deletion.Domains) != 1 || len(detail.Deletion.DetachRoutes) != 1 || string(detail.Bundle.Modules[0].Content) != originalSource || bytes.Contains(encoded, []byte("never-leak-secret")) || bytes.Contains(encoded, []byte(token)) {
						t.Error("snapshot missing or unsafe before write", err)
					}
					if kind == "worker" && plan.Stage != "submitted" || kind == "domain" && plan.Steps[0].State != "submitted" || kind == "route" && (plan.Steps[0].State != "verified" || plan.Steps[1].State != "submitted") {
						t.Error("step not durably marked before write")
					}
					writes = append(writes, kind)
					if mode == kind+"-rejected" || mode == kind+"-unknown" {
						if strings.HasSuffix(mode, "rejected") {
							w.WriteHeader(403)
						} else {
							w.WriteHeader(503)
						}
						return
					}
					switch kind {
					case "domain":
						domain = false
						if mode == "step-drift" {
							pattern = "example.com/changed/*"
						}
						if mode == "replacement" {
							tag, etag = strings.Repeat("f", 32), "replacement-etag"
						}
						if strings.HasPrefix(mode, "absent-") {
							visible = false
							if mode == "absent-cleared" {
								route = false
							}
						}
					case "route":
						route = false
					case "worker":
						visible = false
					}
					if mode == kind+"-lost" {
						w.WriteHeader(503)
					} else {
						w.WriteHeader(204)
					}
					return
				}
				switch r.URL.Path {
				case prefix + "/scripts":
					items := []any{}
					if visible {
						items = append(items, map[string]any{"id": name, "tag": tag, "etag": etag, "has_modules": modules})
					}
					send(items)
				case script + "/settings":
					send(map[string]any{"compatibility_date": "2026-12-01", "bindings": []any{map[string]any{"name": "DATA", "type": "kv_namespace", "namespace_id": strings.Repeat("9", 32)}, map[string]any{"name": "SECRET", "type": "secret_text", "text": "never-leak-secret"}}})
				case script + "/content/v2":
					w.Header().Set("Content-Type", "application/javascript+module")
					w.Header().Set("cf-entrypoint", "worker.js")
					_, _ = w.Write([]byte(originalSource))
				case script:
					w.Header().Set("Content-Type", "application/javascript")
					_, _ = w.Write([]byte(originalSource))
				case service:
					send(map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": map[string]string{"id": name, "tag": tag, "etag": etag}}, "environments": []any{map[string]string{"environment": "production"}}})
				case service + "/environments/production/routes":
					items := []any{}
					if route {
						items = append(items, map[string]string{"id": routeID, "pattern": pattern, "script": name, "zone_name": "example.com"})
					}
					send(items)
				case "/zones":
					send([]any{map[string]any{"id": zone, "name": "example.com", "status": "active", "account": map[string]string{"id": account}}})
				case "/zones/" + zone:
					send(map[string]any{"id": zone, "name": "example.com", "status": "active", "account": map[string]string{"id": account}})
				case "/zones/" + zone + "/workers/routes":
					items := []any{map[string]string{"id": strings.Repeat("1", 32), "pattern": "example.com/other/*", "script": "other-worker"}, map[string]string{"id": strings.Repeat("2", 32), "pattern": "example.com/excluded/*", "script": ""}}
					if route {
						items = append(items, map[string]string{"id": routeID, "pattern": pattern, "script": name})
					}
					send(items)
				case prefix + "/domains":
					items := []any{map[string]string{"id": strings.Repeat("3", 32), "hostname": "other.example.com", "zone_id": zone, "zone_name": "example.com", "service": "other-worker", "environment": "production"}}
					if domain {
						items = append(items, map[string]string{"id": domainID, "hostname": "app.example.com", "zone_id": zone, "zone_name": "example.com", "service": name, "environment": "production"})
					}
					send(items)
				case prefix + "/durable_objects/namespaces", prefix + "/tails/by-consumer/" + name:
					send([]any{})
				case script + "/references":
					send(map[string]any{"services": map[string]any{"incoming": []any{}, "outgoing": []any{}}})
				case script + "/subdomain":
					send(map[string]bool{"enabled": true, "previews_enabled": false})
				case prefix + "/subdomain":
					send(map[string]string{"subdomain": "fixture"})
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if err := a.Apps.Configure(ctx, "legacy", account, token, "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			worker, err := a.Apps.RefreshWorker(ctx, "legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, worker.Worker.Fingerprint); err != nil {
				t.Fatal(err)
			}
			base := "/api/apps/accounts/legacy/workers/" + name
			submit := func(action string, body any) tasks.Task {
				t.Helper()
				encoded, _ := json.Marshal(body)
				response := call(s, "POST", base+"/deletion/"+action, string(encoded), cookie, csrf, "http://panel.test")
				if response.Code != 202 {
					t.Fatalf("%s: %d %s", action, response.Code, response.Body)
				}
				var task tasks.Task
				_ = json.Unmarshal(response.Body.Bytes(), &task)
				return waitForTask(t, a.Tasks, task.ID)
			}
			read := func() apps.WorkerDeleteSnapshot {
				t.Helper()
				response := call(s, "GET", base+"/deletion", "", cookie, "", "")
				var value apps.WorkerDeleteSnapshot
				if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &value) != nil {
					t.Fatal(response.Code, response.Body)
				}
				return value
			}
			request := func(value apps.WorkerDeleteSnapshot) apps.WorkerDeleteRequest {
				fingerprint := ""
				if value.Preview != nil {
					fingerprint = value.Preview.Fingerprint
				} else if value.Record.DeleteIntent != nil {
					fingerprint = value.Record.DeleteIntent.Fingerprint
				}
				return apps.WorkerDeleteRequest{ConfirmName: name, Revision: value.Record.Revision, Fingerprint: fingerprint, DetachAssociations: true}
			}
			if task := submit("refresh", map[string]bool{"automatic": true, "detachAssociations": true}); task.State != "succeeded" {
				t.Fatal(task)
			}
			clean := read()
			if clean.Preview == nil || len(clean.Preview.Blockers) != 0 || len(clean.Preview.DetachRoutes) != 1 || len(clean.Preview.Domains) != 1 {
				t.Fatal("invalid preview", clean)
			}
			mode = scenario
			if scenario == "snapshot-failed" {
				a.Apps.BeforeWorkerHistory = func() error { return errors.New("fixture storage failure") }
			}
			if scenario == "preview-drift" {
				pattern = "example.com/changed/*"
			}
			task := submit("delete", request(clean))
			if scenario == "snapshot-failed" || scenario == "preview-drift" {
				if task.State != "failed" || len(writes) != 0 || read().Record.DeleteIntent != nil {
					t.Fatal("unsafe preflight", task, writes)
				}
				return
			}
			history, err := a.Apps.WorkerHistory("legacy", name)
			if err != nil || len(history) != 1 || task.Result["snapshotId"] != history[0].ID {
				t.Fatal("snapshot not retained", history, task, err)
			}
			snapshotID := history[0].ID
			success := scenario == "success" || scenario == "service-worker" || strings.HasSuffix(scenario, "-lost") || scenario == "absent-cleared"
			if success {
				if task.State != "succeeded" || task.Result["deleted"] != true || read().Record != nil {
					t.Fatal("not completed", task, writes)
				}
				want := "domain,route,worker"
				if scenario == "absent-cleared" {
					want = "domain"
				}
				if strings.Join(writes, ",") != want {
					t.Fatal("unexpected write order", writes)
				}
			} else {
				if task.State != "partial" || task.Result["verifyRequired"] != true || read().Record.DeleteIntent == nil {
					t.Fatal("partial plan lost", task, writes)
				}
				before := len(writes)
				for i := 0; i < 2; i++ {
					if task := submit("refresh", map[string]bool{"detachAssociations": true}); task.State != "succeeded" || len(writes) != before {
						t.Fatal("refresh wrote cloud state", task, writes)
					}
				}
				if scenario == "route-rejected" || scenario == "route-unknown" {
					files, err := backup.Collect(a.Store)
					if err != nil {
						t.Fatal(err)
					}
					packed, err := backup.Pack(files, "v0.34.0")
					if err != nil {
						t.Fatal(err)
					}
					var cfg map[string]any
					_ = json.Unmarshal(files["config.json"], &cfg)
					cfg["schemaVersion"] = 22
					originalConfig := files["config.json"]
					files["config.json"], _ = json.Marshal(cfg)
					incompatible, err := backup.Pack(files, "v0.33.0")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := a.ValidateBackup(incompatible); err == nil {
						t.Fatal("new deletion plan accepted under old config")
					}
					files["config.json"] = originalConfig
					if err := a.RestoreBackup(ctx, packed); err != nil || len(writes) != before {
						t.Fatal("restore replayed", err, writes)
					}
					if scenario == "route-unknown" {
						if task := submit("continue", request(read())); task.State != "failed" || len(writes) != before {
							t.Fatal("unknown step replayed", task, writes)
						}
						route = false
						_ = submit("refresh", map[string]bool{"detachAssociations": true})
					}
					mode = ""
					if task := submit("continue", request(read())); task.State != "succeeded" || task.Result["snapshotId"] != snapshotID {
						t.Fatal("cannot continue known remaining steps", task)
					}
					history, err = a.Apps.WorkerHistory("legacy", name)
					want := "domain,route,worker"
					if scenario == "route-rejected" {
						want = "domain,route,route,worker"
					}
					if err != nil || len(history) != 1 || strings.Join(writes, ",") != want {
						t.Fatal("continue duplicated writes or snapshot", history, writes, err)
					}
				} else {
					if task := submit("continue", request(read())); task.State != "failed" || len(writes) != before {
						t.Fatal("unsafe continuation", task, writes)
					}
					if scenario == "replacement" && read().Outcome != "replaced" {
						t.Fatal("replacement not reported")
					}
					accepted := submit("acknowledge", request(read()))
					if accepted.State != "succeeded" || len(writes) != before {
						t.Fatal("acceptance wrote cloud state", accepted, writes)
					}
					if scenario == "absent-with-route" && (accepted.Result["associationsUnverified"] != true || read().Record != nil) {
						t.Fatal("unverified associations silently accepted", accepted)
					}
				}
			}
			response := call(s, "GET", base+"/history/"+snapshotID+"/download", "", cookie, "", "")
			if response.Code != 200 {
				t.Fatal("snapshot inaccessible after deletion", response.Code, response.Body)
			}
			archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range archive.File {
				stream, err := file.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(stream)
				_ = stream.Close()
				if err != nil || bytes.Contains(data, []byte("never-leak-secret")) || bytes.Contains(data, []byte(token)) {
					t.Fatal("ZIP secret leak", file.Name, err)
				}
				if file.Name == "manifest.json" && (!bytes.Contains(data, []byte(`"purpose": "delete"`)) || !bytes.Contains(data, []byte("app.example.com"))) {
					t.Fatal("missing deletion manifest", string(data))
				}
			}
			response = call(s, "GET", "/api/apps/accounts/legacy/worker-history", "", cookie, "", "")
			if response.Code != 200 || !strings.Contains(response.Body.String(), name) {
				t.Fatal("deleted Worker not discoverable in archive", response.Code, response.Body)
			}
			if response := call(s, "GET", "/api/apps/accounts/legacy/worker-history", "", nil, "", ""); response.Code != 401 {
				t.Fatal("history archive is public")
			}
		})
	}
}
