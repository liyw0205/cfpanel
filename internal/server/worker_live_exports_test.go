package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerLiveExportsUpdateLifecycleAndReadOnlyRecovery(t *testing.T) {
	testWorkerLiveExportsUpdate(t, false)
}

func TestWorkerClassUpdateLifecycleAndReadOnlyRecovery(t *testing.T) {
	testWorkerLiveExportsUpdate(t, true)
}

func testWorkerLiveExportsUpdate(t *testing.T, adding bool) {
	modes := []string{"success", "schema-failure", "missing-namespace", "storage-mismatch", "namespace-drift", "settings-drift", "missing-receipt", "lost-response", "secret-lost-response", "bad-receipt", "readback-failure"}
	if adding {
		modes = append(modes, "class-only", "no-live", "new-class-exists", "duplicate-new-namespace", "new-namespace-mismatch", "new-storage-mismatch", "new-binding-drift", "assets-success", "assets-race", "assets-lost-response")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			accountID := strings.Repeat("c", 32)
			base := "/api/apps/accounts/legacy/workers/fixture"
			path := apps.RecordPath("legacy", "workers", "fixture")
			source, version, writes := "export class ChatRoom {}\nexport default {}", 1, 0
			exports := json.RawMessage(`{"ChatRoom":{"type":"durable-object","storage":"sqlite"},"OldRoom":{"type":"durable-object","storage":"legacy-kv"},"default":{"type":"worker","cache":{"enabled":false}}}`)
			originalNamespaces, originalDeclarations := 2, 3
			if mode == "no-live" {
				exports, originalNamespaces, originalDeclarations = nil, 0, 0
			}
			if mode == "class-only" {
				source = "export class NewRoom {}\n" + source
			}
			current := mode
			failReads := 0
			assetUploads := 0
			withAssets := strings.HasPrefix(mode, "assets-")
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/workers/assets/upload") {
					assetUploads++
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-assets-upload-jwt" {
						t.Error("incorrect asset upload")
					}
					_, _ = io.WriteString(w, `{"success":true,"result":{"jwt":"fixture-assets-complete-jwt"}}`)
					return
				}
				if r.Header.Get("Authorization") != "Bearer fixture-live-token" {
					t.Error("wrong effective credential")
				}
				if strings.HasSuffix(r.URL.Path, "/assets-upload-session") {
					var input struct {
						Manifest map[string]struct {
							Hash string `json:"hash"`
						} `json:"manifest"`
					}
					_ = json.NewDecoder(r.Body).Decode(&input)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"jwt": "fixture-assets-upload-jwt", "buckets": [][]string{{input.Manifest["/index.html"].Hash}}}})
					return
				}
				if r.Method == http.MethodPut {
					writes++
					data, err := a.Store.Read(path, 64<<10)
					record, parseErr := apps.ParseRecord(path, data)
					wantSchema, wantConfig := 17, 36
					if adding {
						wantSchema, wantConfig = 18, 37
					}
					if err != nil || parseErr != nil || record.Schema != wantSchema || record.Status != "deploying" || a.Config().SchemaVersion != wantConfig || record.Update == nil || record.Update.LiveExports == nil || len(record.Update.LiveExports.Namespaces) != originalNamespaces || record.Update.LiveExports.Reconciliation != nil || adding && len(record.Update.LiveExports.AddedClasses) != 1 {
						t.Error("remote write preceded durable live-export intent", err, parseErr)
						w.WriteHeader(400)
						return
					}
					history, err := a.Apps.ReadWorkerHistory("legacy", "fixture", record.TaskID)
					if err != nil || originalDeclarations > 0 && !bytes.Contains(history.Settings, []byte(`"exports"`)) || cloudflareapi.WorkerBundleEntry(history.Bundle) != source {
						t.Error("original code and exports snapshot missing", err)
					}
					if r.URL.Query().Get("bindings_inherit") != "strict" || r.Header.Get("If-Match") != "" || r.Header.Get("If-None-Match") != "" {
						t.Error("strict ordinary update contract changed")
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
						t.Error("full live exports not preserved")
					}
					if adding {
						var want, actual map[string]cloudflareapi.WorkerLiveExport
						_ = json.Unmarshal(exports, &want)
						if want == nil {
							want = map[string]cloudflareapi.WorkerLiveExport{}
						}
						want["NewRoom"] = cloudflareapi.WorkerLiveExport{Type: "durable-object", Storage: "sqlite"}
						_ = json.Unmarshal(metadata["exports"], &actual)
						wantJSON, _ := json.Marshal(want)
						actualJSON, _ := json.Marshal(actual)
						if !bytes.Equal(wantJSON, actualJSON) {
							t.Error("merged class declarations differ")
						}
						bindings, err := workerTestRawBindings(metadata["bindings"])
						if err != nil || !bytes.Contains(bindings["NEW_ROOM"], []byte(`"class_name":"NewRoom"`)) || bytes.Contains(bindings["NEW_ROOM"], []byte("namespace_id")) {
							t.Error("new local binding missing or read-only ID uploaded")
						}
					} else if !bytes.Equal(metadata["exports"], exports) {
						t.Error("full live exports not preserved")
					}
					if withAssets && (metadata["assets"] == nil || metadata["keep_assets"] != nil || record.Update.Assets == nil || !record.Update.NeedsAcceptance) {
						t.Error("class and asset update was not combined/protected")
					}
					part, err = reader.NextPart()
					if err != nil {
						t.Error(err)
						return
					}
					data, _ = io.ReadAll(part)
					source, version = string(data), version+1
					if current == "readback-failure" {
						failReads = 1
					}
					if strings.Contains(current, "lost-response") {
						w.WriteHeader(503)
						return
					}
					if current == "missing-receipt" {
						_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
						return
					}
					created := `[]`
					if adding {
						created = `["NewRoom"]`
					}
					if current == "bad-receipt" {
						created = `["ChatRoom"]`
					}
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"exports_reconciliation":{"created":%s,"updated":[],"deleted":[],"renamed":[],"transferred":[],"transfer_pending":[],"warnings":[{"class":"ChatRoom","message":"fixture-live-token fixture advisory","scenario":"fixture_warning"}],"info":[],"removable_entries":[]}}}`, created)
					return
				}
				if r.Method != http.MethodGet {
					t.Error("unexpected remote mutation", r.Method)
					w.WriteHeader(405)
					return
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/durable_objects/namespaces"):
					items := []cloudflareapi.WorkerNamespace{{ID: strings.Repeat("a", 32), Script: "fixture", Class: "ChatRoom", UseSQLite: true}, {ID: strings.Repeat("b", 32), Script: "fixture", Class: "OldRoom"}}
					if current == "missing-namespace" {
						items = items[:1]
					}
					if current == "storage-mismatch" {
						items[0].UseSQLite = false
					}
					if current == "namespace-drift" && writes > 0 {
						items[0].ID = strings.Repeat("d", 32)
					}
					if adding && (version > 1 || current == "new-class-exists" || current == "assets-race" && assetUploads > 0) {
						items = append(items, cloudflareapi.WorkerNamespace{ID: strings.Repeat("e", 32), Script: "fixture", Class: "NewRoom", UseSQLite: current != "new-storage-mismatch"})
						if current == "duplicate-new-namespace" {
							items = append(items, cloudflareapi.WorkerNamespace{ID: strings.Repeat("f", 32), Script: "fixture", Class: "NewRoom", UseSQLite: true})
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
				case strings.HasSuffix(r.URL.Path, "/scripts"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":[{"id":"fixture","has_modules":true,"has_assets":%t,"etag":"code-%d"}]}`, withAssets && writes > 0, version)
				case strings.HasSuffix(r.URL.Path, "/versions"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
				case strings.HasSuffix(r.URL.Path, "/deployments"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
				case strings.HasSuffix(r.URL.Path, "/settings"):
					if failReads > 0 {
						failReads--
						w.WriteHeader(503)
						return
					}
					remoteExports := exports
					if current == "settings-drift" && writes > 0 {
						remoteExports = bytes.Replace(exports, []byte(`"enabled":false`), []byte(`"enabled":true`), 1)
					}
					if adding && version > 1 {
						var entries map[string]cloudflareapi.WorkerLiveExport
						_ = json.Unmarshal(remoteExports, &entries)
						if entries == nil {
							entries = map[string]cloudflareapi.WorkerLiveExport{}
						}
						entries["NewRoom"] = cloudflareapi.WorkerLiveExport{Type: "durable-object", State: "created", Storage: "sqlite"}
						remoteExports, _ = json.Marshal(entries)
					}
					bindings := []map[string]string{}
					if mode == "secret-lost-response" {
						bindings = append(bindings, map[string]string{"name": "KEY", "type": "secret_text"})
					}
					if mode == "success" {
						bindings = append(bindings, map[string]string{"name": "ROOM", "type": "durable_object_namespace", "class_name": "ChatRoom", "namespace_id": strings.Repeat("a", 32)})
					}
					if adding && version > 1 {
						binding := map[string]string{"name": "NEW_ROOM", "type": "durable_object_namespace", "class_name": "NewRoom", "namespace_id": strings.Repeat("e", 32), "script_name": "fixture"}
						if current == "new-namespace-mismatch" {
							binding["namespace_id"] = strings.Repeat("f", 32)
						}
						if current == "new-binding-drift" {
							binding["future_setting"] = "not-requested"
						}
						bindings = append(bindings, binding)
					}
					if withAssets && writes > 0 {
						bindings = append(bindings, map[string]string{"name": "ASSETS", "type": "assets"})
					}
					settings := map[string]any{"compatibility_date": "2026-01-01", "bindings": bindings}
					if remoteExports != nil {
						settings["exports"] = remoteExports
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": settings})
				default:
					var body bytes.Buffer
					writer := multipart.NewWriter(&body)
					header := make(textproto.MIMEHeader)
					header.Set("Content-Disposition", `form-data; name="index.js"; filename="index.js"`)
					header.Set("Content-Type", "application/javascript+module")
					part, _ := writer.CreatePart(header)
					_, _ = io.WriteString(part, source)
					_ = writer.Close()
					w.Header().Set("Content-Type", writer.FormDataContentType())
					_, _ = w.Write(body.Bytes())
				}
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			ctx := context.Background()
			if err := a.Apps.Configure(ctx, "legacy", accountID, "fixture-live-token", "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apps.AdoptWorker(ctx, "legacy", "fixture", snapshot.Worker.Fingerprint); err != nil {
				t.Fatal(err)
			}
			response := call(s, http.MethodGet, base+"/edit", "", cookie, csrf, "")
			var editor apps.WorkerEditor
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &editor) != nil || len(editor.LiveExports) != originalDeclarations || strings.Contains(response.Body.String(), "fixture-live-token") {
				t.Fatal("unsafe/failed editor", response.Code, response.Body)
			}
			newSource := "export class ChatRoom {}\nexport default { fetch() { return new Response('new') } }"
			request := apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Source: &newSource}}
			if adding {
				request.DurableObjectClasses = []cloudflareapi.WorkerDurableObjectClass{{Name: "NEW_ROOM", ClassName: "NewRoom"}}
				newSource = "export class NewRoom {}\n" + newSource
			}
			if mode == "class-only" {
				request.Source = nil
			}
			if withAssets {
				request.Assets = &cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture-class-asset")}}}, Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
			}
			if mode == "secret-lost-response" {
				request.Bindings = []cloudflareapi.WorkerBindingChange{{Name: "KEY", Type: "secret_text", Action: "set", Value: "fixture-new-secret"}}
			}
			data, _ := json.Marshal(request)
			if mode == "schema-failure" {
				if adding {
					a.Apps.BeforeWorkerClassUpdate = func() error { return errors.New("fixture schema upgrade failed") }
				} else {
					a.Apps.BeforeWorkerLiveExports = func() error { return errors.New("fixture schema upgrade failed") }
				}
			}
			submit := func(body []byte) *httptest.ResponseRecorder {
				return callWithKey(s, http.MethodPost, base+"/update", string(body), cookie, csrf, "live-exports-key")
			}
			response = submit(data)
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal("update not queued", response.Code, response.Body)
			}
			task = waitForTask(t, a.Tasks, task.ID)
			repeated := submit(data)
			var repeatTask tasks.Task
			if repeated.Code != 202 || json.Unmarshal(repeated.Body.Bytes(), &repeatTask) != nil || repeatTask.ID != task.ID {
				t.Fatal("idempotent update was replayed")
			}
			request.Compatibility = &cloudflareapi.WorkerCompatibility{Date: "2026-01-02"}
			if adding {
				request.Compatibility = nil
				request.DurableObjectClasses = []cloudflareapi.WorkerDurableObjectClass{{Name: "ANOTHER", ClassName: "Another"}}
			}
			changed, _ := json.Marshal(request)
			if submit(changed).Code != 409 {
				t.Fatal("changed full request reused task key")
			}
			if mode == "missing-namespace" || mode == "storage-mismatch" || mode == "schema-failure" || mode == "new-class-exists" || mode == "assets-race" {
				if task.State != "failed" || writes != 0 {
					t.Fatal("unsafe namespace reached upload", task, writes)
				}
				return
			}
			if writes != 1 {
				t.Fatal("update replayed", writes)
			}
			readRecord := func() apps.Record {
				t.Helper()
				data, err := a.Store.Read(path, 64<<10)
				record, parseErr := apps.ParseRecord(path, data)
				if err != nil || parseErr != nil || strings.Contains(string(data), "fixture-new-secret") || strings.Contains(string(data), "fixture-live-token") {
					t.Fatal("invalid/unsafe persisted state", err, parseErr)
				}
				return record
			}
			record := readRecord()
			if mode == "success" || mode == "assets-success" || mode == "class-only" || mode == "no-live" {
				if task.State != "succeeded" || record.Status != "ready" || task.Result["liveExportsPreserved"] != true || task.Result["exportsReconciliation"] == nil {
					t.Fatal("preservation not verified", task, record.Status)
				}
				if adding && task.Result["durableObjectClasses"] == nil {
					t.Fatal("new classes missing from log result")
				}
			} else {
				if task.State != "partial" || task.Result["verifyRequired"] != true || record.Status != "unknown" {
					t.Fatal("unverified update accepted", task, record.Status)
				}
				if _, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture"); err != nil {
					t.Fatal(err)
				}
				record = readRecord()
				if mode == "namespace-drift" || mode == "settings-drift" || mode == "secret-lost-response" || mode == "assets-lost-response" || strings.HasPrefix(mode, "new-") || mode == "duplicate-new-namespace" {
					if record.Status != "unknown" {
						t.Fatal("drift/opaque Secret accepted in recovery")
					}
				}
				if mode != "secret-lost-response" && mode != "assets-lost-response" {
					current = "success"
					if _, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture"); err != nil {
						t.Fatal(err)
					}
					record = readRecord()
					if record.Status != "ready" || writes != 1 {
						t.Fatal("read-only recovery failed/replayed")
					}
				}
				if strings.Contains(mode, "lost-response") || mode == "missing-receipt" || mode == "bad-receipt" {
					if record.Update.LiveExports.Reconciliation != nil || record.Update.UploadAccepted {
						t.Fatal("missing historical receipt fabricated")
					}
				}
			}
			old := record
			old.Schema = 16
			if adding {
				old.Schema = 17
			}
			oldData, _ := json.Marshal(old)
			if _, err := apps.ParseRecord(path, oldData); err == nil {
				t.Fatal("live exports accepted under old schema")
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, _ := backup.Pack(files, "v0.57.0")
			if _, err := a.ValidateBackup(packed); err != nil {
				t.Fatal("new live exports backup rejected", err)
			}
			cfg := a.Config()
			cfg.SchemaVersion = 35
			if adding {
				cfg.SchemaVersion = 36
			}
			files["config.json"], _ = json.Marshal(cfg)
			packed, _ = backup.Pack(files, "v0.56.0")
			if _, err := a.ValidateBackup(packed); err == nil {
				t.Fatal("new intent mixed into old backup")
			}
			data, err = a.Store.Read("tasks/"+task.ID+".json", 1<<20)
			if err != nil || strings.Contains(string(data), "fixture-new-secret") || strings.Contains(string(data), "fixture-live-token") || strings.Contains(string(data), "export default") {
				t.Fatal("task exposed plaintext")
			}
		})
	}
}

func workerTestRawBindings(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	result := map[string]json.RawMessage{}
	for _, raw := range items {
		var binding struct{ Name string }
		if err := json.Unmarshal(raw, &binding); err != nil {
			return nil, err
		}
		result[binding.Name] = raw
	}
	return result, nil
}
