package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesOperationsPersistenceRecoveryAndRollback(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	account, name := strings.Repeat("a", 32), "fixture"
	remote := "/accounts/" + account + "/pages/projects"
	base := "/api/apps/accounts/legacy/pages/" + name
	file := apps.RecordPath("legacy", "pages", name)
	var mu sync.Mutex
	mode, source, projectID := "active", "github", "project-1"
	canonical, latest, sequence, writes, lists := "current", "current", 0, 0, 0
	unavailable := false
	deployment := func(id, branch, status, hash string) cloudflareapi.PagesDeployment {
		d := cloudflareapi.PagesDeployment{ID: id, Environment: "preview", LatestStage: cloudflareapi.PagesStage{Name: "deploy", Status: status}}
		if branch == "main" {
			d.Environment = "production"
		}
		d.Trigger.Metadata.Branch, d.Trigger.Metadata.CommitHash = branch, hash
		return d
	}
	deployments := map[string]cloudflareapi.PagesDeployment{
		"current": deployment("current", "main", "success", strings.Repeat("a", 40)),
		"older":   deployment("older", "main", "success", strings.Repeat("b", 40)),
		"failed":  deployment("failed", "feature", "failure", strings.Repeat("c", 40)),
	}
	configs := map[string]any{"production": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "must-not-leak"}}}, "preview": map[string]any{"env_vars": map[string]any{"VALUE": map[string]string{"type": "plain_text", "value": "preview-kept"}}}}
	project := func() map[string]any {
		return map[string]any{"id": projectID, "name": name, "production_branch": "main", "source": map[string]any{"type": source}, "uses_functions": true, "deployment_configs": configs, "build_config": map[string]string{"build_command": "npm run build"}, "canonical_deployment": deployments[canonical], "latest_deployment": deployments[latest]}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer shared-pages-token" {
			t.Error("effective token not used")
		}
		var result any
		if r.Method == "GET" {
			switch {
			case r.URL.Path == remote:
				lists++
				result = []any{project()}
			case r.URL.Path == remote+"/"+name:
				if unavailable {
					w.WriteHeader(503)
					return
				}
				result = project()
			case strings.HasPrefix(r.URL.Path, remote+"/"+name+"/deployments/"):
				id := strings.TrimPrefix(r.URL.Path, remote+"/"+name+"/deployments/")
				item, ok := deployments[id]
				if !ok {
					w.WriteHeader(404)
					return
				}
				result = item
			default:
				t.Error("unexpected read", r.URL.Path)
				w.WriteHeader(400)
				return
			}
		} else if r.Method == "POST" {
			writes++
			data, _ := a.Store.Read(file, 64<<10)
			record, err := apps.ParseRecord(file, data)
			if err != nil || record.Schema != 15 || record.Pages.Kind != "operation" || !record.Pages.Submitted || record.Status != "deploying" || a.Config().SchemaVersion != 19 {
				t.Error("operation sent without durable intent", err)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				return
			}
			var d cloudflareapi.PagesDeployment
			if strings.HasSuffix(r.URL.Path, "/rollback") {
				d = deployments[record.Pages.TargetDeploymentID]
				if mode != "unapplied" {
					canonical = d.ID
				}
			} else {
				sequence++
				d = deployment("new-"+string(rune('a'+sequence)), record.Pages.Branch, "active", strings.Repeat("d", 40))
				d.LatestStage.Name = "build"
				if record.Pages.Action == "trigger" {
					if r.ParseMultipartForm(4096) != nil || r.FormValue("branch") != record.Pages.Branch || len(r.MultipartForm.Value) != 1 {
						t.Error("trigger body changed unrelated settings")
					}
				} else if record.Pages.Action == "retry" {
					d.Trigger = deployments[record.Pages.TargetDeploymentID].Trigger
				}
				if mode == "failed" {
					d.LatestStage.Status = "failure"
				}
				deployments[d.ID], latest = d, d.ID
			}
			if mode == "lost" || mode == "unapplied" {
				w.WriteHeader(500)
				return
			}
			if mode == "accepted-unreadable" {
				unavailable = true
			}
			result = d
		} else {
			t.Error("unexpected mutation", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", account, "shared-pages-token", "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	refresh := func() apps.PagesSnapshot {
		t.Helper()
		value, err := a.Apps.RefreshPages(ctx, "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	initial := refresh()
	if _, err := a.Apps.AdoptPages(ctx, "legacy", name, initial.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	requestBody := func(action, branch, target string) apps.PagesOperationRequest {
		t.Helper()
		current := refresh()
		value := apps.PagesOperationRequest{ConfirmName: name, Fingerprint: current.Project.Fingerprint, Revision: current.Record.Revision, Action: action, Branch: branch, Environment: "preview", TargetDeploymentID: target}
		if branch == "main" {
			value.Environment = "production"
		}
		if target != "" {
			value.CommitHash = deployments[target].Trigger.Metadata.CommitHash
		}
		return value
	}
	submit := func(body apps.PagesOperationRequest) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", base+"/operation", string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatal(response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	accept := func() {
		t.Helper()
		current := refresh()
		if _, err := a.Apps.AdoptPages(ctx, "legacy", name, current.Project.Fingerprint, true, current.Record.Revision); err != nil {
			t.Fatal(err)
		}
	}
	input := requestBody("trigger", "feature", "")
	hook := a.Apps.BeforePagesOperation
	a.Apps.BeforePagesOperation = func() error { return errors.New("fixture persistence failure") }
	if task := submit(input); task.State != "failed" || writes != 0 {
		t.Fatal("persistence failure wrote upstream", task)
	}
	a.Apps.BeforePagesOperation = hook
	if task := submit(input); task.State != "succeeded" || task.Result["deploymentSubmitted"] != true || task.Result["deploymentVerified"] != false {
		t.Fatal("active deployment misreported", task)
	}
	current := refresh()
	if current.Record.Status != "deploying" || current.Record.Pages.DeploymentID == "" {
		t.Fatal("missing confirmed ID")
	}
	count, revision := writes, current.Record.Revision
	if task := submit(requestBody("trigger", "feature", "")); task.State != "failed" || writes != count {
		t.Fatal("pending operation replayed", task)
	}
	if err := a.Apps.ForgetPages(ctx, "legacy", name, current.Record.Revision); !errors.Is(err, apps.ErrPagesPending) {
		t.Fatal("forget bypassed ongoing build", err)
	}
	if refresh().Record.Revision != revision {
		t.Fatal("active read unnecessarily rewrote record")
	}
	d := deployments[current.Record.Pages.DeploymentID]
	d.LatestStage = cloudflareapi.PagesStage{Name: "deploy", Status: "success"}
	deployments[d.ID] = d
	if refresh().Record.Status != "ready" {
		t.Fatal("preview completion not verified")
	}
	if task := submit(requestBody("trigger", "main", "")); task.State != "succeeded" || task.Result["deploymentVerified"] != false {
		t.Fatal("production accepted incorrectly", task)
	}
	current = refresh()
	d = deployments[current.Record.Pages.DeploymentID]
	d.LatestStage = cloudflareapi.PagesStage{Name: "deploy", Status: "success"}
	deployments[d.ID] = d
	if refresh().Record.Status != "deploying" {
		t.Fatal("production success without canonical identity")
	}
	canonical = d.ID
	if refresh().Record.Status != "ready" {
		t.Fatal("production alias not verified")
	}
	mode = "failed"
	if task := submit(requestBody("retry", "feature", "failed")); task.State != "failed" || refresh().Record.Status != "failed" {
		t.Fatal("failed rebuild reported success", task)
	}
	mode = "accepted-unreadable"
	if task := submit(requestBody("retry", "feature", "failed")); task.State != "partial" {
		t.Fatal("unreadable accepted ID not protected", task)
	}
	unavailable, mode = false, "active"
	if current = refresh(); current.Record.Status != "deploying" || current.Record.Pages.DeploymentID == "" {
		t.Fatal("known ID recovery failed")
	}
	d = deployments[current.Record.Pages.DeploymentID]
	d.LatestStage = cloudflareapi.PagesStage{Name: "deploy", Status: "canceled"}
	deployments[d.ID] = d
	if refresh().Record.Status != "failed" {
		t.Fatal("cancelled remote build counted as successful")
	}
	mode = "lost"
	if task := submit(requestBody("trigger", "feature", "")); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatal("lost response not protected", task)
	}
	count, beforeLists := writes, lists
	if current = refresh(); current.Record.Status != "unknown" || current.Record.Pages.DeploymentID != "" || lists != beforeLists {
		t.Fatal("missing ID guessed from remote history")
	}
	if task := submit(requestBody("retry", "feature", "failed")); task.State != "failed" || writes != count {
		t.Fatal("unknown bypassed", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := backup.Pack(files, "v0.29.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, archive); err != nil || writes != count {
		t.Fatal("restore replayed cloud operation", err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	var cfg map[string]any
	_ = json.Unmarshal(files["config.json"], &cfg)
	cfg["schemaVersion"] = 18
	files["config.json"], _ = json.Marshal(cfg)
	oldArchive, _ := backup.Pack(files, "v0.28.0")
	if _, err := a.ValidateBackup(oldArchive); err == nil {
		t.Fatal("record15 admitted into config18")
	}
	mode = "active"
	accept()
	if writes != count {
		t.Fatal("acceptance replayed cloud operation")
	}
	mode = "lost"
	if task := submit(requestBody("rollback", "main", "older")); task.State != "succeeded" || task.Result["deploymentVerified"] != true || canonical != "older" {
		t.Fatal("observable rollback not recovered", task)
	}
	mode = "unapplied"
	if task := submit(requestBody("rollback", "main", "current")); task.State != "partial" {
		t.Fatal("unapplied rollback not protected", task)
	}
	count = writes
	if refresh().Record.Status != "unknown" || writes != count {
		t.Fatal("rollback replayed on read")
	}
	mode = "active"
	accept()
	count = writes
	if task := submit(requestBody("rollback", "main", "older")); task.State != "failed" || writes != count {
		t.Fatal("current production rollback accepted", task)
	}
	if task := submit(requestBody("rollback", "feature", "failed")); task.State != "failed" || writes != count {
		t.Fatal("failed preview accepted for production rollback", task)
	}
	input = requestBody("trigger", "feature", "")
	a.Apps.BeforePagesOperation = func() error {
		mu.Lock()
		latest = "failed"
		mu.Unlock()
		return hook()
	}
	if task := submit(input); task.State != "failed" || writes != count {
		t.Fatal("post-persistence drift reached upstream", task)
	}
	a.Apps.BeforePagesOperation = hook
	mode = "reject"
	if task := submit(requestBody("trigger", "feature", "")); task.State != "failed" || refresh().Record.Status != "failed" {
		t.Fatal("definite rejection kept unresolved", task)
	}
	mode = "active"
	accept()
	source = "direct_upload"
	count = writes
	if task := submit(requestBody("retry", "feature", "failed")); task.State != "failed" || writes != count {
		t.Fatal("Direct Upload rebuilt as Git", task)
	}
	if task := submit(requestBody("rollback", "main", "current")); task.State != "succeeded" || task.Result["deploymentVerified"] != true {
		t.Fatal("Direct Upload production rollback unsupported", task)
	}
	if configs["preview"].(map[string]any)["env_vars"].(map[string]any)["VALUE"].(map[string]string)["value"] != "preview-kept" {
		t.Fatal("operation rewrote project configuration")
	}
	projectID = "replacement"
	if _, err := a.Apps.RefreshPages(ctx, "legacy", name); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("replacement project trusted", err)
	}
}
