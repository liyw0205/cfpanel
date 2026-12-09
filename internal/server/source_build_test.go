package server

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type sourceBuildFixture struct {
	target, mode string
	calls        int
	secret, logs string
	received     bool
	assets       *cloudflareapi.WorkerAssets
}

func (f *sourceBuildFixture) Status(context.Context) sourcebuild.ExecutorStatus {
	return sourcebuild.ExecutorStatus{Ready: f.mode != "unavailable", Image: "sha256:" + strings.Repeat("a", 64), Wrangler: sourcebuild.WranglerVersion}
}
func (f *sourceBuildFixture) Build(ctx context.Context, id, image string, data []byte, phase func(string) error) ([]byte, string, error) {
	f.calls++
	if f.secret != "" {
		reader := tar.NewReader(bytes.NewReader(data))
		for {
			header, err := reader.Next()
			if err != nil {
				break
			}
			if header.Name == "request.json" {
				var request struct {
					Secrets []sourcebuild.Secret `json:"secrets"`
				}
				content, _ := io.ReadAll(reader)
				_ = json.Unmarshal(content, &request)
				f.received = len(request.Secrets) == 1 && request.Secrets[0].Name == "NPM_TOKEN" && request.Secrets[0].Value == f.secret
			}
		}
	}
	if err := phase("building_source_container"); err != nil {
		return nil, "", err
	}
	if f.mode == "failed" {
		return nil, "compiler fixture failed " + f.logs, errors.New("fixture compile failure " + f.secret)
	}
	if f.mode == "cancel" {
		<-ctx.Done()
		return nil, f.logs, ctx.Err()
	}
	var value any
	if f.target == "workers" {
		bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {fetch(){return new Response('compiled')}}")
		if f.mode == "leak" {
			bundle = cloudflareapi.SingleWorkerBundle("index.js", "export default {key:'"+f.secret+"'}")
		}
		value = sourcebuild.Result{Bundle: &bundle, Assets: f.assets}
	} else {
		artifact := cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("<h1>compiled</h1>")}, {Name: "_worker.js/index.js", Content: []byte("export default {fetch(){return new Response('functions')}}")}, {Name: "_routes.json", Content: []byte(`{"version":1,"include":["/*"],"exclude":[]}`)}}}
		if f.mode == "leak" {
			artifact.Files[0].Content = []byte(f.secret)
		}
		value = sourcebuild.Result{Artifact: &artifact}
	}
	if f.mode == "invalid" {
		value = sourcebuild.Result{}
	}
	result, _ := json.Marshal(value)
	return result, "fixture compile log " + f.logs, nil
}

func TestSourceBuildCompleteAssetsAndSecretLeakRejection(t *testing.T) {
	for _, mode := range []string{"success", "missing", "settings", "asset-leak"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			secret := "fixture-private-build-asset-secret"
			settings := sourcebuild.AssetsParams{Directory: "public", Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
			assets := &cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("private-assets-fixture")}}}, Binding: settings.Binding, Config: settings.Config}
			if mode == "settings" {
				assets.Config.RunWorkerFirst = true
			}
			if mode == "asset-leak" {
				assets.Artifact.Files[0].Content = []byte(secret)
			}
			if mode == "missing" {
				assets = nil
			}
			fixture := &sourceBuildFixture{target: "workers", assets: assets, secret: secret, logs: secret}
			a.SourceBuild.Executor = fixture
			var archive bytes.Buffer
			writer := zip.NewWriter(&archive)
			file, _ := writer.Create("index.ts")
			_, _ = io.WriteString(file, "export default {}")
			_ = writer.Close()
			source, err := a.SourceBuild.Import(archive.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			body := sourcebuild.BuildRequest{Params: sourcebuild.Params{SourceID: source.ID, Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", Assets: &settings}, Secrets: []sourcebuild.Secret{{Name: "NPM_TOKEN", Value: secret}}}
			data, _ := json.Marshal(body)
			response := call(s, "POST", "/api/apps/source-build/build", string(data), cookie, csrf, "http://panel.test")
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal(response.Code, response.Body)
			}
			task = waitForTask(t, a.Tasks, task.ID)
			if !fixture.received || fixture.calls != 1 || mode == "success" && task.State != "succeeded" || mode != "success" && task.State != "failed" {
				t.Fatal(task)
			}
			result, err := a.SourceBuild.Result(task.ID)
			if mode != "success" {
				if err == nil || task.Result["artifactReady"] == true {
					t.Fatal("partial artifact cached")
				}
				return
			}
			if err != nil || result.Assets == nil || result.Receipt.ArtifactSHA256 != sourcebuild.WorkerArtifactHash(cloudflareapi.WorkerBundleHash(*result.Bundle), result.Assets) {
				t.Fatal("complete result missing", err)
			}
			logged, _ := a.Store.Read("tasks/"+task.ID+".json", 1<<20)
			if bytes.Contains(logged, []byte(secret)) || bytes.Contains(logged, assets.Artifact.Files[0].Content) {
				t.Fatal("secret or artifact entered task log")
			}
			result.Assets.Artifact.Files[0].Content = []byte("tampered")
			if err := a.Store.WriteJSON("source-build/results/"+task.ID+"/result.json", result); err != nil {
				t.Fatal(err)
			}
			if _, err := a.SourceBuild.Result(task.ID); err == nil {
				t.Fatal("tampered cache accepted")
			}
		})
	}
}

func TestSourceBuildSecretsNeverEnterTasksCacheOrBackup(t *testing.T) {
	for _, target := range []string{"workers", "pages"} {
		for _, mode := range []string{"success", "failed", "cancel", "leak"} {
			t.Run(target+"/"+mode, func(t *testing.T) {
				a, s, cookie, csrf := testServer(t)
				secret := "isolated-build-secret-1234"
				fixture := &sourceBuildFixture{target: target, mode: mode, secret: secret, logs: "compiler: " + secret + " done"}
				defer a.Tasks.Close()
				a.SourceBuild.Executor = fixture
				var zipData bytes.Buffer
				writer := zip.NewWriter(&zipData)
				file, _ := writer.Create("index.ts")
				_, _ = io.WriteString(file, "export default {}")
				_ = writer.Close()
				source, err := a.SourceBuild.Import(zipData.Bytes())
				if err != nil {
					t.Fatal(err)
				}
				body := sourcebuild.BuildRequest{Params: sourcebuild.Params{SourceID: source.ID, Target: target, Root: ".", Entry: "index.ts", Output: "dist", CompatibilityDate: "2026-01-01"}, Secrets: []sourcebuild.Secret{{Name: "NPM_TOKEN", Value: secret}}}
				data, _ := json.Marshal(body)
				response := call(s, "POST", "/api/apps/source-build/build", string(data), cookie, csrf, "http://panel.test")
				if response.Code != 202 || strings.Contains(response.Body.String(), secret) {
					t.Fatal(response.Code, response.Body)
				}
				var task tasks.Task
				_ = json.Unmarshal(response.Body.Bytes(), &task)
				if mode == "cancel" {
					for range 200 {
						current, _ := a.Tasks.Get(task.ID)
						if current.Phase == "building_source_container" {
							break
						}
						time.Sleep(5 * time.Millisecond)
					}
					if err := a.Tasks.Cancel(task.ID); err != nil {
						t.Fatal(err)
					}
				}
				task = waitForTask(t, a.Tasks, task.ID)
				if !fixture.received {
					t.Fatal("executor did not receive task-only secrets")
				}
				if mode == "success" && task.State != "succeeded" || mode == "cancel" && task.State != "cancelled" || mode != "success" && mode != "cancel" && task.State != "failed" {
					t.Fatal("unexpected terminal state", task)
				}
				if !strings.Contains(task.Result["buildLog"].(string), "[redacted]") {
					t.Fatal("known secret was not redacted", task)
				}
				response = call(s, "GET", "/api/tasks/"+task.ID, "", cookie, csrf, "")
				if strings.Contains(response.Body.String(), secret) {
					t.Fatal("secret returned in task")
				}
				result, err := a.SourceBuild.Result(task.ID)
				if mode == "success" && err != nil || mode != "success" && err == nil {
					t.Fatal("invalid artifact cache state", result, err)
				}
				files, err := backup.Collect(a.Store)
				if err != nil {
					t.Fatal(err)
				}
				for name, content := range files {
					if strings.Contains(string(content), secret) || strings.HasPrefix(name, "source-build/") {
						t.Fatal("secret/source cache backed up", name)
					}
				}
				err = filepath.WalkDir(a.Store.Dir, func(path string, entry os.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if !entry.IsDir() {
						content, err := os.ReadFile(path)
						if err != nil {
							return err
						}
						if strings.Contains(string(content), secret) {
							t.Fatal("secret persisted", path)
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				a.Tasks.Close()
				reopened, err := tasks.Open(a.Store)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				current, _ := reopened.Get(task.ID)
				if current.State != task.State || fixture.calls != 1 {
					t.Fatal("task replayed after restart", current)
				}
			})
		}
	}
}

func TestSourceBuildRejectsInvalidSecretsBeforeTask(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &sourceBuildFixture{target: "workers"}
	a.SourceBuild.Executor = fixture
	for _, endpoint := range []string{"build", "inspect"} {
		response := call(s, "POST", "/api/apps/source-build/"+endpoint, `{"secrets":[{"name":"PATH","value":"private-fixture"}]}`, cookie, csrf, "http://panel.test")
		if response.Code != 400 || strings.Contains(response.Body.String(), "private-fixture") || fixture.calls != 0 {
			t.Fatal("invalid secret reached task/executor", response.Code, response.Body)
		}
	}
}
func TestSourceBuildAPIImportInspectBuildAndReadArtifact(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &sourceBuildFixture{target: "workers"}
	a.SourceBuild.Executor = fixture
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, content := range map[string]string{"repo/wrangler.toml": "main = 'src/index.ts'\ncompatibility_date = '2026-01-01'\n[vars]\nNAME = 'example'\n", "repo/src/index.ts": "export default {}"} {
		file, _ := writer.Create(name)
		_, _ = io.WriteString(file, content)
	}
	_ = writer.Close()
	var upload bytes.Buffer
	form := multipart.NewWriter(&upload)
	file, _ := form.CreateFormFile("file", "source.zip")
	_, _ = file.Write(archive.Bytes())
	_ = form.Close()
	request := httptest.NewRequest(http.MethodPost, "http://panel.test/api/apps/source-build/import", &upload)
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set("Origin", "http://panel.test")
	request.Header.Set("X-CSRF-Token", csrf)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	var source sourcebuild.Source
	if json.Unmarshal(response.Body.Bytes(), &source) != nil || source.Files != 2 {
		t.Fatal("source not imported")
	}
	params := sourcebuild.Params{SourceID: source.ID, Target: "workers", Root: "repo", Config: "wrangler.toml"}
	data, _ := json.Marshal(params)
	response = call(s, "POST", "/api/apps/source-build/inspect", string(data), cookie, csrf, "http://panel.test")
	var inspection sourcebuild.Inspection
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &inspection) != nil || inspection.Params.Entry != "src/index.ts" || len(inspection.Review) != 0 || fixture.calls != 0 || len(inspection.Variables) != 1 || inspection.Variables[0].Name != "NAME" || inspection.Variables[0].Value != "example" || len(inspection.Params.Variables) != 1 || inspection.Params.Variables[0].ValueSHA256 != cloudflareapi.WorkerVariableHash("plain_text", "example") {
		t.Fatal("inspection ran source or lost source variables", response.Body)
	}
	params = inspection.Params
	for _, target := range []string{"workers", "pages"} {
		fixture.target, params.Target = target, target
		params.Output = "dist"
		data, _ = json.Marshal(params)
		response = call(s, "POST", "/api/apps/source-build/build", string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatal(response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		task = waitForTask(t, a.Tasks, task.ID)
		if task.State != "succeeded" || task.Kind != "apps.source.build" || task.Result["artifactReady"] != true || task.Result["deployed"] != false {
			t.Fatal("build did not complete without deployment", task)
		}
		response = call(s, "GET", "/api/apps/source-build/results/"+task.ID, "", cookie, csrf, "http://panel.test")
		var result sourcebuild.Result
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Receipt.Params.SourceID != source.ID || result.Receipt.ArtifactSHA256 == "" || target == "workers" && result.Bundle == nil || target == "pages" && result.Artifact == nil {
			t.Fatal("validated artifact unavailable", response.Body)
		}
		resolved, err := a.Apps.ResolveBuild(task.ID)
		if err != nil || resolved.Receipt.ArtifactSHA256 != result.Receipt.ArtifactSHA256 || resolved.Receipt.Origin == nil || resolved.Receipt.Origin.Type != "zip" {
			t.Fatal("successful build cannot be associated", resolved, err)
		}
		if err := a.Store.Remove("source-build/results/" + task.ID + "/result.json"); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Apps.ResolveBuild(task.ID); err == nil {
			t.Fatal("missing artifact associated")
		}
	}
	for _, mode := range []string{"invalid", "failed", "unavailable"} {
		fixture.mode = mode
		data, _ = json.Marshal(params)
		response = call(s, "POST", "/api/apps/source-build/build", string(data), cookie, csrf, "http://panel.test")
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		task = waitForTask(t, a.Tasks, task.ID)
		if task.State != "failed" || task.Result["artifactReady"] == true {
			t.Fatal("failed build was marked ready", task)
		}
		if _, err := a.Apps.ResolveBuild(task.ID); err == nil {
			t.Fatal("failed build associated")
		}
		response = call(s, "GET", "/api/apps/source-build/results/"+task.ID, "", cookie, csrf, "http://panel.test")
		if response.Code != 404 {
			t.Fatal("failed artifact downloadable", response.Code)
		}
	}
	if a.Cloudflare.Status().CertificatePresent {
		t.Fatal("build changed authorization")
	}
	if entries, err := os.ReadDir(a.Store.Path("applications")); err == nil && len(entries) != 0 {
		t.Fatal("source build created application record")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	for name := range files {
		if strings.HasPrefix(name, "source-build/") {
			t.Fatal("source cache included in config backup")
		}
	}
}

func TestSourceBuildRequiresPanelAuthAndCSRF(t *testing.T) {
	_, s, cookie, _ := testServer(t)
	for _, endpoint := range []string{"/api/apps/source-build/status", "/api/apps/source-build/results/" + strings.Repeat("a", 24)} {
		if response := call(s, "GET", endpoint, "", nil, "", ""); response.Code != 401 {
			t.Fatal("unauthenticated access", response.Code)
		}
	}
	for _, endpoint := range []string{"import", "inspect", "build"} {
		if response := call(s, "POST", "/api/apps/source-build/"+endpoint, "{}", cookie, "", "http://panel.test"); response.Code != 403 {
			t.Fatal("missing CSRF accepted", endpoint, response.Code)
		}
	}
}
