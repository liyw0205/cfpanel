package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesFunctionsDeploymentRecoveryAndProtection(t *testing.T) {
	for _, tc := range []struct {
		mode, environment, state string
		modules, unknown, empty  bool
	}{
		{"success", "preview", "succeeded", false, false, false},
		{"success", "production", "succeeded", true, true, false},
		{"success", "preview", "succeeded", false, false, true},
		{"lost", "preview", "partial", true, false, false},
		{"missing", "production", "partial", false, false, false},
		{"wrong", "preview", "partial", false, false, false},
		{"failure", "preview", "failed", true, false, false},
		{"canceled", "preview", "failed", false, false, false},
		{"drift", "preview", "failed", false, false, false},
		{"persist", "preview", "failed", false, false, false},
		{"git", "preview", "failed", true, false, false},
	} {
		t.Run(tc.mode+"-"+tc.environment, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			accountID, name, mode := strings.Repeat("a", 32), "fixture", tc.mode
			remote := "/accounts/" + accountID + "/pages/projects/" + name
			base, recordPath := "/api/apps/accounts/legacy/pages/"+name, apps.RecordPath("legacy", "pages", name)
			writes, uploads, drift, deployment := 0, 0, false, (*cloudflareapi.PagesDeployment)(nil)
			var mu sync.Mutex
			configs := map[string]any{
				"production": map[string]any{"compatibility_date": "2026-01-01", "env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "fixture-private-secret"}}, "kv_namespaces": map[string]any{"KV": map[string]string{"namespace_id": "persistent-kv"}}},
				"preview":    map[string]any{"compatibility_date": "2025-01-01", "compatibility_flags": []string{"nodejs_compat"}, "d1_databases": map[string]any{"DB": map[string]string{"id": "persistent-d1"}}, "r2_buckets": map[string]any{"BUCKET": map[string]string{"name": "persistent-r2"}}, "unknown_extension": map[string]bool{"enabled": true}},
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				var result any = map[string]any{}
				switch {
				case r.URL.Path == strings.TrimSuffix(remote, "/"+name) && r.Method == "GET":
					result = []any{}
				case r.URL.Path == remote && r.Method == "GET":
					functions := any(!tc.empty)
					if tc.unknown {
						functions = nil
					}
					result = map[string]any{"id": "project-1", "name": name, "production_branch": "main", "source": nil, "uses_functions": functions, "canonical_deployment": map[string]any{"id": "prior-deployment", "uses_functions": functions}, "deployment_configs": configs}
					if mode == "git" {
						result.(map[string]any)["source"] = map[string]string{"type": "github"}
					}
					if drift {
						result.(map[string]any)["latest_deployment"] = map[string]any{"id": "external-deployment", "uses_functions": true}
					}
				case strings.HasSuffix(r.URL.Path, "/upload-token"):
					uploads++
					result = map[string]string{"jwt": "fixture-upload-jwt"}
				case r.URL.Path == "/pages/assets/check-missing":
					var body struct{ Hashes []string }
					_ = json.NewDecoder(r.Body).Decode(&body)
					if len(body.Hashes) != 1 {
						t.Error("server files entered asset manifest")
					}
					result = []string{}
				case r.URL.Path == "/pages/assets/upsert-hashes":
					if mode == "drift" {
						drift = true
					}
				case r.URL.Path == remote+"/deployments" && r.Method == "POST":
					writes++
					data, err := a.Store.Read(recordPath, 64<<10)
					record, parseErr := apps.ParseRecord(recordPath, data)
					if err != nil || parseErr != nil || record.Schema != 12 || a.Config().SchemaVersion != 16 || record.Pages.UsesFunctions == nil || !*record.Pages.UsesFunctions || !record.Pages.Submitted {
						t.Error("Functions deployment preceded durable schema/intent", record, err, parseErr)
					}
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
						return
					}
					defer r.MultipartForm.RemoveAll()
					if r.FormValue("deployment_configs") != "" || r.FormValue("wrangler_config_hash") != "" || len(r.MultipartForm.File["_worker.bundle"]) != 1 || len(r.MultipartForm.File["_routes.json"]) != 1 {
						t.Error("missing Functions or rewrote project configuration")
					}
					flag := true
					deployment = &cloudflareapi.PagesDeployment{ID: "deployment-1", Environment: tc.environment, UsesFunctions: &flag, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), LatestStage: cloudflareapi.PagesStage{Name: "deploy", Status: "success"}}
					deployment.Trigger.Metadata.Branch, deployment.Trigger.Metadata.CommitHash, deployment.Trigger.Metadata.CommitMessage = r.FormValue("branch"), r.FormValue("commit_hash"), r.FormValue("commit_message")
					if mode == "lost" {
						w.WriteHeader(500)
						_, _ = w.Write([]byte(`{"success":false}`))
						return
					}
					result = deployment
				case r.URL.Path == remote+"/deployments" && r.Method == "GET":
					result = []any{deployment}
				case r.URL.Path == remote+"/deployments/deployment-1" && r.Method == "GET":
					copy := *deployment
					if mode == "missing" || mode == "failure" || mode == "canceled" {
						copy.UsesFunctions = nil
					} else if mode == "wrong" {
						flag := false
						copy.UsesFunctions = &flag
					}
					if mode == "failure" {
						copy.LatestStage = cloudflareapi.PagesStage{Name: "build", Status: "failure"}
					} else if mode == "canceled" {
						copy.LatestStage.Status = "canceled"
					}
					result = copy
				default:
					t.Error("unexpected cloud request (including configuration/resource write)", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			a.Apps.Client.BaseURL = upstream.URL
			if err := a.Apps.Configure(context.Background(), "legacy", accountID, "fixture-token", "pages", 0, true); err != nil {
				t.Fatal(err)
			}
			snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
			if err != nil {
				t.Fatal(err)
			}
			record, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, false, 0)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "persist" {
				a.Apps.BeforePagesFunctions = func() error { return errors.New("fixture save failed") }
			}
			entry := "_worker.js"
			if tc.modules {
				entry += "/index.js"
			}
			artifact := cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture-private-html")}, {Name: entry, Content: []byte("export default {fetch() {return new Response('fixture-private-code')}}")}, {Name: "_routes.json", Content: []byte(`{"version":1,"include":["/*"],"exclude":[]}`)}}}
			if tc.modules {
				artifact.Files = append(artifact.Files, cloudflareapi.PagesFile{Name: "_worker.js/data.bin", Content: []byte{0, 255}})
			}
			if tc.empty {
				artifact.Files = artifact.Files[1:]
			}
			branch := "preview"
			if tc.environment == "production" {
				branch = "main"
			}
			body := map[string]any{"confirmName": name, "fingerprint": snapshot.Project.Fingerprint, "revision": record.Revision, "environment": tc.environment, "branch": branch, "artifact": artifact}
			deploy := func() tasks.Task {
				data, _ := json.Marshal(body)
				response := call(s, "POST", base+"/deploy", string(data), cookie, csrf, "http://panel.test")
				if response.Code != 202 {
					t.Fatalf("deploy request: %d %s", response.Code, response.Body)
				}
				var task tasks.Task
				_ = json.Unmarshal(response.Body.Bytes(), &task)
				return waitForTask(t, a.Tasks, task.ID)
			}
			task := deploy()
			if task.State != tc.state || (task.Result["deploymentVerified"] == true) != (tc.state == "succeeded") {
				t.Fatalf("unexpected terminal outcome: %+v", task)
			}
			if mode == "git" || mode == "persist" || mode == "drift" {
				if writes != 0 || (mode == "git" || mode == "persist") && uploads != 0 {
					t.Fatal("deployment escaped preflight/durable intent/drift gate")
				}
				return
			}
			if writes != 1 {
				t.Fatal("deployment was replayed")
			}
			if tc.state == "partial" {
				if task.Result["verifyRequired"] != true {
					t.Fatal("uncertainty lost")
				}
				a.Apps.Invalidate()
				pending, _ := a.Apps.CachedPages("legacy", name)
				if pending.Record == nil || pending.Record.Status != "unknown" {
					t.Fatal("unknown Functions outcome did not persist its state", pending.Record)
				}
				body["revision"] = pending.Record.Revision
				if duplicate := deploy(); duplicate.State != "failed" || writes != 1 {
					t.Fatal("uncertain Functions deployment replayed")
				}
				mu.Lock()
				mode = "success"
				mu.Unlock()
			}
			snapshot, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
			want := "ready"
			if tc.state == "failed" {
				want = "failed"
			}
			if err != nil || snapshot.Record.Status != want || snapshot.Record.Pages.UsesFunctions == nil || !*snapshot.Record.Pages.UsesFunctions || writes != 1 {
				t.Fatalf("read-only recovery failed: %+v %v", snapshot, err)
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, _ := backup.Pack(files, "v0.26.0")
			if _, err := a.ValidateBackup(packed); err != nil {
				t.Fatal("Functions backup rejected", err)
			}
			cfg := a.Config()
			cfg.SchemaVersion = 15
			files["config.json"], _ = json.Marshal(cfg)
			wrong, _ := backup.Pack(files, "v0.25.0")
			if _, err := a.ValidateBackup(wrong); err == nil {
				t.Fatal("Functions record accepted without config16 protection")
			}
			if err := a.RestoreBackup(context.Background(), packed); err != nil || writes != 1 {
				t.Fatal("backup restore mutated cloud resources", err)
			}
			legacy := *snapshot.Record
			intent := *legacy.Pages
			legacy.Pages, legacy.Schema, intent.UsesFunctions = &intent, 11, nil
			data, _ := json.Marshal(legacy)
			if _, err := apps.ParseRecord(recordPath, data); err != nil {
				t.Fatal("old record without flag must remain readable", err)
			}
			legacy.Schema = 12
			data, _ = json.Marshal(legacy)
			if _, err := apps.ParseRecord(recordPath, data); err == nil {
				t.Fatal("new deploy record missing Functions expectation accepted")
			}
			for _, path := range []string{base, "/api/tasks"} {
				response := call(s, "GET", path, "", cookie, "", "")
				for _, private := range []string{"fixture-private-html", "fixture-private-code", "fixture-private-secret", "fixture-token", "fixture-upload-jwt"} {
					if bytes.Contains(response.Body.Bytes(), []byte(private)) {
						t.Fatal("private content leaked", path, private)
					}
				}
			}
		})
	}
}

func TestPagesFunctionsArchivePreviewRequiresAuthAndNeverContactsCloudflare(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("local preview contacted Cloudflare") }))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, content := range map[string]string{"dist/index.html": "fixture", "dist/_worker.js/index.js": "export default {}", "dist/_routes.json": `{"version":1,"include":["/*"],"exclude":[]}`} {
		part, _ := writer.Create(name)
		_, _ = io.WriteString(part, content)
	}
	_ = writer.Close()
	for _, auth := range []struct{ session, csrf bool }{{false, false}, {true, false}, {true, true}} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "pages.zip")
		_, _ = part.Write(archive.Bytes())
		_ = writer.Close()
		r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/apps/pages-artifact/preview?root=dist", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.Header.Set("Origin", "http://panel.test")
		if auth.session {
			r.AddCookie(cookie)
		}
		if auth.csrf {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		response := httptest.NewRecorder()
		s.ServeHTTP(response, r)
		want := 200
		if !auth.session {
			want = 401
		} else if !auth.csrf {
			want = 403
		}
		if response.Code != want {
			t.Fatal("unexpected preview authorization", response.Code)
		}
		if want == 200 {
			var artifact cloudflareapi.PagesArtifact
			if json.Unmarshal(response.Body.Bytes(), &artifact) != nil || cloudflareapi.ValidatePagesArtifact(artifact) != nil || len(artifact.Files) != 3 || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("compiled ZIP preview failed", response.Body)
			}
		}
	}
}
