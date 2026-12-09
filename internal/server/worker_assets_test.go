package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerAssetsZIPPreviewRequiresSessionAndCSRF(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("preview contacted Cloudflare")
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	archive := func(name string) []byte {
		var data bytes.Buffer
		writer := zip.NewWriter(&data)
		part, _ := writer.Create("dist/" + name)
		_, _ = io.WriteString(part, "fixture")
		_ = writer.Close()
		return data.Bytes()
	}
	upload := func(auth bool, token string, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "assets.zip")
		_, _ = part.Write(data)
		_ = writer.Close()
		r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/apps/worker-assets/preview?root=dist", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.Header.Set("Origin", "http://panel.test")
		r.Header.Set("X-CSRF-Token", token)
		if auth {
			r.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		s.ServeHTTP(response, r)
		return response
	}
	if response := upload(false, "", archive("index.html")); response.Code != 401 {
		t.Fatal("missing session accepted")
	}
	if response := upload(true, "", archive("index.html")); response.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	for _, data := range [][]byte{[]byte("invalid ZIP"), archive("_worker.js"), archive("_headers"), archive(".env")} {
		if response := upload(true, csrf, data); response.Code != 400 {
			t.Fatal("unsafe archive accepted", response.Code)
		}
	}
	response := upload(true, csrf, archive("index.html"))
	var artifact cloudflareapi.PagesArtifact
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &artifact) != nil || len(artifact.Files) != 1 || artifact.Files[0].Name != "index.html" {
		t.Fatalf("preview: %d %s", response.Code, response.Body)
	}
}

func TestWorkerAssetsCreationUpdateAndBackupRecovery(t *testing.T) {
	for _, built := range []bool{false, true} {
		for _, services := range []bool{false, true} {
			t.Run(fmt.Sprint("source-build-", built, "-services-", services), func(t *testing.T) { testWorkerAssetsCreationUpdateAndBackupRecovery(t, built, services) })
		}
	}
}

func testWorkerAssetsCreationUpdateAndBackupRecovery(t *testing.T, built, services bool) {
	a, s, cookie, csrf := testServer(t)
	expectedRecordSchema, expectedConfigSchema := 8, 21
	if built {
		expectedRecordSchema, expectedConfigSchema = 12, 27
	}
	if services {
		expectedRecordSchema, expectedConfigSchema = 13, 32
	}
	if built && services {
		expectedRecordSchema, expectedConfigSchema = 14, 33
	}
	ctx := context.Background()
	accountID := strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/workers"
	name, token := "assets-worker", "global-assets-fixture-token"
	recordPath := apps.RecordPath("legacy", "workers", name)
	assets := cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("private-assets-fixture-content")}}}, Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
	source := "export default { fetch(request, env) { return env.ASSETS.fetch(request) } }"
	version, mutations, sessions, uploads, failedReads := 0, 0, 0, 0, 0
	mode := "success"
	var bindings []map[string]string
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("escaped selected account")
			w.WriteHeader(404)
			return
		}
		if strings.Contains(r.URL.Path, "/workers/assets/upload") {
			uploads++
			if r.Header.Get("Authorization") != "Bearer private-assets-upload-jwt" || r.Method != http.MethodPost || r.URL.Query().Get("base64") != "true" {
				t.Error("upload did not use session credential")
			}
			if mode == "upload-fail" {
				w.WriteHeader(503)
				return
			}
			if mode == "drift" {
				version++
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{"jwt":"private-assets-completion-jwt"}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong effective Worker token")
			w.WriteHeader(403)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/assets-upload-session") {
			sessions++
			var input struct {
				Manifest map[string]struct {
					Hash string `json:"hash"`
				} `json:"manifest"`
			}
			if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Manifest) != 1 || input.Manifest["/index.html"].Hash == "" {
				t.Error("invalid manifest")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"jwt": "private-assets-upload-jwt", "buckets": [][]string{{input.Manifest["/index.html"].Hash}}}})
			return
		}
		if r.Method == http.MethodPut {
			mutations++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if err != nil || parseErr != nil || record.Schema != expectedRecordSchema || record.Status != "deploying" || a.Config().SchemaVersion != expectedConfigSchema || strings.Contains(string(data), "private-assets") {
				t.Error("script deployment preceded protected summary intent", err, parseErr)
			}
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, _ := reader.NextPart()
			var metadata struct {
				Bindings   []map[string]string `json:"bindings"`
				KeepAssets bool                `json:"keep_assets"`
				Assets     *struct {
					JWT    string                           `json:"jwt"`
					Config cloudflareapi.WorkerAssetsConfig `json:"config"`
				} `json:"assets"`
			}
			if json.NewDecoder(part).Decode(&metadata) != nil {
				t.Error("invalid metadata")
				return
			}
			if metadata.Assets == nil {
				if !metadata.KeepAssets {
					t.Error("code-only update lost assets")
				}
			} else if metadata.KeepAssets || metadata.Assets.JWT != "private-assets-completion-jwt" || metadata.Assets.Config != assets.Config {
				t.Error("incorrect asset association")
			}
			old := map[string]map[string]string{}
			for _, binding := range bindings {
				old[binding["name"]] = binding
			}
			bindings = nil
			for _, binding := range metadata.Bindings {
				if binding["type"] == "inherit" {
					binding = old[binding["name"]]
				}
				bindings = append(bindings, binding)
			}
			part, _ = reader.NextPart()
			body, _ := io.ReadAll(part)
			source = string(body)
			version++
			if mode == "lost-response" {
				w.WriteHeader(503)
				return
			}
			if mode == "readback-fail" {
				failedReads = 1
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s %s", r.Method, r.URL)
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			items := []map[string]any{}
			if services {
				items = append(items, map[string]any{"id": "internal-api", "has_modules": true})
			}
			if version > 0 {
				items = append(items, map[string]any{"id": name, "has_modules": true, "has_assets": true, "etag": fmt.Sprintf("etag-%d", version)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
		case strings.HasSuffix(r.URL.Path, "/settings"):
			if failedReads > 0 {
				failedReads--
				w.WriteHeader(503)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"compatibility_date": "2026-01-01", "bindings": bindings}})
		case strings.HasSuffix(r.URL.Path, "/versions"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
		default:
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("cf-entrypoint", "index.js")
			_, _ = io.WriteString(w, source)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	submit := func(target string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, target, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := map[string]any{"name": name, "confirmName": name, "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "MODE", Type: "plain_text", Value: "production"}}, "assets": assets}
	if services {
		create["bindings"] = append(create["bindings"].([]cloudflareapi.UploadBinding), cloudflareapi.UploadBinding{Name: "API", Type: "service", Service: "internal-api"})
	}
	if built {
		bundle := cloudflareapi.SingleWorkerBundle("index.js", source)
		receipt := buildReceiptFixture("workers", sourcebuild.WorkerArtifactHash(cloudflareapi.WorkerBundleHash(bundle), &assets))
		receipt.Params.Assets = &sourcebuild.AssetsParams{Directory: "public", Binding: assets.Binding, Config: assets.Config}
		if services {
			receipt.Params.Services = []sourcebuild.ServiceParams{{Name: "API", Service: "internal-api"}}
		}
		a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
			return sourcebuild.Result{Receipt: receipt, Bundle: &bundle, Assets: &assets}, nil
		}
		delete(create, "source")
		create["bundle"], create["sourceBuildId"] = bundle, receipt.BuildID
	}
	mode = "upload-fail"
	if task := submit(base, create); task.State != "failed" || mutations != 0 {
		t.Fatal("failed asset upload deployed script", task)
	}
	if _, err := a.Store.Stat(recordPath); err == nil {
		t.Fatal("preflight asset failure left pending script intent")
	}
	mode = "success"
	if task := submit(base, create); task.State != "succeeded" || task.Result["assetsAccepted"] != true || mutations != 1 {
		t.Fatal("create assets", task)
	}
	request := func() apps.WorkerUpdateRequest {
		t.Helper()
		editor, err := a.Apps.ReadWorkerEditor(ctx, "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		return apps.WorkerUpdateRequest{ConfirmName: name, Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Assets: &assets}}
	}
	assets.Config.NotFoundHandling = "single-page-application"
	assets.Artifact.Files[0].Content = []byte("private-assets-fixture-updated")
	update := request()
	if built {
		bundle := cloudflareapi.SingleWorkerBundle("index.js", source)
		receipt := buildReceiptFixture("workers", sourcebuild.WorkerArtifactHash(cloudflareapi.WorkerBundleHash(bundle), &assets))
		receipt.Params.Assets = &sourcebuild.AssetsParams{Directory: "public", Binding: assets.Binding, Config: assets.Config}
		if services {
			receipt.Params.Services = []sourcebuild.ServiceParams{{Name: "API", Service: "internal-api"}}
		}
		a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
			return sourcebuild.Result{Receipt: receipt, Bundle: &bundle, Assets: &assets}, nil
		}
		update.Bundle, update.SourceBuildID = &bundle, receipt.BuildID
	}
	if task := submit(base+"/"+name+"/update", update); task.State != "succeeded" || mutations != 2 {
		t.Fatal("asset-only update", task)
	}
	codeOnly := request()
	codeOnly.Assets = nil
	codeOnly.Bindings = []cloudflareapi.WorkerBindingChange{{Name: "MODE", Action: "set", Type: "plain_text", Value: "new"}}
	before := sessions
	if task := submit(base+"/"+name+"/update", codeOnly); task.State != "succeeded" || mutations != 3 || sessions != before {
		t.Fatal("unnecessary upload or lost assets", task)
	}
	mode = "readback-fail"
	if task := submit(base+"/"+name+"/update", request()); task.State != "partial" || task.Result["verifyRequired"] != true || mutations != 4 {
		t.Fatal("missing readback reported success", task)
	}
	if snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", name); err != nil || snapshot.Record.Status != "ready" || mutations != 4 {
		t.Fatal("accepted upload did not recover read-only", err)
	}
	mode = "lost-response"
	pending := request()
	if task := submit(base+"/"+name+"/update", pending); task.State != "partial" || mutations != 5 {
		t.Fatal("lost response", task)
	}
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", name)
	if err != nil || snapshot.Record.Status != "unknown" || snapshot.Record.Update.UploadAccepted {
		t.Fatal("has_assets incorrectly proved a lost upload", err)
	}
	before = sessions
	if task := submit(base+"/"+name+"/update", pending); task.State != "failed" || mutations != 5 || sessions != before {
		t.Fatal("unknown script operation replayed", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.31.0")
	if err != nil || a.RestoreBackup(ctx, packed) != nil || mutations != 5 {
		t.Fatal("restore failed or replayed deployment", err)
	}
	data, err := a.Store.Read(recordPath, 64<<10)
	record, parseErr := apps.ParseRecord(recordPath, data)
	if err != nil || parseErr != nil || record.Schema != expectedRecordSchema || record.Status != "unknown" || record.Update.Assets == nil || record.Update.Assets.Config != assets.Config || strings.Contains(string(data), "private-assets") {
		t.Fatal("restore lost asset intent or exposed content", err, parseErr)
	}
	cfg := a.Config()
	cfg.SchemaVersion = expectedConfigSchema - 1
	files["config.json"], _ = json.Marshal(cfg)
	incompatible, _ := backup.Pack(files, "v0.30.0")
	if _, err := a.ValidateBackup(incompatible); err == nil {
		t.Fatal("asset record accepted without schema21 protection")
	}
	snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.AdoptWorker(ctx, "legacy", name, snapshot.Worker.Fingerprint); err != nil {
		t.Fatal(err)
	}
	mode = "drift"
	if task := submit(base+"/"+name+"/update", request()); task.State != "failed" || mutations != 5 {
		t.Fatal("state changed during upload but script was overwritten", task)
	}
	if uploads < 5 || sessions < 5 {
		t.Fatal("asset protocol not exercised")
	}
}
