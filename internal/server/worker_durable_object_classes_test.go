package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerSQLiteClassCreationAndReadOnlyRecovery(t *testing.T) {
	for _, mode := range []string{"success", "lost", "missing-receipt", "wrong-receipt", "sqlite-mismatch", "namespace-mismatch", "orphan", "denied"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			ctx, account, namespace := context.Background(), strings.Repeat("c", 32), strings.Repeat("d", 32)
			path := apps.RecordPath("legacy", "workers", "rooms")
			base := "/api/apps/accounts/legacy/workers"
			classes := []cloudflareapi.WorkerDurableObjectClass{{Name: "ROOM", ClassName: "$ChatRoom"}}
			writes, version := 0, 0
			source := "export class $ChatRoom {}\nexport default {}"
			bindings := []map[string]string{}
			current := mode
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-class-token" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/workers/") {
					t.Error("wrong credential/scope")
					w.WriteHeader(403)
					return
				}
				if r.Method == http.MethodPut {
					writes++
					if r.URL.Path != "/accounts/"+account+"/workers/scripts/rooms" || r.Header.Get("If-None-Match") != "*" || r.URL.Query().Get("bindings_inherit") != "" {
						t.Error("creation was not a single conditional script upload")
					}
					raw, err := a.Store.Read(path, 64<<10)
					record, parseErr := apps.ParseRecord(path, raw)
					if err != nil || parseErr != nil || record.Schema != 16 || record.Status != "deploying" || a.Config().SchemaVersion != 35 || record.Intent == nil || len(record.Intent.DurableObjectClasses) != 1 || record.Intent.DurableObjectClasses[0] != classes[0] || record.Intent.BundleSHA256 == "" {
						t.Error("upload preceded complete protected creation intent", err, parseErr)
						return
					}
					reader, err := r.MultipartReader()
					if err != nil {
						t.Error(err)
						return
					}
					part, err := reader.NextPart()
					if err != nil {
						t.Error(err)
						return
					}
					var metadata map[string]json.RawMessage
					if json.NewDecoder(part).Decode(&metadata) != nil || metadata["migrations"] != nil {
						t.Error("invalid class metadata")
						return
					}
					var exports map[string]map[string]string
					if json.Unmarshal(metadata["exports"], &exports) != nil || len(exports) != 1 || exports["$ChatRoom"]["type"] != "durable-object" || exports["$ChatRoom"]["storage"] != "sqlite" {
						t.Error("wrong SQLite exports declaration")
						return
					}
					if json.Unmarshal(metadata["bindings"], &bindings) != nil || len(bindings) != 2 || len(bindings[1]) != 3 || bindings[1]["name"] != "ROOM" || bindings[1]["class_name"] != "$ChatRoom" || bindings[1]["type"] != "durable_object_namespace" {
						t.Error("wrong local class binding")
						return
					}
					part, err = reader.NextPart()
					if err != nil {
						t.Error(err)
						return
					}
					data, _ := io.ReadAll(part)
					if string(data) != source {
						t.Error("source altered")
					}
					bindings[1]["namespace_id"] = namespace
					version++
					if current == "lost" {
						w.WriteHeader(503)
						return
					}
					if current == "missing-receipt" {
						_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
						return
					}
					created := "$ChatRoom"
					if current == "wrong-receipt" {
						created = "Other"
					}
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"exports_reconciliation":{"created":[%q],"updated":[],"deleted":[],"renamed":[],"transferred":[],"transfer_pending":[],"warnings":[{"class":"$ChatRoom","message":"fixture advisory","scenario":"fixture_warning"}],"info":[],"removable_entries":[]}}}`, created)
					return
				}
				if r.Method != http.MethodGet {
					t.Error("unexpected resource mutation")
					w.WriteHeader(405)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/durable_objects/namespaces"):
					if current == "denied" {
						w.WriteHeader(403)
						return
					}
					items := []map[string]any{}
					if version > 0 || current == "orphan" {
						id := namespace
						if current == "namespace-mismatch" {
							id = strings.Repeat("e", 32)
						}
						items = append(items, map[string]any{"id": id, "script": "rooms", "class": "$ChatRoom", "use_sqlite": current != "sqlite-mismatch"})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
				case strings.HasSuffix(r.URL.Path, "/scripts"):
					items := []map[string]any{}
					if version > 0 {
						items = append(items, map[string]any{"id": "rooms", "etag": fmt.Sprint(version), "has_modules": true})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
				case strings.HasSuffix(r.URL.Path, "/settings"):
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"compatibility_date": "2026-01-01", "bindings": bindings}})
				case strings.HasSuffix(r.URL.Path, "/versions"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
				case strings.HasSuffix(r.URL.Path, "/deployments"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
				default:
					w.Header().Set("Content-Type", "application/javascript")
					w.Header().Set("cf-entrypoint", "index.js")
					_, _ = io.WriteString(w, source)
				}
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if err := a.Apps.Configure(ctx, "legacy", account, "fixture-class-token", "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			create := map[string]any{"name": "rooms", "confirmName": "rooms", "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "TITLE", Type: "plain_text", Value: "fixture"}}, "durableObjectClasses": classes}
			data, _ := json.Marshal(create)
			if response := call(s, http.MethodPost, base, string(data), nil, "", ""); response.Code != 401 {
				t.Fatal("creation unauthenticated")
			}
			response := callWithKey(s, http.MethodPost, base, string(data), cookie, csrf, "class-create-key")
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal(response.Code, response.Body)
			}
			task = waitForTask(t, a.Tasks, task.ID)
			for _, changed := range []cloudflareapi.WorkerDurableObjectClass{{Name: "OTHER", ClassName: "$ChatRoom"}, {Name: "ROOM", ClassName: "Other"}} {
				create["durableObjectClasses"] = []cloudflareapi.WorkerDurableObjectClass{changed}
				changedData, _ := json.Marshal(create)
				if response := callWithKey(s, http.MethodPost, base, string(changedData), cookie, csrf, "class-create-key"); response.Code != 409 {
					t.Fatal("class identity omitted from idempotency", response.Code)
				}
			}
			if mode == "orphan" || mode == "denied" {
				if task.State != "failed" || writes != 0 {
					t.Fatal("unsafe preflight reached upload", task)
				}
				return
			}
			if writes != 1 {
				t.Fatal("creation replayed", writes)
			}
			raw, _ := a.Store.Read(path, 64<<10)
			record, err := apps.ParseRecord(path, raw)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if task.State != "succeeded" || record.Status != "ready" || record.Intent.ExportsReconciliation == nil || len(record.Intent.ExportsReconciliation.Warnings) != 1 || task.Result["durableObjectsVerified"] != true || task.Result["exportsReconciliation"] == nil {
					t.Fatal("creation/receipt not verified", task, record)
				}
			} else {
				if task.State != "partial" || task.Result["verifyRequired"] != true || record.Status != "unknown" {
					t.Fatal("unverified creation accepted", task, record)
				}
				if _, err := a.Apps.RefreshWorker(ctx, "legacy", "rooms"); err != nil {
					t.Fatal(err)
				}
				raw, _ = a.Store.Read(path, 64<<10)
				record, _ = apps.ParseRecord(path, raw)
				if (mode == "sqlite-mismatch" || mode == "namespace-mismatch") && record.Status != "unknown" {
					t.Fatal("invalid namespace accepted in recovery")
				}
				current = "success"
				if _, err := a.Apps.RefreshWorker(ctx, "legacy", "rooms"); err != nil {
					t.Fatal(err)
				}
				raw, _ = a.Store.Read(path, 64<<10)
				record, _ = apps.ParseRecord(path, raw)
				if record.Status != "ready" || writes != 1 {
					t.Fatal("read-only recovery failed/replayed")
				}
				if mode == "lost" || mode == "missing-receipt" || mode == "wrong-receipt" {
					if record.Intent.ExportsReconciliation != nil {
						t.Fatal("historical receipt fabricated")
					}
				}
			}
			old := record
			old.Schema = 15
			oldData, _ := json.Marshal(old)
			if _, err := apps.ParseRecord(path, oldData); err == nil {
				t.Fatal("new class semantics accepted under old record")
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, _ := backup.Pack(files, "v0.56.0")
			if _, err := a.ValidateBackup(packed); err != nil {
				t.Fatal("new class backup rejected", err)
			}
			cfg := a.Config()
			cfg.SchemaVersion = 34
			files["config.json"], _ = json.Marshal(cfg)
			packed, _ = backup.Pack(files, "v0.55.1")
			if _, err := a.ValidateBackup(packed); err == nil {
				t.Fatal("new classes accepted in old backup")
			}
		})
	}
}

func TestWorkerClassCreateRejectsBindingAndAssetsConflicts(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	for _, classes := range [][]cloudflareapi.WorkerDurableObjectClass{
		{{Name: "TITLE", ClassName: "Room"}},
		{{Name: "ROOM", ClassName: "Room"}, {Name: "OTHER", ClassName: "Room"}},
		{{Name: "ROOM", ClassName: strings.Repeat("x", 129)}},
	} {
		body := map[string]any{"name": "rooms", "confirmName": "rooms", "source": "export default {}", "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "TITLE", Type: "plain_text", Value: "fixture"}}, "durableObjectClasses": classes}
		data, _ := json.Marshal(body)
		if response := call(s, http.MethodPost, "/api/apps/accounts/legacy/workers", string(data), cookie, csrf, "http://panel.test"); response.Code != 400 {
			t.Fatal("invalid classes accepted", response.Code, response.Body)
		}
	}
	assets := cloudflareapi.WorkerAssets{Binding: "ASSETS", Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
	body := map[string]any{"name": "rooms", "confirmName": "rooms", "source": "export default {}", "compatibilityDate": "2026-01-01", "assets": assets, "durableObjectClasses": []cloudflareapi.WorkerDurableObjectClass{{Name: "ASSETS", ClassName: "Room"}}}
	data, _ := json.Marshal(body)
	if response := call(s, http.MethodPost, "/api/apps/accounts/legacy/workers", string(data), cookie, csrf, "http://panel.test"); response.Code != 400 {
		t.Fatal("assets/class binding collision accepted", response.Code, response.Body)
	}
}
