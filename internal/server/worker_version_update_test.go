package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerVersionUpdateHTTPStagesRecoveryAndBackup(t *testing.T) {
	for _, mode := range []string{"success", "no-settings", "assets", "asset-root-path", "asset-base-path-drift", "asset-config-drift", "lost-upload", "rejected-upload", "lost-settings", "rejected-settings", "ignored-settings", "different-version", "split-deployment", "settings-drift", "mapping-drift", "streaming-settings", "streaming-drift", "streaming-lost", "observability-settings", "observability-null", "observability-lost", "observability-drift", "observability-ignored"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			account, name := strings.Repeat("a", 32), "fixture"
			baseID, newID := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
			otherID, deploymentID := "44444444-4444-4444-8444-444444444444", "33333333-3333-4333-8333-333333333333"
			base := "/api/apps/accounts/legacy/workers/" + name
			path := apps.RecordPath("legacy", "workers", name)
			credential := apps.Credential{Schema: 1, AccountID: account, Token: "fixture-pinned-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
			if err := a.Accounts.SetIdentity("legacy", account); err != nil {
				t.Fatal(err)
			}
			if err := a.Store.WriteJSON("cloudflare/app-token.json", credential); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			initial := apps.Record{Schema: 1, ProfileID: "legacy", AccountID: account, Provider: "workers", Name: name, Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), CreatedAt: now, UpdatedAt: now}
			if err := a.Store.WriteJSON(path, initial); err != nil {
				t.Fatal(err)
			}
			bindings := []map[string]string{{"name": "AUTH", "type": "secret_text", "text": "fixture-private-old-secret"}, {"name": "MODE", "type": "plain_text", "text": "original"}}
			module := func(name, kind string, content []byte) map[string]string {
				return map[string]string{"name": name, "content_type": kind, "content_base64": base64.StdEncoding.EncodeToString(content)}
			}
			modules := []map[string]string{
				module("src/worker.mjs", "application/javascript+module", []byte("export default {fetch(){return new Response('original')}}")),
				module("data.bin", "application/octet-stream", []byte{0, 255, 128}),
				module("src/worker.mjs.map", "application/source-map", []byte(`{"version":3,"sources":["worker.ts"],"mappings":""}`)),
			}
			script := map[string]json.RawMessage{"logpush": json.RawMessage(`false`), "tags": json.RawMessage(`["keep"]`), "tail_consumers": json.RawMessage(`[]`), "observability": json.RawMessage(`{"enabled":true,"logs":{"persist":true}}`)}
			observation := strings.HasPrefix(mode, "observability-")
			if observation {
				script["observability"] = json.RawMessage(`{"enabled":true,"head_sampling_rate":0.5,"redact_query_string":true,"agents":{"enabled":true,"persist":true},"logs":{"enabled":true,"invocation_logs":false,"persist":true},"traces":{"enabled":true,"destinations":["keep-traces"],"propagation_policy":"authenticated"}}`)
			}
			streaming := strings.HasPrefix(mode, "streaming-")
			if streaming {
				script["streaming_tail_consumers"] = json.RawMessage(`[{"service":"original-stream"}]`)
			}
			activeID, versionID, number, created := baseID, baseID, 3, "2026-12-01T12:00:00Z"
			uploads, patches, split := 0, 0, false
			var remoteAssets map[string]json.RawMessage
			content := func() map[string]any {
				value := map[string]any{
					"id": versionID, "number": number, "created_on": created, "main_module": "src/worker.mjs", "compatibility_date": "2026-11-01", "bindings": bindings, "modules": modules,
					"containers":           []any{map[string]string{"class_name": "Runner", "image": "fixture/image:1"}},
					"package_dependencies": []any{map[string]string{"name": "fixture", "version": "1.0.0"}},
				}
				if remoteAssets != nil {
					value["assets"] = remoteAssets
				}
				return value
			}
			readRecord := func() apps.Record {
				t.Helper()
				data, err := a.Store.Read(path, 64<<10)
				if err != nil {
					t.Fatal(err)
				}
				record, err := apps.ParseRecord(path, data)
				if err != nil {
					t.Fatal("invalid durable version state", err)
				}
				return record
			}
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+credential.Token {
					t.Error("wrong effective credential")
					w.WriteHeader(403)
					return
				}
				var result any
				switch {
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/assets-upload-session"):
					var input struct {
						Manifest map[string]json.RawMessage `json:"manifest"`
					}
					if json.NewDecoder(r.Body).Decode(&input) != nil || input.Manifest["/index.html"] == nil {
						t.Error("complete asset manifest missing")
					}
					// The session confirms that the full manifest is already present.
					result = map[string]any{"jwt": "fixture-fresh-assets-completion", "buckets": [][]string{}}
				case r.Method == http.MethodPost && r.URL.Path == "/accounts/"+account+"/workers/workers/fixture/versions" && r.URL.RawQuery == "deploy=true":
					uploads++
					record := readRecord()
					cfg, err := config.Load(a.Store)
					// The existing fixture includes logs.persist, now protected as an extension.
					wantConfig, wantSchema := 51, 28
					if err != nil || cfg.SchemaVersion != wantConfig || record.Schema != wantSchema || record.Status != "deploying" || record.Update == nil || record.Update.Version == nil || record.Update.UploadAccepted || record.Update.Version.UploadedVersionID != "" {
						t.Error("upload preceded protected durable intent", err)
					}
					history, err := a.Apps.ReadWorkerHistory("legacy", name, record.TaskID)
					if err != nil || history.Schema != 4 || history.Entry.VersionID != baseID || history.Version == nil || len(history.Version.SourceMaps) != 1 || !bytes.Equal(history.Bundle.Modules[1].Content, []byte{0, 255, 128}) || !bytes.Contains(history.VersionMetadata, []byte(`"containers"`)) {
						t.Error("upload preceded complete fixed snapshot", err)
					}
					var body map[string]json.RawMessage
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("invalid upload")
						w.WriteHeader(400)
						return
					}
					for _, key := range []string{"tags", "logpush", "tail_consumers", "streaming_tail_consumers", "observability", "keep_assets", "env"} {
						if body[key] != nil {
							t.Error("non-versioned field entered version upload", key)
						}
					}
					if body["containers"] == nil || body["package_dependencies"] == nil {
						t.Error("extended runtime settings lost")
					}
					if mode == "rejected-upload" {
						w.WriteHeader(403)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
					var nextBindings []map[string]string
					if json.Unmarshal(body["bindings"], &nextBindings) != nil {
						t.Error("invalid bindings")
						return
					}
					old := map[string]map[string]string{}
					for _, binding := range bindings {
						old[binding["name"]] = binding
					}
					for i, binding := range nextBindings {
						if binding["type"] == "inherit" {
							if binding["version_id"] != baseID {
								t.Error("inherited from latest instead of the pinned base")
							}
							nextBindings[i] = old[binding["name"]]
						}
					}
					bindings = nextBindings
					if json.Unmarshal(body["modules"], &modules) != nil {
						t.Error("invalid modules")
						return
					}
					versionID, activeID, number, created = newID, newID, 4, "2026-12-10T00:00:00Z"
					if body["assets"] != nil {
						if json.Unmarshal(body["assets"], &remoteAssets) != nil || string(remoteAssets["jwt"]) != `"fixture-fresh-assets-completion"` {
							t.Error("asset completion was not associated with the version")
						}
						if mode == "asset-config-drift" {
							remoteAssets["config"] = json.RawMessage(`{"html_handling":"force-trailing-slash","not_found_handling":"none","run_worker_first":false}`)
						}
						if mode == "asset-root-path" || mode == "asset-base-path-drift" {
							var config map[string]json.RawMessage
							if json.Unmarshal(remoteAssets["config"], &config) != nil {
								t.Fatal("invalid asset configuration")
							}
							config["base_path"] = json.RawMessage(`"/"`)
							if mode == "asset-base-path-drift" {
								config["base_path"] = json.RawMessage(`"/docs/"`)
							}
							remoteAssets["config"], _ = json.Marshal(config)
						}
					}
					if mode == "different-version" {
						activeID = otherID
					}
					if mode == "split-deployment" {
						split = true
					}
					if mode == "settings-drift" {
						script["tags"] = json.RawMessage(`["external"]`)
					}
					if mode == "streaming-drift" {
						script["streaming_tail_consumers"] = json.RawMessage(`[{"service":"external-stream"}]`)
					}
					if mode == "observability-drift" {
						script["observability"] = json.RawMessage(`{"enabled":false}`)
					}
					if mode == "mapping-drift" {
						modules[2] = module("src/worker.mjs.map", "application/source-map", []byte(`{"version":3,"sources":["different.ts"],"mappings":""}`))
					}
					if mode == "lost-upload" {
						w.WriteHeader(503)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
					result = map[string]any{"id": newID, "number": number, "created_on": created}
				case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/script-settings"):
					patches++
					record := readRecord()
					if record.Status != "deploying" || !record.Update.UploadAccepted || record.Update.Version.UploadedVersionID != newID || !record.Update.Version.ScriptSettingsSubmitted || record.Update.Version.ScriptSettingsAccepted {
						t.Error("settings patch preceded durable phase evidence")
					}
					var patch map[string]json.RawMessage
					wantFields := 1
					if streaming {
						wantFields = 2
					}
					if observation {
						wantFields = 2
					}
					if json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch) != wantFields || string(patch["tags"]) != `["updated"]` || streaming && string(patch["streaming_tail_consumers"]) != `[{"service":"updated-stream"}]` {
						t.Error("unexpected settings patch")
					}
					if observation {
						if mode == "observability-null" {
							if string(patch["observability"]) != "null" {
								t.Error("explicit observability null lost")
							}
						} else {
							for _, value := range []string{`"head_sampling_rate":null`, `"persist":true`, `"invocation_logs":false`, `"destinations":["keep-traces"]`, `"propagation_policy":null`, `"issues":null`} {
								if !bytes.Contains(patch["observability"], []byte(value)) {
									t.Error("extended settings lost null or unedited fields", value)
								}
							}
						}
					}
					if mode == "rejected-settings" {
						w.WriteHeader(403)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
					if mode != "ignored-settings" && mode != "observability-ignored" {
						for k, v := range patch {
							script[k] = v
						}
					}
					if mode == "lost-settings" || mode == "streaming-lost" || mode == "observability-lost" {
						w.WriteHeader(503)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
					result = script
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/scripts"):
					result = []any{map[string]any{"id": name, "has_modules": true, "etag": fmt.Sprint(number)}}
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/settings"):
					settings := map[string]any{"bindings": bindings, "compatibility_date": "2026-11-01"}
					for k, v := range script {
						settings[k] = v
					}
					result = settings
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/script-settings"):
					result = script
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/deployments"):
					traffic := []any{map[string]any{"version_id": activeID, "percentage": 100}}
					if split {
						traffic = []any{map[string]any{"version_id": newID, "percentage": 50}, map[string]any{"version_id": baseID, "percentage": 50}}
					}
					result = map[string]any{"deployments": []any{map[string]any{"id": deploymentID, "versions": traffic}}}
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/versions"):
					// The latest draft deliberately differs from the active version.
					result = map[string]any{"items": []any{map[string]any{"id": otherID}}}
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/workers/workers/fixture/versions/"):
					if !strings.HasSuffix(r.URL.Path, "/"+versionID) || r.URL.RawQuery != "include=modules,sourcemaps" {
						t.Error("wrong addressed version read", r.URL)
						w.WriteHeader(404)
						return
					}
					result = content()
				default:
					t.Error("unexpected API operation", r.Method, r.URL)
					w.WriteHeader(404)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if response := call(s, http.MethodGet, base+"/edit?mode=version", "", nil, "", ""); response.Code != 401 {
				t.Fatal("fixed editor lacks authentication")
			}
			if response := call(s, http.MethodGet, base+"/edit", "", cookie, csrf, ""); response.Code != 409 {
				t.Fatal("old active/latest guard was relaxed", response.Code)
			}
			response := call(s, http.MethodGet, base+"/edit?mode=version", "", cookie, csrf, "")
			var editor apps.WorkerEditor
			if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &editor) != nil || !editor.Versioned || editor.VersionNumber != 3 || editor.VersionID != baseID || len(editor.SourceMaps) != 1 || strings.Contains(response.Body.String(), "fixture-private-old-secret") {
				t.Fatal("fixed editor failed or leaked data", response.Code, response.Body)
			}
			tags := []string{"updated"}
			request := apps.WorkerUpdateRequest{ConfirmName: name, Revision: editor.Revision, Fingerprint: editor.Fingerprint, BaseVersionID: editor.VersionID, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bindings: []cloudflareapi.WorkerBindingChange{{Name: "MODE", Action: "set", Type: "plain_text", Value: "updated"}}, ScriptSettings: &cloudflareapi.WorkerScriptSettingsChange{Tags: &tags}}}
			if streaming {
				consumers := []cloudflareapi.WorkerStreamingTailConsumer{{Service: "updated-stream"}}
				request.ScriptSettings.StreamingTailConsumers = &consumers
			}
			if observation {
				change := `{"headSamplingRate":null,"agents":{"enabled":false},"issues":null,"logs":{"headSamplingRate":0,"destinations":[]},"traces":{"enabled":false,"propagationPolicy":null}}`
				if mode == "observability-null" {
					change = "null"
				}
				if err := json.Unmarshal([]byte(change), &request.ScriptSettings.Observability); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "no-settings" {
				request.ScriptSettings = nil
			}
			if mode == "assets" || strings.HasPrefix(mode, "asset-") {
				request.Assets = &cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture html")}}}, Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "none", NotFoundHandling: "none"}}
			}
			for _, invalid := range []apps.WorkerUpdateRequest{
				{ConfirmName: name, Revision: editor.Revision, Fingerprint: editor.Fingerprint, BaseVersionID: "latest", WorkerUpdateInput: request.WorkerUpdateInput},
				{ConfirmName: name, Revision: editor.Revision, Fingerprint: editor.Fingerprint, SourceMaps: &[]cloudflareapi.WorkerModule{}},
			} {
				body, _ := json.Marshal(invalid)
				if response := call(s, http.MethodPost, base+"/update", string(body), cookie, csrf, "http://panel.test"); response.Code != 400 || uploads != 0 || patches != 0 {
					t.Fatal("invalid version request reached mutation")
				}
			}
			body, _ := json.Marshal(request)
			response = call(s, http.MethodPost, base+"/update", string(body), cookie, csrf, "http://panel.test")
			if response.Code != 202 {
				t.Fatal("version update rejected", response.Code, response.Body)
			}
			var task tasks.Task
			if json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal("invalid task response")
			}
			task = waitForTask(t, a.Tasks, task.ID)
			record := readRecord()
			if uploads != 1 {
				t.Fatal("version upload was retried", uploads)
			}
			wantPatches := 0
			if mode == "success" || mode == "assets" || mode == "asset-root-path" || mode == "lost-settings" || mode == "rejected-settings" || mode == "ignored-settings" || mode == "streaming-settings" || mode == "streaming-lost" || observation && mode != "observability-drift" {
				wantPatches = 1
			}
			if patches != wantPatches {
				t.Fatal("settings phase violated", patches, wantPatches, task.Error)
			}
			if mode == "success" || mode == "no-settings" || mode == "assets" || mode == "asset-root-path" || mode == "streaming-settings" || mode == "observability-settings" || mode == "observability-null" {
				if task.State != "succeeded" || record.Status != "ready" || record.Update.ResolvedBy != "verified" || record.Update.ResultVersionID != newID {
					t.Fatal("verified update not completed", task.Error, record.Status)
				}
			} else if mode == "rejected-upload" {
				if task.State != "failed" || record.Status != "ready" || record.Update.ResolvedBy != "rejected" {
					t.Fatal("definite upload rejection not retained", task.Error)
				}
			} else if task.State != "partial" || task.Result["verifyRequired"] != true || record.Status != "unknown" {
				t.Fatal("receipt incorrectly marked ready", task.Error, record.Status)
			}
			if mode != "lost-upload" && mode != "rejected-upload" && record.Update.Version.UploadedVersionID != newID {
				t.Fatal("known upload ID was not persisted")
			}
			stored, _ := a.Store.Read(path, 64<<10)
			taskData, _ := a.Store.Read("tasks/"+task.ID+".json", 1<<20)
			for _, value := range []string{"fixture-pinned-token", "fixture-private-old-secret", "export default", `"content_base64"`, `"scriptSettingsPatch"`, `"tags":["updated"]`, `"streaming_tail_consumers":[{"service":"updated-stream"}]`} {
				if bytes.Contains(stored, []byte(value)) || bytes.Contains(taskData, []byte(value)) {
					t.Fatal("durable state or task leaked private input", value)
				}
			}
			collected, err := backup.Collect(a.Store)
			if err != nil || !bytes.Equal(collected[path], stored) {
				t.Fatal("version intent excluded from configuration backup", err)
			}
			packed, err := backup.Pack(collected, "test-config49")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ValidateBackup(packed); err != nil {
				t.Fatal("Config49/Worker26 backup rejected", err)
			}
			if mode == "observability-settings" {
				cfg := a.Config()
				cfg.SchemaVersion = 50
				collected["config.json"], _ = json.Marshal(cfg)
				older, err := backup.Pack(collected, "test-config50")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.ValidateBackup(older); err == nil {
					t.Fatal("Config50 accepted protected Worker28 observability state")
				}
			}
			if mode == "lost-settings" || mode == "streaming-lost" || mode == "observability-lost" {
				if err := a.RestoreBackup(context.Background(), packed); err != nil {
					t.Fatal(err)
				}
				a.Apps.Client.BaseURL = upstream.URL
				if restored, _ := a.Store.Read(path, 64<<10); !bytes.Equal(restored, stored) {
					t.Fatal("restore changed persisted upload evidence")
				}
			}
			// Recovery is read-only, including after configuration restore.
			if snapshot, err := a.Apps.RefreshWorker(context.Background(), "legacy", name); err != nil || snapshot.Record == nil {
				t.Fatal("recovery refresh failed", err)
			}
			if uploads != 1 || patches != wantPatches {
				t.Fatal("refresh replayed an uncertain mutation")
			}
			record = readRecord()
			if mode == "lost-settings" || mode == "streaming-lost" || mode == "observability-lost" {
				if record.Status != "ready" || record.Update.ResolvedBy != "verified" || record.Update.Version.ScriptSettingsAccepted {
					t.Fatal("lost settings receipt did not recover through exact readback")
				}
			} else if mode != "success" && mode != "no-settings" && mode != "assets" && mode != "asset-root-path" && mode != "rejected-upload" && mode != "streaming-settings" && mode != "observability-settings" && mode != "observability-null" && record.Status != "unknown" {
				t.Fatal("mismatched or unsubmitted update recovered as ready", record.Status)
			}
		})
	}
}
