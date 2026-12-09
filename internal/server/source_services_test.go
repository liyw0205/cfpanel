package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestSourceServicesInspectBuildAndRecentResult(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &sourceBuildFixture{target: "workers"}
	a.SourceBuild.Executor = fixture
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for name, content := range map[string]string{"index.ts": "export default {}", "wrangler.jsonc": `{"main":"index.ts","compatibility_date":"2026-01-01","services":[{"binding":"API","service":"api"}],"env":{"staging":{"services":[{"binding":"API","service":"api-staging","entrypoint":"Api"}]},"empty":{}}}`} {
		f, _ := w.Create(name)
		_, _ = io.WriteString(f, content)
	}
	_ = w.Close()
	source, err := a.SourceBuild.Import(archive.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	p := sourcebuild.Params{SourceID: source.ID, Target: "workers", Root: ".", Config: "wrangler.jsonc", Environment: "staging"}
	body, _ := json.Marshal(p)
	response := call(s, "POST", "/api/apps/source-build/inspect", string(body), cookie, csrf, "http://panel.test")
	var inspected sourcebuild.Inspection
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &inspected) != nil || len(inspected.Params.Services) != 1 || inspected.Params.Services[0].Service != "api-staging" || len(inspected.Review) != 0 || fixture.calls != 0 {
		t.Fatal("service inspection incomplete", response.Body)
	}
	body, _ = json.Marshal(inspected.Params)
	response = call(s, "POST", "/api/apps/source-build/build", string(body), cookie, csrf, "http://panel.test")
	var task tasks.Task
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
		t.Fatal(response.Code, response.Body)
	}
	task = waitForTask(t, a.Tasks, task.ID)
	if task.State != "succeeded" || fixture.calls != 1 {
		t.Fatal(task)
	}
	response = call(s, "GET", "/api/apps/source-build/results/"+task.ID, "", cookie, csrf, "")
	var result sourcebuild.Result
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Receipt.Params.Services) != 1 || result.Receipt.Params.Services[0].Entrypoint != "Api" || result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
		t.Fatal("services missing from recent result", response.Body)
	}
	p = inspected.Params
	p.Target = "pages"
	p.Output = "dist"
	p.Services = []sourcebuild.ServiceParams{{Name: "FORGED", Service: "forged-worker"}}
	fixture.target = "pages"
	body, _ = json.Marshal(p)
	response = call(s, "POST", "/api/apps/source-build/build", string(body), cookie, csrf, "http://panel.test")
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
		t.Fatal(response.Code)
	}
	task = waitForTask(t, a.Tasks, task.ID)
	if task.State != "succeeded" || fixture.calls != 2 {
		t.Fatal("Pages service build failed", task)
	}
	response = call(s, "GET", "/api/apps/source-build/results/"+task.ID, "", cookie, csrf, "")
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Receipt.Params.Services) != 1 || result.Receipt.Params.Services[0].Service != "api-staging" || result.Artifact == nil || result.Receipt.ArtifactSHA256 != cloudflareapi.PagesArtifactHash(*result.Artifact) {
		t.Fatal("Pages services not derived from trusted source", response.Body)
	}
	if a.Config().SchemaVersion >= 33 {
		t.Fatal("source build mutated deployment configuration")
	}
	if strings.Contains(response.Body.String(), "Bearer") {
		t.Fatal("unexpected credential")
	}
}
