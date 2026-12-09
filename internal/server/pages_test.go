package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesCreationDeploymentRecoveryAndBackup(t *testing.T) {
	for _, scenario := range []struct {
		linked, services bool
	}{{false, false}, {true, false}, {true, true}} {
		t.Run(fmt.Sprintf("source-linked=%t/services=%t", scenario.linked, scenario.services), func(t *testing.T) {
			pagesLifecycle(t, scenario.linked, scenario.services)
		})
	}
}

func TestPagesSourceResourcesDeploymentAndBackup(t *testing.T) { pagesLifecycle(t, true, false, true) }

func TestPagesSourceVariablesDeploymentAndBackup(t *testing.T) {
	pagesLifecycle(t, true, false, false, true)
}

func pagesLifecycle(t *testing.T, linked, services bool, resourceSource ...bool) {
	resources := len(resourceSource) > 0 && resourceSource[0]
	variables := len(resourceSource) > 1 && resourceSource[1]
	a, s, cookie, csrf := testServer(t)
	accountID, name := strings.Repeat("a", 32), "fixture"
	base := "/api/apps/accounts/legacy/pages/" + name
	remoteBase := "/accounts/" + accountID + "/pages/projects"
	recordPath := apps.RecordPath("legacy", "pages", name)
	var mu sync.Mutex
	exists, writes, deployWrites, buildReads := false, 0, 0, 0
	mode, effectiveToken, source := "success", "fixture-global-token", "direct_upload"
	var usesFunctions any = false
	unknownFunctions := false
	projectID, marker, commitHash, deployBranch := "project-fixture", "", "", ""
	remoteDeploymentID := ""
	var currentDeployment *cloudflareapi.PagesDeployment
	artifact := cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("private-static-code")}}}
	a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
		receipt := buildReceiptFixture("pages", cloudflareapi.PagesArtifactHash(artifact))
		if services {
			receipt.Params.Services = []sourcebuild.ServiceParams{{Name: "API", Service: "api", Entrypoint: "Api"}}
		}
		if resources {
			receipt.Params.Resources = []sourcebuild.ResourceParams{{Name: "CACHE", Type: "kv_namespace", Resource: strings.Repeat("b", 32)}}
		}
		result := sourcebuild.Result{Receipt: receipt, Artifact: &artifact}
		if variables {
			receipt.Params.Variables = []sourcebuild.VariableInfo{{Name: "TEXT", Type: "plain_text", ValueSHA256: cloudflareapi.WorkerVariableHash("plain_text", "private-source-variable")}}
			result.Receipt, result.Variables = receipt, []sourcebuild.Variable{{Name: "TEXT", Type: "plain_text", Value: "private-source-variable"}}
		}
		return result, nil
	}
	project := func() map[string]any {
		result := map[string]any{"id": projectID, "name": name, "created_on": "2026-01-01T00:00:00Z", "production_branch": "main", "domains": []string{"fixture.pages.dev"}, "source": nil, "uses_functions": usesFunctions, "deployment_configs": map[string]any{
			"production": map[string]any{"compatibility_date": "2026-01-01", "env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "must-not-leak-secret"}}, "kv_namespaces": map[string]any{"KV": map[string]string{"namespace_id": "persistent-data"}}},
			"preview":    map[string]any{"compatibility_date": "2025-01-01", "env_vars": map[string]any{"PREVIEW": map[string]string{"type": "plain_text", "value": "must-not-leak-preview"}}},
		}}
		if source != "direct_upload" {
			result["source"] = map[string]string{"type": source}
		}
		if unknownFunctions {
			result["uses_functions"] = nil
			result["canonical_deployment"] = map[string]any{"id": "existing-deployment", "uses_functions": nil}
		}
		if remoteDeploymentID != "" {
			result["latest_deployment"] = map[string]any{"id": remoteDeploymentID, "uses_functions": false}
		}
		return result
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		wantToken := effectiveToken
		if strings.HasPrefix(r.URL.Path, "/pages/assets/") {
			wantToken = "fixture-pages-jwt"
		}
		if r.Header.Get("Authorization") != "Bearer "+wantToken {
			t.Error("wrong effective token", r.URL.Path)
		}
		var result any = map[string]any{}
		switch {
		case r.URL.Path == remoteBase && r.Method == http.MethodGet:
			if exists {
				result = []any{project()}
			} else {
				result = []any{}
			}
		case r.URL.Path == remoteBase && r.Method == http.MethodPost:
			writes++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if err != nil || parseErr != nil || record.Status != "deploying" || record.Pages == nil || !record.Pages.Submitted || a.Config().SchemaVersion != 12 {
				t.Errorf("mutation preceded durable intent/schema: %+v %v %v", record, err, parseErr)
			}
			if exists {
				t.Error("duplicate create")
			}
			var input struct {
				Name   string `json:"name"`
				Branch string `json:"production_branch"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			if input.Name != name || input.Branch != "main" {
				t.Error("wrong create input")
			}
			exists = true
			result = project()
		case r.URL.Path == remoteBase+"/"+name && r.Method == http.MethodGet:
			if !exists {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			result = project()
		case r.URL.Path == remoteBase+"/"+name+"/upload-token":
			result = map[string]string{"jwt": "fixture-pages-jwt"}
		case r.URL.Path == "/pages/assets/check-missing":
			var input struct {
				Hashes []string `json:"hashes"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			result = input.Hashes
		case r.URL.Path == "/pages/assets/upload", r.URL.Path == "/pages/assets/upsert-hashes":
			if mode == "drift" {
				remoteDeploymentID = "external-deployment"
			}
		case r.URL.Path == remoteBase+"/"+name+"/deployments" && r.Method == http.MethodPost:
			deployWrites++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if err != nil || parseErr != nil || record.Status != "deploying" || !record.Pages.Submitted {
				t.Error("deployment preceded persisted intent")
			}
			schema, configSchema := 17, 26
			if services {
				schema, configSchema = 18, 42
			}
			if resources {
				schema, configSchema = 19, 44
			}
			if variables {
				schema, configSchema = 20, 45
			}
			if linked && (record.BuildSource == nil || record.BuildSource.TaskID != record.TaskID || record.BuildSource.Environment != record.Pages.Environment || record.Schema != schema || a.Config().SchemaVersion != configSchema) {
				t.Error("Pages source not recorded before cloud write")
			}
			if services && (record.BuildSource == nil || len(record.BuildSource.Receipt.Params.Services) != 1 || record.BuildSource.Receipt.Params.Services[0].Entrypoint != "Api") {
				t.Error("Pages source service defaults missing before deployment")
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			marker, commitHash, deployBranch = r.FormValue("commit_message"), r.FormValue("commit_hash"), r.FormValue("branch")
			var manifest map[string]string
			_ = json.Unmarshal([]byte(r.FormValue("manifest")), &manifest)
			if len(manifest) != 1 || manifest["/index.html"] == "" || r.FormValue("deployment_configs") != "" {
				t.Error("bad manifest or overwrote configuration")
			}
			deployment := cloudflareapi.PagesDeployment{ID: "deployment-fixture", Environment: "preview", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), URL: "https://deployment.fixture.pages.dev", LatestStage: cloudflareapi.PagesStage{Name: "deploy", Status: "success"}}
			usesFunctions := false
			deployment.UsesFunctions = &usesFunctions
			if deployBranch == "main" {
				deployment.Environment = "production"
			}
			deployment.Trigger.Metadata.CommitMessage, deployment.Trigger.Metadata.CommitHash, deployment.Trigger.Metadata.Branch = marker, commitHash, deployBranch
			currentDeployment = &deployment
			if mode == "unknown" {
				w.WriteHeader(500)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"must-not-leak-secret"}]}`))
				return
			}
			result = deployment
		case r.URL.Path == remoteBase+"/"+name+"/deployments" && r.Method == http.MethodGet:
			if currentDeployment == nil {
				result = []any{}
			} else {
				result = []any{*currentDeployment}
			}
		case r.URL.Path == remoteBase+"/"+name+"/deployments/deployment-fixture":
			if currentDeployment == nil {
				t.Error("missing deployment")
				w.WriteHeader(404)
				return
			}
			copy := *currentDeployment
			if mode == "build" && buildReads == 0 {
				copy.LatestStage = cloudflareapi.PagesStage{Name: "build", Status: "success"}
				buildReads++
			}
			if mode == "failed" {
				copy.LatestStage = cloudflareapi.PagesStage{Name: "deploy", Status: "failure"}
			}
			result = copy
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, effectiveToken, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	request := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	task := request("/api/apps/accounts/legacy/pages", map[string]any{"name": name, "confirmName": name, "productionBranch": "main"})
	if task.State != "succeeded" {
		t.Fatalf("create: %+v", task)
	}
	if writes != 1 || a.Config().SchemaVersion != 12 {
		t.Fatal("create/schema not delivered")
	}
	snapshot, err := a.Apps.CachedPages("legacy", name)
	if err != nil || snapshot.Project == nil || snapshot.Record == nil || snapshot.Record.Status != "ready" {
		t.Fatalf("cache %+v %v", snapshot, err)
	}
	if err := a.Apps.CheckAccountUnused("legacy"); !errors.Is(err, apps.ErrAccountInUse) {
		t.Fatal("Pages account deletion not blocked", err)
	}
	deployBody := func(snapshot apps.PagesSnapshot, branch string) map[string]any {
		environment := "preview"
		if branch == "main" {
			environment = "production"
		}
		body := map[string]any{"confirmName": name, "fingerprint": snapshot.Project.Fingerprint, "revision": snapshot.Record.Revision, "branch": branch, "environment": environment, "artifact": artifact}
		if linked {
			body["sourceBuildId"] = strings.Repeat("b", 24)
		}
		return body
	}
	usesFunctions = true
	unsafe, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil || !unsafe.Project.HasFunctions {
		t.Fatalf("Pages Functions state not surfaced: %+v %v", unsafe, err)
	}
	count := deployWrites
	task = request(base+"/deploy", deployBody(unsafe, "preview"))
	if task.State != "failed" || deployWrites != count {
		t.Fatal("static artifacts overwrote a Pages Functions project")
	}
	usesFunctions = false
	unknownFunctions = true
	unsafe, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil || unsafe.Project.FunctionsKnown {
		t.Fatalf("unknown Pages Functions state not surfaced: %+v %v", unsafe, err)
	}
	count = deployWrites
	task = request(base+"/deploy", deployBody(unsafe, "preview"))
	if task.State != "failed" || deployWrites != count {
		t.Fatal("static artifacts deployed with unknown Pages Functions state")
	}
	unknownFunctions = false
	snapshot, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	mode = "build"
	task = request(base+"/deploy", deployBody(snapshot, "preview"))
	if task.State != "succeeded" || task.Result["deploymentVerified"] != true || buildReads != 1 {
		t.Fatalf("build stage incorrectly finished deployment: %+v", task)
	}
	snapshot, err = a.Apps.CachedPages("legacy", name)
	if err != nil || snapshot.Record.Pages.Environment != "preview" || snapshot.Record.Pages.DeploymentID == "" {
		t.Fatal("missing preview result", err)
	}
	mode = "unknown"
	task = request(base+"/deploy", deployBody(snapshot, "main"))
	if task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatalf("lost unknown result: %+v", task)
	}
	pending, _ := a.Apps.CachedPages("legacy", name)
	pending.Project = snapshot.Project
	if pending.Record.Status != "unknown" {
		t.Fatal("uncertainty not persisted")
	}
	count = deployWrites
	task = request(base+"/deploy", deployBody(pending, "main"))
	if task.State != "failed" || deployWrites != count {
		t.Fatal("uncertain deployment replayed")
	}
	a.Apps.Invalidate()
	snapshot, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil || snapshot.Record.Status != "ready" || snapshot.Record.Pages.Environment != "production" || deployWrites != count {
		t.Fatalf("read-only restart reconciliation: %+v %v", snapshot, err)
	}
	mode = "failed"
	task = request(base+"/deploy", deployBody(snapshot, "main"))
	if task.State != "failed" || task.Result["deploymentVerified"] == true {
		t.Fatalf("failed deploy treated as success: %+v", task)
	}
	snapshot, _ = a.Apps.CachedPages("legacy", name)
	if snapshot.Record.Status != "failed" {
		t.Fatal("failed deployment not saved")
	}
	mode = "success"
	// An application-only override does not replace the global credential.
	effectiveToken = "fixture-pages-override"
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, effectiveToken, "pages", 0, false); err != nil {
		t.Fatal(err)
	}
	snapshot, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	task = request(base+"/deploy", deployBody(snapshot, "preview"))
	if task.State != "succeeded" {
		t.Fatalf("override: %+v", task)
	}
	snapshot, _ = a.Apps.CachedPages("legacy", name)
	mode = "drift"
	count = deployWrites
	task = request(base+"/deploy", deployBody(snapshot, "preview"))
	if task.State != "failed" || deployWrites != count {
		t.Fatal("remote deployment changed during upload but panel still published", task)
	}
	snapshot, err = a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil || snapshot.Record.Status != "failed" {
		t.Fatalf("upload-only failure should remain retryable: %+v %v", snapshot, err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.22.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("Pages backup invalid", err)
	}
	if linked {
		cfg := a.Config()
		cfg.SchemaVersion = 25
		encoded, _ := json.Marshal(cfg)
		files["config.json"] = encoded
		old, _ := backup.Pack(files, "v0.39.0")
		if _, err := a.ValidateBackup(old); err == nil {
			t.Fatal("source backup accepted before schema 26")
		}
	}
	if services {
		cfg := a.Config()
		cfg.SchemaVersion = 41
		files["config.json"], _ = json.Marshal(cfg)
		old, _ := backup.Pack(files, "v0.63.0")
		if _, err := a.ValidateBackup(old); err == nil {
			t.Fatal("Pages source services accepted before schema 42")
		}
		snapshot, _ = a.Apps.CachedPages("legacy", name)
		oldRecord := *snapshot.Record
		oldRecord.Schema = 17
		encoded, _ := json.Marshal(oldRecord)
		if _, err := apps.ParseRecord(recordPath, encoded); err == nil {
			t.Fatal("old Pages record accepted service source")
		}
	}
	if resources {
		cfg := a.Config()
		cfg.SchemaVersion = 43
		files["config.json"], _ = json.Marshal(cfg)
		old, _ := backup.Pack(files, "v0.65.0")
		if _, err := a.ValidateBackup(old); err == nil {
			t.Fatal("resource source accepted before schema 44")
		}
		snapshot, _ = a.Apps.CachedPages("legacy", name)
		oldRecord := *snapshot.Record
		oldRecord.Schema = 18
		encoded, _ := json.Marshal(oldRecord)
		if _, err := apps.ParseRecord(recordPath, encoded); err == nil {
			t.Fatal("old Pages record accepted resource source")
		}
	}
	if variables {
		cfg := a.Config()
		cfg.SchemaVersion = 44
		files["config.json"], _ = json.Marshal(cfg)
		old, _ := backup.Pack(files, "v0.66.0")
		if _, err := a.ValidateBackup(old); err == nil {
			t.Fatal("variable source accepted before schema 45")
		}
		snapshot, _ = a.Apps.CachedPages("legacy", name)
		oldRecord := *snapshot.Record
		oldRecord.Schema = 19
		encoded, _ := json.Marshal(oldRecord)
		if _, err := apps.ParseRecord(recordPath, encoded); err == nil {
			t.Fatal("old Pages format accepted variable source")
		}
	}
	cfg := a.Config()
	cfg.SchemaVersion = 11
	old, _ := json.Marshal(cfg)
	files["config.json"] = old
	wrong, _ := backup.Pack(files, "v0.21.0")
	if _, err := a.ValidateBackup(wrong); err == nil {
		t.Fatal("Pages accepted without schema protection")
	}
	snapshot, _ = a.Apps.CachedPages("legacy", name)
	task = request(base+"/forget", map[string]any{"confirmName": name, "revision": snapshot.Record.Revision})
	if task.State != "succeeded" {
		t.Fatal("forget", task)
	}
	before := deployWrites + writes
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	if deployWrites+writes != before {
		t.Fatal("backup restore mutated Cloudflare")
	}
	snapshot, _ = a.Apps.CachedPages("legacy", name)
	if !snapshot.CacheMiss || snapshot.Record == nil {
		t.Fatal("backup restore lost record or retained old cache")
	}
	if linked && (snapshot.Record.BuildSource == nil || snapshot.Record.BuildSource.Receipt.Origin.Commit != strings.Repeat("c", 40)) {
		t.Fatal("source not restored with backup")
	}
	if resources && (snapshot.Record.Schema != 19 || a.Config().SchemaVersion != 44 || len(snapshot.Record.BuildSource.Receipt.Params.Resources) != 1 || snapshot.Record.BuildSource.Receipt.Params.Resources[0].Resource != strings.Repeat("b", 32)) {
		t.Fatal("Pages resource source defaults not restored")
	}
	if variables && (snapshot.Record.Schema != 20 || a.Config().SchemaVersion != 45 || len(snapshot.Record.BuildSource.Receipt.Params.Variables) != 1 || snapshot.Record.BuildSource.Receipt.Params.Variables[0].ValueSHA256 != cloudflareapi.WorkerVariableHash("plain_text", "private-source-variable")) {
		t.Fatal("Pages variable source summary not restored")
	}
	if services {
		defaults := snapshot.Record.BuildSource.Receipt.Params.Services
		if snapshot.Record.Schema != 18 || a.Config().SchemaVersion != 42 || len(defaults) != 1 || defaults[0].Name != "API" || defaults[0].Service != "api" || defaults[0].Entrypoint != "Api" {
			t.Fatal("Pages service source defaults not restored")
		}
	}
	for _, route := range []string{"/api/apps/accounts", "/api/cloudflare/accounts", "/api/tasks", base} {
		response := call(s, "GET", route, "", cookie, "", "")
		if response.Code != 200 {
			t.Fatalf("%s %d", route, response.Code)
		}
		for _, secret := range []string{"private-static-code", "private-source-variable", "must-not-leak-secret", "must-not-leak-preview", effectiveToken, "fixture-pages-jwt"} {
			if bytes.Contains(response.Body.Bytes(), []byte(secret)) {
				t.Fatal("leak", route, secret)
			}
		}
	}
	if exists != true {
		t.Fatal("forget removed remote project")
	}
}

func TestPagesReadOnlyAdoptionAndUploadGates(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID := strings.Repeat("b", 32)
	writes, identity := 0, "project-1"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes++
			t.Error("unexpected cloud write")
			w.WriteHeader(400)
			return
		}
		var result any = []any{}
		if strings.HasSuffix(r.URL.Path, "/fixture") {
			result = map[string]any{"id": identity, "name": "fixture", "production_branch": "main", "source": map[string]string{"type": "github"}, "uses_functions": false, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, "fixture-token", "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	record, err := a.Apps.AdoptPages(context.Background(), "legacy", "fixture", snapshot.Project.Fingerprint, false, 0)
	if err != nil || record.Revision != 1 || record.Provider != "pages" {
		t.Fatalf("adopt %+v %v", record, err)
	}
	base := "/api/apps/accounts/legacy/pages/fixture"
	request := map[string]any{"confirmName": "fixture", "fingerprint": snapshot.Project.Fingerprint, "revision": record.Revision, "branch": "main", "environment": "production", "artifact": cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}}
	data, _ := json.Marshal(request)
	response := call(s, "POST", base+"/deploy", string(data), nil, "", "")
	if response.Code != 401 {
		t.Fatal("unauthorized deployment accepted")
	}
	response = call(s, "POST", base+"/deploy", string(data), cookie, "", "http://panel.test")
	if response.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	response = call(s, "POST", base+"/deploy", string(data), cookie, csrf, "http://panel.test")
	if response.Code != 202 {
		t.Fatalf("task request %d %s", response.Code, response.Body)
	}
	var task tasks.Task
	_ = json.Unmarshal(response.Body.Bytes(), &task)
	task = waitForTask(t, a.Tasks, task.ID)
	if task.State != "failed" || writes != 0 {
		t.Fatalf("Git project upload gate %+v", task)
	}
	identity = "replacement-project"
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", "fixture", snapshot.Project.Fingerprint, true, record.Revision); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("stale identity adopted", err)
	}
}

func TestPagesCreatePersistsIntentAndDoesNotClaimUnknownResult(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, name := strings.Repeat("c", 32), "uncertain"
	remoteBase := "/accounts/" + accountID + "/pages/projects"
	base := "/api/apps/accounts/legacy/pages"
	writes, exists := 0, false
	project := map[string]any{"id": "created-project", "name": name, "production_branch": "main", "uses_functions": false, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch {
		case r.URL.Path == remoteBase && r.Method == "GET":
			result = []any{}
			if exists {
				result = []any{project}
			}
		case r.URL.Path == remoteBase && r.Method == "POST":
			writes++
			exists = true
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"success":false}`))
			return
		case r.URL.Path == remoteBase+"/"+name && r.Method == "GET":
			result = project
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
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
	create := func() tasks.Task {
		t.Helper()
		response := call(s, "POST", base, `{"name":"uncertain","confirmName":"uncertain","productionBranch":"main"}`, cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("create request: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	hook := a.Apps.BeforePagesWrite
	a.Apps.BeforePagesWrite = func() error { return errors.New("fixture persistence failure") }
	if task := create(); task.State != "failed" || writes != 0 {
		t.Fatal("create proceeded without durable intent", task)
	}
	a.Apps.BeforePagesWrite = hook
	if task := create(); task.State != "partial" || writes != 1 || task.Result["verifyRequired"] != true {
		t.Fatal("unknown create was not retained", task)
	}
	a.Apps.Invalidate()
	snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil || snapshot.Record == nil || snapshot.Record.Status != "unknown" || snapshot.Record.Pages.ProjectID != "" {
		t.Fatalf("unknown creation automatically claimed same-name project: %+v %v", snapshot, err)
	}
	if task := create(); task.State != "failed" || writes != 1 {
		t.Fatal("unknown creation replayed", task)
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, false, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesPending) {
		t.Fatal("adopt did not require acknowledgment", err)
	}
	record, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, true, snapshot.Record.Revision)
	if err != nil || record.Status != "ready" || record.Pages.ProjectID != "created-project" || writes != 1 {
		t.Fatalf("explicit read-only adoption: %+v %v", record, err)
	}
}
