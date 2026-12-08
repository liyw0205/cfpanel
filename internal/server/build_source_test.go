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
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func buildReceiptFixture(provider, digest string) sourcebuild.Receipt {
	return sourcebuild.Receipt{BuildID: strings.Repeat("b", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("a", 64), Target: provider, Root: ".", Entry: "src/index.ts", Output: "dist", CompatibilityDate: "2026-01-01"}, Image: "sha256:" + strings.Repeat("a", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: digest, CreatedAt: time.Now().UTC(), Origin: &sourcebuild.Origin{Type: "github", Repository: "fixture/repo", Ref: "main", Commit: strings.Repeat("c", 40)}}
}

func TestGitHubSourceAPITasksAuthorizationAndBuildOrigin(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &sourceBuildFixture{target: "workers"}
	a.SourceBuild.Executor = fixture
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, _ := writer.Create("repo/src/index.ts")
	_, _ = io.WriteString(file, "export default {}")
	_ = writer.Close()
	reads := 0
	a.SourceBuild.HTTP.Transport = sourceTransport(func(r *http.Request) (*http.Response, error) {
		reads++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("Cloudflare credentials used for GitHub")
		}
		data := []byte(`{"full_name":"fixture/repo","default_branch":"main","private":false}`)
		if strings.Contains(r.URL.Path, "/commits/") {
			data = []byte(strings.Repeat("c", 40))
		}
		if r.URL.Host == "codeload.github.com" {
			data = archive.Bytes()
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	path, body := "/api/apps/source-build/github", `{"repository":"fixture/repo","ref":"main"}`
	if response := call(s, "POST", path, body, nil, "", "http://panel.test"); response.Code != 401 || reads != 0 {
		t.Fatal("unauthenticated GitHub import")
	}
	if response := call(s, "POST", path, body, cookie, "", "http://panel.test"); response.Code != 403 || reads != 0 {
		t.Fatal("missing CSRF GitHub import")
	}
	if response := call(s, "POST", path, `{"repository":"https://other.test/fixture/repo"}`, cookie, csrf, "http://panel.test"); response.Code != 400 || reads != 0 {
		t.Fatal("non-GitHub repository imported")
	}
	request := func(path, body string) tasks.Task {
		t.Helper()
		response := call(s, "POST", path, body, cookie, csrf, "http://panel.test")
		var task tasks.Task
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal(response.Code, response.Body)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	task := request(path, body)
	if task.Kind != "apps.source.github" || task.State != "succeeded" || task.Result["deployed"] != false || reads != 3 || fixture.calls != 0 {
		t.Fatal("import triggered build or deployment", task)
	}
	if _, err := a.Apps.ResolveBuild(task.ID); err == nil {
		t.Fatal("import task accepted as build")
	}
	encoded, _ := json.Marshal(task.Result["source"])
	var source sourcebuild.Source
	if json.Unmarshal(encoded, &source) != nil || source.Origin.Commit != strings.Repeat("c", 40) {
		t.Fatal("missing GitHub origin")
	}
	params := sourcebuild.Params{SourceID: source.ID, Target: "workers", Root: "repo", Entry: "src/index.ts", CompatibilityDate: "2026-01-01"}
	encoded, _ = json.Marshal(params)
	built := request("/api/apps/source-build/build", string(encoded))
	resolved, err := a.Apps.ResolveBuild(built.ID)
	if err != nil || resolved.Receipt.Origin == nil || *resolved.Receipt.Origin != *source.Origin || fixture.calls != 1 {
		t.Fatal("build lost trusted GitHub origin", resolved, err)
	}
	if _, err := a.Apps.Refresh(context.Background(), "legacy", "workers"); err == nil {
		t.Fatal("source import bound a cloud account")
	}
}

func TestBuildSourceDriftAndMissingCacheRejectBeforeCloudAccess(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		t.Error("invalid build association reached Cloudflare", r.URL)
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	buildID := strings.Repeat("b", 24)
	for _, mode := range []string{"drift", "missing", "wrong-build"} {
		a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
			if mode == "missing" {
				return sourcebuild.Result{}, sourcebuild.ErrMissing
			}
			receipt := buildReceiptFixture("workers", strings.Repeat("f", 64))
			if mode == "wrong-build" {
				receipt.BuildID = strings.Repeat("a", 24)
			}
			return sourcebuild.Result{Receipt: receipt}, nil
		}
		bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {}")
		for _, row := range []struct {
			path string
			body any
		}{
			{"/api/apps/accounts/legacy/workers", map[string]any{"name": "fixture", "confirmName": "fixture", "compatibilityDate": "2026-01-01", "bundle": bundle, "sourceBuildId": buildID}},
			{"/api/apps/accounts/legacy/workers/fixture/update", map[string]any{"confirmName": "fixture", "revision": 1, "fingerprint": strings.Repeat("a", 64), "bundle": bundle, "sourceBuildId": buildID}},
			{"/api/apps/accounts/legacy/pages/fixture/deploy", map[string]any{"confirmName": "fixture", "revision": 1, "fingerprint": strings.Repeat("a", 64), "branch": "main", "environment": "production", "artifact": cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, "sourceBuildId": buildID}},
		} {
			data, _ := json.Marshal(row.body)
			response := call(s, "POST", row.path, string(data), cookie, csrf, "http://panel.test")
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal(response.Code, response.Body)
			}
			task = waitForTask(t, a.Tasks, task.ID)
			if task.State != "failed" || !strings.Contains(task.Error, "构建来源") {
				t.Fatal(mode, row.path, task)
			}
		}
	}
	if reads != 0 {
		t.Fatal("untrusted source reached cloud")
	}
	if entries, err := os.ReadDir(a.Store.Path("applications")); err == nil && len(entries) != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid source persisted application", err)
	}
}

func TestCompleteBuildAssetsDriftRejectsCreateAndUpdateBeforeCloudAccess(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		t.Error("mismatched complete build reached cloud")
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {}")
	assets := cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "none", NotFoundHandling: "none"}}
	receipt := buildReceiptFixture("workers", sourcebuild.WorkerArtifactHash(cloudflareapi.WorkerBundleHash(bundle), &assets))
	receipt.Params.Assets = &sourcebuild.AssetsParams{Directory: "public", Binding: assets.Binding, Config: assets.Config}
	a.Apps.ResolveBuild = func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }
	for _, mode := range []string{"missing", "binding", "route", "content"} {
		data, _ := json.Marshal(assets)
		var changed *cloudflareapi.WorkerAssets
		_ = json.Unmarshal(data, &changed)
		switch mode {
		case "missing":
			changed = nil
		case "binding":
			changed.Binding = "OTHER"
		case "route":
			changed.Config.RunWorkerFirst = true
		case "content":
			changed.Artifact.Files[0].Content = []byte("changed")
		}
		for _, update := range []bool{false, true} {
			path := "/api/apps/accounts/legacy/workers"
			body := map[string]any{"name": "fixture", "confirmName": "fixture", "compatibilityDate": "2026-01-01", "bundle": bundle, "sourceBuildId": receipt.BuildID, "assets": changed}
			if update {
				path += "/fixture/update"
				body = map[string]any{"confirmName": "fixture", "revision": 1, "fingerprint": strings.Repeat("a", 64), "bundle": bundle, "sourceBuildId": receipt.BuildID, "assets": changed}
			}
			data, _ := json.Marshal(body)
			response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal(response.Code, response.Body)
			}
			task = waitForTask(t, a.Tasks, task.ID)
			if task.State != "failed" || !strings.Contains(task.Error, "构建来源") {
				t.Fatal(mode, update, task)
			}
		}
	}
	if reads != 0 {
		t.Fatal("invalid source reached cloud")
	}
}
