package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerConfigurationSnapshotHTTPAndZIP(t *testing.T) {
	for _, mode := range []string{"classic", "modules", "unknown", "empty", "cron-drift", "unknown-drift", "source-drift", "hook", "pending"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			account, name, token := strings.Repeat("a", 32), "routing-worker", "routing-fixture-token"
			modules := mode == "modules"
			fixture := &workerRoutingFixture{}
			prefix := "/accounts/" + account + "/workers"
			script := prefix + "/scripts/" + name
			versionID, deploymentID := "11111111-1111-4111-8111-111111111111", "33333333-3333-4333-8333-333333333333"
			schedules := 0
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					fixture.writes.Add(1)
					w.WriteHeader(400)
					return
				}
				send := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
				switch r.URL.Path {
				case prefix + "/scripts":
					send([]any{map[string]any{"id": name, "tag": strings.Repeat("c", 32), "etag": "fixture-etag", "has_modules": modules}})
				case script:
					w.Header().Set("Content-Type", "application/javascript")
					code := "addEventListener('fetch', event => event.respondWith(new Response('original')))"
					if mode == "source-drift" && schedules > 0 {
						code += "; // changed"
					}
					_, _ = io.WriteString(w, code)
				case script + "/schedules":
					schedules++
					cron := "0 0 * * *"
					if mode == "cron-drift" && schedules == 2 {
						cron = "0 1 * * *"
					}
					items := []any{map[string]any{"cron": cron, "created_on": "2026-12-10T00:00:00Z"}}
					if mode == "unknown" || mode == "unknown-drift" {
						value := "private-cron-fixture"
						if mode == "unknown-drift" && schedules == 2 {
							value += "-changed"
						}
						items[0].(map[string]any)["future_secret"] = value
					}
					if mode == "empty" {
						items = []any{}
					}
					send(map[string]any{"schedules": items})
				case script + "/deployments":
					send(map[string]any{"deployments": []any{map[string]any{"id": deploymentID, "versions": []any{map[string]any{"version_id": versionID, "percentage": 100}}, "created_on": "2026-12-01T00:00:00Z", "source": "api"}}})
				case prefix + "/workers/" + name + "/versions/" + versionID:
					send(map[string]any{"id": versionID, "number": 3, "created_on": "2026-12-01T00:00:00Z", "main_module": "worker.mjs", "compatibility_date": "2026-12-01",
						"bindings":   []any{map[string]string{"name": "AUTH", "type": "secret_text", "text": "private-version-fixture"}},
						"containers": []any{map[string]string{"class_name": "Runner", "image": "fixture/image:1"}},
						"modules":    []any{map[string]string{"name": "worker.mjs", "content_type": "application/javascript+module", "content_base64": base64.StdEncoding.EncodeToString([]byte("export default {fetch(){return new Response('original')}}"))}, map[string]string{"name": "worker.mjs.map", "content_type": "application/source-map", "content_base64": base64.StdEncoding.EncodeToString([]byte(`{"version":3,"sources":["worker.ts"],"mappings":""}`))}}})
				case script + "/script-settings":
					send(map[string]any{"logpush": true, "tags": []string{"keep"}})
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
			record, err := a.Apps.AdoptWorker(ctx, "legacy", name, current.Worker.Fingerprint)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "hook" {
				a.Apps.BeforeWorkerConfiguration = func() error { return apps.ErrWorkerHistory }
			}
			if mode == "pending" {
				record.Schema = 25
				record.CronIntent = &apps.WorkerCronIntent{Fingerprint: strings.Repeat("8", 64), TaskID: strings.Repeat("2", 24), CreatedAt: record.UpdatedAt}
				if err := a.Store.WriteJSON(apps.RecordPath("legacy", "workers", name), record); err != nil {
					t.Fatal(err)
				}
			}
			base := "/api/apps/accounts/legacy/workers/" + name + "/history"
			body, _ := json.Marshal(apps.WorkerConfigurationRequest{ConfirmName: name, Revision: record.Revision})
			for _, request := range []struct {
				body, csrf string
				cookie     *http.Cookie
				status     int
			}{
				{string(body), csrf, nil, 401}, {string(body), "", cookie, 403}, {`{"confirmName":"other","revision":1}`, csrf, cookie, 400},
			} {
				if response := call(s, http.MethodPost, base, request.body, request.cookie, request.csrf, "http://panel.test"); response.Code != request.status {
					t.Fatal("snapshot auth/validation", response.Code, response.Body)
				}
			}
			if schedules != 0 {
				t.Fatal("invalid request reached cloud")
			}
			response := call(s, http.MethodPost, base, string(body), cookie, csrf, "http://panel.test")
			var started tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &started) != nil {
				t.Fatal("save task", response.Code, response.Body)
			}
			done := waitForTask(t, a.Tasks, started.ID)
			if fixture.writes.Load() != 0 {
				t.Fatal("snapshot wrote cloud state")
			}
			items, err := a.Apps.WorkerHistory("legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cron-drift" || mode == "unknown-drift" || mode == "source-drift" || mode == "hook" || mode == "pending" {
				if done.State != "failed" || len(items) != 0 {
					t.Fatal("failed capture persisted snapshot", done, items)
				}
				return
			}
			if done.State != "succeeded" || done.Kind != "apps.worker.history.save" || done.Result["remoteChanged"] != false || done.Result["snapshotId"] != done.ID || len(items) != 1 {
				t.Fatal("combined snapshot not saved", done, items)
			}
			if cfg, err := config.Load(a.Store); err != nil || cfg.SchemaVersion != 52 || a.Config().SchemaVersion != 52 {
				t.Fatal("Config52 not durable before write", err)
			}
			detail, err := a.Apps.ReadWorkerHistory("legacy", name, done.ID)
			if err != nil || detail.Configuration == nil || detail.Configuration.Crons.Editable != (mode != "unknown") || (detail.Version != nil) != modules || detail.Entry.DomainCount != 1 || detail.Entry.RouteCount != 1 {
				t.Fatal("snapshot incomplete", detail, err)
			}
			if (detail.Entry.CronCount == 0) != (mode == "empty") {
				t.Fatal("empty Cron state lost")
			}
			for _, target := range []string{base, base + "/" + done.ID, base + "/" + done.ID + "/download"} {
				if response := call(s, "GET", target, "", nil, "", ""); response.Code != 401 {
					t.Fatal("snapshot exposed without auth", target)
				}
			}
			response = call(s, "GET", base+"/"+done.ID, "", cookie, "", "")
			if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("snapshot detail", response.Code)
			}
			for _, value := range []string{token, "private-version-fixture", "private-cron-fixture", "private-routing-fixture", "versionMetadata", "versionScriptSettings", "fixture/image"} {
				if strings.Contains(response.Body.String(), value) {
					t.Fatal("private fields leaked to ordinary JSON", value)
				}
			}
			response = call(s, "GET", base+"/"+done.ID+"/download", "", cookie, "", "")
			if response.Code != 200 || response.Header().Get("Content-Type") != "application/zip" {
				t.Fatal("snapshot ZIP", response.Code)
			}
			reader, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{}
			for _, file := range reader.File {
				if file.Mode().Perm() != 0600 {
					t.Fatal("ZIP permissions")
				}
				f, err := file.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(f)
				_ = f.Close()
				if err != nil {
					t.Fatal(err)
				}
				files[file.Name] = data
				for _, value := range []string{token, "private-version-fixture", "private-cron-fixture", "private-routing-fixture"} {
					if bytes.Contains(data, []byte(value)) {
						t.Fatal("ZIP leaked credential", value)
					}
				}
			}
			if len(files["routing.json"]) == 0 || len(files["cron-state.json"]) == 0 || bytes.Contains(files["manifest.json"], []byte("domains and routes")) || (len(files["version-metadata.json"]) > 0) != modules || (len(files["sourcemaps/worker.mjs.map"]) > 0) != modules {
				t.Fatal("ZIP missing combined components")
			}
			log, err := a.Store.Read("tasks/"+done.ID+".json", 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{token, "private-version-fixture", "private-cron-fixture", "private-routing-fixture", "export default", "addEventListener", "example.com"} {
				if bytes.Contains(log, []byte(value)) {
					t.Fatal("task leaked snapshot content", value)
				}
			}
			if _, err := a.Apps.ReadWorkerHistory("legacy", "other", done.ID); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("wrong worker could read history", err)
			}
		})
	}
}
