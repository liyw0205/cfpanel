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
	for _, mode := range []string{"success", "schema-failure", "missing-namespace", "storage-mismatch", "namespace-drift", "settings-drift", "missing-receipt", "lost-response", "secret-lost-response", "bad-receipt", "readback-failure"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			accountID := strings.Repeat("c", 32)
			base := "/api/apps/accounts/legacy/workers/fixture"
			path := apps.RecordPath("legacy", "workers", "fixture")
			source, version, writes := "export class ChatRoom {}\nexport default {}", 1, 0
			exports := json.RawMessage(`{"ChatRoom":{"type":"durable-object","storage":"sqlite"},"OldRoom":{"type":"durable-object","storage":"legacy-kv"},"default":{"type":"worker","cache":{"enabled":false}}}`)
			current := mode
			failReads := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-live-token" {
					t.Error("wrong effective credential")
				}
				if r.Method == http.MethodPut {
					writes++
					data, err := a.Store.Read(path, 64<<10)
					record, parseErr := apps.ParseRecord(path, data)
					if err != nil || parseErr != nil || record.Schema != 17 || record.Status != "deploying" || a.Config().SchemaVersion != 36 || record.Update == nil || record.Update.LiveExports == nil || len(record.Update.LiveExports.Namespaces) != 2 || record.Update.LiveExports.Reconciliation != nil {
						t.Error("remote write preceded durable live-export intent", err, parseErr)
						w.WriteHeader(400)
						return
					}
					history, err := a.Apps.ReadWorkerHistory("legacy", "fixture", record.TaskID)
					if err != nil || !bytes.Contains(history.Settings, []byte(`"exports"`)) || cloudflareapi.WorkerBundleEntry(history.Bundle) != source {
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
					if json.NewDecoder(part).Decode(&metadata) != nil || !bytes.Equal(metadata["exports"], exports) || metadata["migrations"] != nil {
						t.Error("full live exports not preserved")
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
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
				case strings.HasSuffix(r.URL.Path, "/scripts"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":[{"id":"fixture","has_modules":true,"etag":"code-%d"}]}`, version)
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
					bindings := []map[string]string{}
					if mode == "secret-lost-response" {
						bindings = append(bindings, map[string]string{"name": "KEY", "type": "secret_text"})
					}
					if mode == "success" {
						bindings = append(bindings, map[string]string{"name": "ROOM", "type": "durable_object_namespace", "class_name": "ChatRoom", "namespace_id": strings.Repeat("a", 32)})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"compatibility_date": "2026-01-01", "bindings": bindings, "exports": remoteExports}})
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
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &editor) != nil || len(editor.LiveExports) != 3 || strings.Contains(response.Body.String(), "fixture-live-token") {
				t.Fatal("unsafe/failed editor", response.Code, response.Body)
			}
			newSource := "export class ChatRoom {}\nexport default { fetch() { return new Response('new') } }"
			request := apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Source: &newSource}}
			if mode == "secret-lost-response" {
				request.Bindings = []cloudflareapi.WorkerBindingChange{{Name: "KEY", Type: "secret_text", Action: "set", Value: "fixture-new-secret"}}
			}
			data, _ := json.Marshal(request)
			if mode == "schema-failure" {
				a.Apps.BeforeWorkerLiveExports = func() error { return errors.New("fixture schema upgrade failed") }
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
			changed, _ := json.Marshal(request)
			if submit(changed).Code != 409 {
				t.Fatal("changed full request reused task key")
			}
			if mode == "missing-namespace" || mode == "storage-mismatch" || mode == "schema-failure" {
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
			if mode == "success" {
				if task.State != "succeeded" || record.Status != "ready" || task.Result["liveExportsPreserved"] != true || task.Result["exportsReconciliation"] == nil {
					t.Fatal("preservation not verified", task, record.Status)
				}
			} else {
				if task.State != "partial" || task.Result["verifyRequired"] != true || record.Status != "unknown" {
					t.Fatal("unverified update accepted", task, record.Status)
				}
				if _, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture"); err != nil {
					t.Fatal(err)
				}
				record = readRecord()
				if mode == "namespace-drift" || mode == "settings-drift" || mode == "secret-lost-response" {
					if record.Status != "unknown" {
						t.Fatal("drift/opaque Secret accepted in recovery")
					}
				}
				if mode != "secret-lost-response" {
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
