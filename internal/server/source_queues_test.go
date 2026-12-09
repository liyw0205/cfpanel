package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestSourceQueuesInspectBuildAndRecentResult(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &sourceBuildFixture{target: "workers"}
	a.SourceBuild.Executor = fixture
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for name, content := range map[string]string{"index.ts": "export default {}", "wrangler.jsonc": `{"main":"index.ts","compatibility_date":"2026-01-01","queues":{"producers":[{"binding":"JOBS","queue":"jobs"}]},"env":{"staging":{"queues":{"producers":[{"binding":"JOBS","queue":"staging-jobs"}]}},"empty":{}}}`} {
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
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &inspected) != nil || len(inspected.Params.Queues) != 1 || inspected.Params.Queues[0].QueueName != "staging-jobs" || len(inspected.Review) != 0 || fixture.calls != 0 {
		t.Fatal("queue inspection incomplete", response.Body)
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
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Receipt.Params.Queues) != 1 || result.Receipt.Params.Queues[0].QueueName != "staging-jobs" || result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
		t.Fatal("queue defaults missing from recent result", response.Body)
	}
	p = inspected.Params
	p.Target = "pages"
	p.Output = "dist"
	body, _ = json.Marshal(p)
	response = call(s, "POST", "/api/apps/source-build/build", string(body), cookie, csrf, "http://panel.test")
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
		t.Fatal(response.Code)
	}
	task = waitForTask(t, a.Tasks, task.ID)
	if task.State != "failed" || fixture.calls != 1 || a.Config().SchemaVersion >= 38 {
		t.Fatal("Pages queue reached executor or build changed deployment schema", task)
	}
}
