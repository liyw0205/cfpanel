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
	"reflect"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerCronsClassicAndModuleLifecycle(t *testing.T) {
	for _, modules := range []bool{false, true} {
		kind := "service_worker"
		if modules {
			kind = "modules"
		}
		t.Run(kind, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			ctx := context.Background()
			account, name, token := strings.Repeat("a", 32), "cron-worker", "cron-fixture-token"
			etag, mode := "fixture-etag", ""
			reads, writes := 0, 0
			readbackDenied := false
			values := []string{"0 0 * * *"}
			recordPath := apps.RecordPath("legacy", "workers", name)
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("wrong effective credential")
					w.WriteHeader(403)
					return
				}
				send := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
				prefix := "/accounts/" + account + "/workers/scripts"
				script := prefix + "/" + name
				if r.URL.Path == script+"/schedules" {
					if r.Method == http.MethodPut {
						writes++
						data, err := a.Store.Read(recordPath, 64<<10)
						record, parseErr := apps.ParseRecord(recordPath, data)
						if err != nil || parseErr != nil || record.Schema != 25 || record.CronIntent == nil || a.Config().SchemaVersion != 47 {
							t.Error("write preceded durable Cron intent/schema", err, parseErr)
							w.WriteHeader(500)
							return
						}
						detail, err := a.Apps.ReadWorkerHistory("legacy", name, record.CronIntent.TaskID)
						if err != nil || detail.Entry.Purpose != "cron" || detail.ScriptType != kind || detail.Crons == nil || !reflect.DeepEqual(*detail.Crons, values) || strings.Contains(string(detail.Settings), "secret-fixture") {
							t.Error("write preceded complete redacted Cron snapshot", detail, err)
						}
						var body []struct {
							Cron string `json:"cron"`
						}
						if json.NewDecoder(r.Body).Decode(&body) != nil || body == nil {
							t.Error("invalid PUT array")
						}
						if mode == "reject" {
							w.WriteHeader(403)
							return
						}
						if mode == "unknown" {
							w.WriteHeader(503)
							return
						}
						values = make([]string, 0, len(body))
						for _, item := range body {
							values = append(values, item.Cron)
						}
						if mode == "unreadable" {
							readbackDenied = true
						}
						if mode == "lost" || mode == "unreadable" {
							w.WriteHeader(503)
							return
						}
					} else if r.Method == http.MethodGet {
						reads++
						if readbackDenied || mode == "read-denied" {
							w.WriteHeader(503)
							return
						}
					} else {
						t.Error("unexpected schedule mutation", r.Method)
						w.WriteHeader(400)
						return
					}
					items := []map[string]any{}
					for _, value := range values {
						item := map[string]any{"cron": value, "created_on": "2026-12-09T00:00:00Z"}
						if mode == "future" {
							item["future_setting"] = true
						}
						items = append(items, item)
					}
					send(map[string]any{"schedules": items})
					return
				}
				if r.Method != http.MethodGet {
					t.Error("unrelated cloud mutation", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				switch r.URL.Path {
				case prefix:
					send([]any{map[string]any{"id": name, "tag": strings.Repeat("b", 32), "etag": etag, "has_modules": modules}})
				case script + "/settings":
					send(map[string]any{"compatibility_date": "2026-12-01", "bindings": []any{map[string]any{"name": "SECRET", "type": "secret_text", "text": "secret-fixture"}}})
				case script + "/content/v2":
					w.Header().Set("Content-Type", "application/javascript+module")
					w.Header().Set("cf-entrypoint", "worker.js")
					_, _ = w.Write([]byte("export default { scheduled() {} }"))
				case script:
					w.Header().Set("Content-Type", "application/javascript")
					_, _ = w.Write([]byte("addEventListener('scheduled', event => event.waitUntil(Promise.resolve()));"))
				default:
					t.Error("Cron incorrectly requires version/deployment or unrelated endpoint", r.URL.Path)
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
				data, _ := json.Marshal(body)
				response := call(s, "POST", base+"/crons/"+action, string(data), cookie, csrf, "http://panel.test")
				if response.Code != 202 {
					t.Fatalf("submit %s: %d %s", action, response.Code, response.Body)
				}
				var task tasks.Task
				if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
					t.Fatal(err)
				}
				return waitForTask(t, a.Tasks, task.ID)
			}
			read := func() apps.WorkerCronsSnapshot {
				t.Helper()
				response := call(s, "GET", base+"/crons", "", cookie, "", "")
				var snapshot apps.WorkerCronsSnapshot
				if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil || strings.Contains(response.Body.String(), token) || strings.Contains(response.Body.String(), "secret-fixture") {
					t.Fatalf("unsafe Cron cache: %d %s", response.Code, response.Body)
				}
				return snapshot
			}
			request := func(target []string) apps.WorkerCronsRequest {
				v := read()
				return apps.WorkerCronsRequest{ConfirmName: name, Revision: v.Record.Revision, Fingerprint: v.Fingerprint, Crons: target}
			}
			if response := call(s, "GET", base+"/crons", "", nil, "", ""); response.Code != 401 {
				t.Fatal("Cron cache is public")
			}
			if response := call(s, "POST", base+"/crons/configure", `{}`, cookie, "", "http://panel.test"); response.Code != 403 {
				t.Fatal("Cron skipped CSRF")
			}
			if response := call(s, "POST", base+"/crons/configure", `{}`, cookie, csrf, "http://panel.test"); response.Code != 400 {
				t.Fatal("Cron skipped confirmation")
			}
			if !read().CacheMiss {
				t.Fatal("unread cache looks current")
			}
			if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" {
				t.Fatal(task)
			}
			if read().CacheMiss || !read().Editable || reads != 1 {
				t.Fatal("initial Cron discovery", read(), reads)
			}
			before := reads
			_ = submit("refresh", map[string]bool{"automatic": true})
			_ = submit("refresh", map[string]bool{"automatic": false})
			if reads != before {
				t.Fatal("refresh ignored five-minute/15-second cache", reads)
			}
			if task := submit("configure", request([]string{"*/5 * * * *"})); task.State != "succeeded" || writes != 1 || read().Record.CronIntent != nil {
				t.Fatal("Cron update failed", task, writes)
			}
			history, err := a.Apps.WorkerHistory("legacy", name)
			if err != nil || len(history) != 1 || history[0].Purpose != "cron" {
				t.Fatal(history, err)
			}
			response := call(s, "GET", base+"/history/"+history[0].ID+"/download", "", cookie, "", "")
			reader, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
			if response.Code != 200 || err != nil {
				t.Fatal("Cron ZIP unavailable", response.Code, err)
			}
			found := false
			for _, file := range reader.File {
				f, err := file.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(f)
				_ = f.Close()
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(data, []byte("secret-fixture")) {
					t.Fatal("Cron ZIP leaked secret")
				}
				if file.Name == "crons.json" {
					found = bytes.Contains(data, []byte("0 0 * * *"))
				}
			}
			if !found {
				t.Fatal("Cron ZIP lost prior triggers")
			}
			if task := submit("configure", request(values)); task.State != "succeeded" || writes != 1 {
				t.Fatal("unchanged Cron wrote again", task)
			}
			stale := request([]string{"*/10 * * * *"})
			values = []string{"*/7 * * * *"}
			if task := submit("configure", stale); task.State != "failed" || writes != 1 {
				t.Fatal("drift was overwritten", task)
			}
			values = []string{"*/5 * * * *"}
			mode = "reject"
			if task := submit("configure", request([]string{"*/10 * * * *"})); task.State != "failed" || writes != 2 || read().Record.CronIntent != nil {
				t.Fatal("definite rejection remained locked", task)
			}
			mode = "lost"
			if task := submit("configure", request([]string{"*/10 * * * *"})); task.State != "succeeded" || writes != 3 || read().Record.CronIntent != nil {
				t.Fatal("lost response not verified read-only", task)
			}
			mode = "unknown"
			if task := submit("configure", request([]string{"*/15 * * * *"})); task.State != "partial" || writes != 4 || read().Record.CronIntent == nil {
				t.Fatal("unknown Cron not retained", task)
			}
			pending := read()
			if task := submit("configure", request([]string{"*/15 * * * *"})); task.State != "failed" || writes != 4 {
				t.Fatal("unknown PUT replayed", task)
			}
			if err := a.Apps.ForgetWorker(ctx, "legacy", name, pending.Record.Revision); !errors.Is(err, apps.ErrCronPending) {
				t.Fatal("forget bypassed Cron intent", err)
			}
			if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, pending.Record.Fingerprint); !errors.Is(err, apps.ErrCronPending) {
				t.Fatal("adoption bypassed Cron intent", err)
			}
			if _, err := a.Apps.ReadWorkerEditor(ctx, "legacy", name); !errors.Is(err, apps.ErrCronPending) {
				t.Fatal("editor bypassed Cron intent", err)
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, err := backup.Pack(files, "test-cron")
			if err != nil {
				t.Fatal(err)
			}
			originalConfig := files["config.json"]
			cfg := a.Config()
			cfg.SchemaVersion = 46
			files["config.json"], _ = json.Marshal(cfg)
			incompatible, err := backup.Pack(files, "test-old")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ValidateBackup(incompatible); err == nil {
				t.Fatal("old config accepted Cron intent")
			}
			files["config.json"] = originalConfig
			if err := a.RestoreBackup(ctx, packed); err != nil || writes != 4 {
				t.Fatal("backup replayed PUT", err, writes)
			}
			if !read().CacheMiss || read().Record.CronIntent == nil {
				t.Fatal("backup retained stale Cron cache or lost intent", read())
			}
			a.Apps = apps.New(a.Store, a.Accounts)
			a.Apps.Client.BaseURL = upstream.URL
			mode = ""
			if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" || writes != 4 || read().Record.CronIntent == nil {
				t.Fatal("restart replayed or guessed unknown Cron", task)
			}
			if task := submit("acknowledge", request(nil)); task.State != "succeeded" || writes != 4 || read().Record.CronIntent != nil {
				t.Fatal("explicit acceptance changed cloud state", task)
			}
			mode = "future"
			a.Apps.Invalidate()
			if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" || read().Editable {
				t.Fatal("unknown schedule not read-only", task)
			}
			if task := submit("configure", request([]string{})); task.State != "failed" || writes != 4 {
				t.Fatal("unknown schedule fields overwritten", task)
			}
			mode = ""
			a.Apps.Invalidate()
			_ = submit("refresh", map[string]bool{"automatic": true})
			if task := submit("configure", request([]string{})); task.State != "succeeded" || writes != 5 || len(values) != 0 || read().Record.CronIntent != nil {
				t.Fatal("explicit clear failed", task)
			}
			mode = "unreadable"
			if task := submit("configure", request([]string{"*/20 * * * *"})); task.State != "partial" || writes != 6 || read().Record.CronIntent == nil || len(read().Items) != 0 {
				t.Fatal("failed readback discarded old cache or intent", task)
			}
			mode = "future"
			readbackDenied = false
			if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" || read().Editable || read().Record.CronIntent == nil || writes != 6 {
				t.Fatal("unknown settings incorrectly proved pending PUT", task)
			}
			mode = ""
			if task := submit("refresh", map[string]bool{"automatic": true}); task.State != "succeeded" || read().Record.CronIntent != nil || writes != 6 {
				t.Fatal("successful readback did not resolve pending intent", task)
			}
		})
	}
}
