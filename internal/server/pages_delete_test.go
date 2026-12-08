package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesDeletionLifecycleAndProtection(t *testing.T) {
	for _, scenario := range []string{"static", "functions", "git", "legacy-deploy", "lost-response", "unknown", "delayed-absence", "named-404", "rejected", "save-fails", "drift", "post-save-drift"} {
		t.Run(scenario, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			accountID, name := strings.Repeat("a", 32), "fixture"
			base, remote := "/api/apps/accounts/legacy/pages/"+name, "/accounts/"+accountID+"/pages/projects"
			file := apps.RecordPath("legacy", "pages", name)
			exists, listFails, writes, domainReads := true, false, 0, 0
			projectID, mode, token := "project-1", "normal", "fixture-global-token"
			var mu sync.Mutex
			project := func() map[string]any {
				var source any
				if scenario == "git" {
					source = map[string]string{"type": "github"}
				}
				return map[string]any{"id": projectID, "name": name, "created_on": "2026-01-01T00:00:00Z", "subdomain": "fixture-unique.pages.dev", "production_branch": "main", "domains": []string{"fixture-unique.pages.dev", "old.example.com"}, "source": source, "uses_functions": scenario == "functions" || scenario == "git", "deployment_configs": map[string]any{
					"production": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "private-fixture-value"}}, "kv_namespaces": map[string]any{"KV": map[string]string{"namespace_id": strings.Repeat("b", 32)}}},
					"preview":    map[string]any{"d1_databases": map[string]any{"DB": map[string]string{"id": "11111111-1111-4111-8111-111111111111"}}, "r2_buckets": map[string]any{"BUCKET": map[string]string{"name": "persistent-bucket"}}},
				}}
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("wrong effective token")
				}
				var result any
				switch {
				case r.URL.Path == remote && r.Method == "GET":
					if listFails {
						w.WriteHeader(503)
						return
					}
					result = []any{}
					if exists {
						result = []any{project()}
					}
				case r.URL.Path == remote+"/"+name && r.Method == "GET":
					if !exists || mode == "named-404" {
						w.WriteHeader(404)
						return
					}
					result = project()
				case r.URL.Path == remote+"/"+name+"/domains" && r.Method == "GET":
					domainReads++
					if mode == "post-save-drift" && domainReads%2 == 0 {
						projectID = "replacement"
					}
					result = []any{map[string]any{"id": "domain-1", "domain_id": "binding-1", "name": "old.example.com", "status": "active", "created_on": "2026-01-01T00:00:00Z"}}
				case r.URL.Path == remote+"/"+name && r.Method == "DELETE":
					writes++
					data, readErr := a.Store.Read(file, 64<<10)
					record, parseErr := apps.ParseRecord(file, data)
					if readErr != nil || parseErr != nil || record.Schema != 13 || record.PagesDeleteIntent == nil || record.PagesDeleteIntent.ProjectID != "project-1" || a.Config().SchemaVersion != 17 {
						t.Errorf("deletion preceded intent/schema: %+v %v %v", record, readErr, parseErr)
					}
					if r.URL.RawQuery != "" || r.ContentLength > 0 {
						t.Error("unexpected forced deletion or body")
					}
					if mode == "rejected" {
						w.WriteHeader(403)
						return
					}
					if mode == "unknown" || mode == "named-404" {
						w.WriteHeader(500)
						return
					}
					exists = false
					if mode == "delayed-absence" {
						listFails = true
					}
					if mode == "lost-response" {
						w.WriteHeader(500)
						return
					}
				default:
					t.Errorf("unexpected resource/DNS/mutation request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if err := a.Apps.Configure(context.Background(), "legacy", accountID, token, "pages", 0, true); err != nil {
				t.Fatal(err)
			}
			initial, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, initial.Project.Fingerprint, false, 0); err != nil {
				t.Fatal(err)
			}
			if scenario == "legacy-deploy" {
				cached, _ := a.Apps.CachedPages("legacy", name)
				record := *cached.Record
				record.Pages.Kind, record.Pages.Branch, record.Pages.Environment = "deploy", "main", "production"
				record.Pages.Marker, record.Pages.ArtifactSHA256 = "CFPanel "+strings.Repeat("a", 24), strings.Repeat("b", 64)
				if err := a.Store.WriteJSON(file, record); err != nil {
					t.Fatal(err)
				}
			}
			snapshot, err := a.Apps.RefreshPagesDelete(context.Background(), "legacy", name)
			if err != nil || snapshot.Preview == nil || len(snapshot.Preview.Domains) != 1 {
				t.Fatal("missing preview", err)
			}
			data, _ := json.Marshal(snapshot)
			if strings.Contains(string(data), "private-fixture-value") {
				t.Fatal("secret leaked in preview")
			}
			request := func(action string, input any) tasks.Task {
				t.Helper()
				data, _ := json.Marshal(input)
				response := call(s, "POST", base+"/deletion/"+action, string(data), cookie, csrf, "http://panel.test")
				if response.Code != 202 {
					t.Fatalf("request %s: %d %s", action, response.Code, response.Body)
				}
				var task tasks.Task
				_ = json.Unmarshal(response.Body.Bytes(), &task)
				return waitForTask(t, a.Tasks, task.ID)
			}
			body := apps.PagesDeleteRequest{ConfirmName: name, Revision: snapshot.Record.Revision, Fingerprint: snapshot.Preview.Fingerprint}
			bad := body
			bad.ConfirmName = "wrong"
			badData, _ := json.Marshal(bad)
			if response := call(s, "POST", base+"/deletion/delete", string(badData), cookie, csrf, "http://panel.test"); response.Code != 400 || writes != 0 {
				t.Fatal("name confirmation bypassed")
			}
			mode = scenario
			if scenario == "save-fails" {
				a.Apps.BeforePagesDelete = func() error { return errors.New("fixture save failure") }
			}
			if scenario == "drift" {
				projectID = "replacement"
			}
			if scenario == "post-save-drift" {
				domainReads = 0
			}
			// The named 404 is only injected after the irreversible call.
			if scenario == "named-404" {
				mode = "unknown"
			}
			task := request("delete", body)
			if scenario == "static" || scenario == "functions" || scenario == "git" || scenario == "legacy-deploy" || scenario == "lost-response" {
				if task.State != "succeeded" || task.Result["deleted"] != true || writes != 1 {
					t.Fatalf("deletion: %+v writes=%d", task, writes)
				}
				if _, err := a.Store.Read(file, 64<<10); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("local record not cleared", err)
				}
				if err := a.Apps.CheckAccountUnused("legacy"); err != nil {
					t.Fatal("deleted project kept account lock", err)
				}
				return
			}
			if scenario != "unknown" && scenario != "named-404" && scenario != "delayed-absence" {
				if task.State != "failed" || scenario != "rejected" && writes != 0 {
					t.Fatalf("gate failed: %+v writes=%d", task, writes)
				}
				current, _ := a.Apps.CachedPagesDelete("legacy", name)
				if current.Record.PagesDeleteIntent != nil {
					t.Fatal("unsent/rejected deletion kept intent")
				}
				return
			}
			if task.State != "partial" || task.Result["verifyRequired"] != true || writes != 1 {
				t.Fatal("unknown deletion not protected", task)
			}
			current, err := a.Apps.CachedPagesDelete("legacy", name)
			if err != nil || current.Record.PagesDeleteIntent == nil {
				t.Fatal("intent not persisted", err)
			}
			if request("delete", apps.PagesDeleteRequest{ConfirmName: name, Revision: current.Record.Revision, Fingerprint: body.Fingerprint}).State != "failed" || writes != 1 {
				t.Fatal("unknown deletion replayed")
			}
			if err := a.Apps.ForgetPages(context.Background(), "legacy", name, current.Record.Revision); !errors.Is(err, apps.ErrPagesDeletePending) {
				t.Fatal("forget bypassed deletion", err)
			}
			if _, err := a.Apps.DeployPages(context.Background(), "legacy", name, "main", "production", initial.Project.Fingerprint, current.Record.Revision, cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, nil); !errors.Is(err, apps.ErrPagesDeletePending) {
				t.Fatal("deploy bypassed deletion", err)
			}
			date := "2026-01-01"
			if _, err := a.Apps.ChangePagesConfig(context.Background(), "legacy", name, apps.PagesConfigRequest{ConfirmName: name, Revision: current.Record.Revision, Fingerprint: initial.Project.Fingerprint, PagesConfigChange: cloudflareapi.PagesConfigChange{Environment: "production", CompatibilityDate: &date}}, nil); !errors.Is(err, apps.ErrPagesDeletePending) {
				t.Fatal("config bypassed deletion", err)
			}
			if _, err := a.Apps.ChangePagesDomain(context.Background(), "legacy", name, "attach", apps.PagesDomainRequest{ConfirmName: name, Hostname: "new.example.com", Revision: current.Record.Revision, ProjectFingerprint: initial.Project.Fingerprint}, nil); !errors.Is(err, apps.ErrPagesDeletePending) {
				t.Fatal("domain bypassed deletion", err)
			}
			if scenario != "delayed-absence" {
				if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, initial.Project.Fingerprint, true, current.Record.Revision); !errors.Is(err, apps.ErrPagesDeletePending) {
					t.Fatal("adopt bypassed deletion", err)
				}
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, err := backup.Pack(files, "v0.27.0")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ValidateBackup(packed); err != nil {
				t.Fatal("backup invalid", err)
			}
			cfg := a.Config()
			cfg.SchemaVersion = 16
			files["config.json"], _ = json.Marshal(cfg)
			badBackup, _ := backup.Pack(files, "v0.26.0")
			if _, err := a.ValidateBackup(badBackup); err == nil {
				t.Fatal("missing schema protection")
			}
			if err := a.RestoreBackup(context.Background(), packed); err != nil {
				t.Fatal(err)
			}
			a.Apps.Client.BaseURL = upstream.URL
			current, _ = a.Apps.CachedPagesDelete("legacy", name)
			if !current.CacheMiss || current.Record.PagesDeleteIntent == nil || writes != 1 {
				t.Fatal("restore lost intent or replayed")
			}
			if scenario == "delayed-absence" {
				listFails = false
				completed := request("refresh", map[string]bool{})
				if completed.State != "succeeded" || completed.Result["deleted"] != true || writes != 1 {
					t.Fatal("read-only recovery failed or replayed deletion", completed)
				}
				return
			}
			if scenario == "named-404" {
				mode = "named-404"
				if request("refresh", map[string]bool{}).State != "failed" {
					t.Fatal("named 404 proved absence")
				}
				current, _ = a.Apps.CachedPagesDelete("legacy", name)
				if current.Record.PagesDeleteIntent == nil {
					t.Fatal("named 404 released intent")
				}
				mode = "normal"
			}
			listFails = true
			if request("refresh", map[string]bool{}).State != "failed" {
				t.Fatal("incomplete list proved absence")
			}
			listFails = false
			projectID = "replacement"
			replaced, err := a.Apps.RefreshPagesDelete(context.Background(), "legacy", name)
			if err != nil || replaced.Outcome != "replaced" || replaced.Record.PagesDeleteIntent == nil {
				t.Fatal("same-name replacement was claimed", err)
			}
			accepted := request("acknowledge", apps.PagesDeleteRequest{ConfirmName: name, Revision: replaced.Record.Revision, Fingerprint: replaced.Preview.Fingerprint})
			if accepted.State != "succeeded" || accepted.Result["remoteChanged"] != false || writes != 1 {
				t.Fatal("accept replayed deletion", accepted)
			}
			current, _ = a.Apps.CachedPagesDelete("legacy", name)
			if current.Record.Pages.ProjectID != "project-1" || current.Record.PagesDeleteIntent != nil {
				t.Fatal("accept auto-adopted replacement")
			}
			if request("delete", apps.PagesDeleteRequest{ConfirmName: name, Revision: current.Record.Revision, Fingerprint: replaced.Preview.Fingerprint}).State != "failed" || writes != 1 {
				t.Fatal("replacement deleted without explicit adoption")
			}
		})
	}
}
