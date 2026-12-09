package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerBundleLifecycleVerifiesAllModulesAndRecoversReadOnly(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprint("source-linked=", linked), func(t *testing.T) { workerBundleLifecycle(t, linked, false, false) })
	}
}

func TestWorkerBundleSourceConsumersPersistWithoutTriggerWrites(t *testing.T) {
	workerBundleLifecycle(t, true, true, false)
}

func TestWorkerBundleSourceProducerDelayPersistsWithoutQueueWrites(t *testing.T) {
	workerBundleLifecycle(t, true, false, true)
}

func TestWorkerBundleSourceResourcesPersistWithoutResourceWrites(t *testing.T) {
	workerBundleLifecycle(t, true, false, false, true)
}

func workerBundleLifecycle(t *testing.T, linked, consumers, delayed bool, resourceSource ...bool) {
	resources := len(resourceSource) > 0 && resourceSource[0]
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID := strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/workers"
	recordPath := apps.RecordPath("legacy", "workers", "bundle-fixture")
	bundle := cloudflareapi.WorkerBundle{MainModule: "src/main.mjs", Modules: []cloudflareapi.WorkerModule{
		{Name: "src/main.mjs", Type: "esm", Content: []byte("import message from './helper.mjs'; export default { fetch() { return new Response(message) } }")},
		{Name: "src/helper.mjs", Type: "esm", Content: []byte("export default 'bundle-private-source'")},
		{Name: "data/empty.txt", Type: "text", Content: []byte{}},
		{Name: "data/payload.bin", Type: "data", Content: []byte{0, 255, 128, 1}},
	}}
	a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
		receipt := buildReceiptFixture("workers", cloudflareapi.WorkerBundleHash(bundle))
		if consumers {
			receipt.Params.QueueConsumers = []sourcebuild.QueueConsumerParams{{QueueName: "jobs", Settings: cloudflareapi.QueueConsumerSettings{ConcurrencyAutomatic: true}}}
		}
		if delayed {
			zero := 0
			receipt.Params.Queues = []sourcebuild.QueueParams{{Name: "JOBS", QueueName: "jobs", DeliveryDelay: &zero}}
		}
		if resources {
			receipt.Params.Resources = []sourcebuild.ResourceParams{{Name: "CACHE", Type: "kv_namespace", Resource: strings.Repeat("b", 32)}}
		}
		return sourcebuild.Result{Receipt: receipt, Bundle: &bundle}, nil
	}
	kinds := map[string]string{"esm": "application/javascript+module", "text": "text/plain", "data": "application/octet-stream"}
	var remote cloudflareapi.WorkerBundle
	version, mutations := 0, 0
	mode := "success"
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bundle-fixture-token" {
			t.Error("wrong effective application credential")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut {
			mutations++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			expectedConfigSchema := 7
			expectedRecordSchema := 4
			if record.Update != nil {
				expectedConfigSchema = 11
			}
			if linked {
				expectedConfigSchema, expectedRecordSchema = 26, 11
				if consumers {
					expectedConfigSchema, expectedRecordSchema = 41, 20
				}
				if delayed {
					expectedConfigSchema, expectedRecordSchema = 43, 21
				}
				if resources {
					expectedConfigSchema, expectedRecordSchema = 44, 22
				}
				if record.BuildSource == nil || record.BuildSource.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(bundle) || record.BuildSource.TaskID != record.TaskID {
					t.Error("source not recorded before cloud write")
				}
			}
			if err != nil || parseErr != nil || record.Schema != expectedRecordSchema || record.Status != "deploying" || a.Config().SchemaVersion != expectedConfigSchema {
				t.Error("bundle write preceded durable intent/schema protection")
			}
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, err := reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			var meta struct {
				Main string `json:"main_module"`
			}
			if err := json.NewDecoder(part).Decode(&meta); err != nil {
				t.Error(err)
				return
			}
			remote = cloudflareapi.WorkerBundle{MainModule: meta.Main}
			for {
				part, err = reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				kind := ""
				for key, value := range kinds {
					if value == part.Header.Get("Content-Type") {
						kind = key
					}
				}
				content, err := io.ReadAll(part)
				if err != nil {
					t.Error(err)
					return
				}
				remote.Modules = append(remote.Modules, cloudflareapi.WorkerModule{Name: part.FormName(), Type: kind, Content: content})
			}
			version++
			if mode == "helper-drift" {
				remote.Modules[1].Content = []byte("export default 'drift'")
			}
			if mode == "lost-response" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s", r.Method)
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			items := []map[string]any{}
			if version > 0 {
				items = append(items, map[string]any{"id": "bundle-fixture", "has_modules": true, "etag": fmt.Sprint(version)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
		case strings.HasSuffix(r.URL.Path, "/settings"):
			_, _ = io.WriteString(w, `{"success":true,"result":{"compatibility_date":"2026-01-01","bindings":[]}}`)
		case strings.HasSuffix(r.URL.Path, "/versions"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
		case strings.HasSuffix(r.URL.Path, "/content/v2"):
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for _, module := range remote.Modules {
				header := make(textproto.MIMEHeader)
				header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": module.Name, "filename": module.Name}))
				header.Set("Content-Type", kinds[module.Type])
				part, _ := writer.CreatePart(header)
				_, _ = part.Write(module.Content)
			}
			_ = writer.Close()
			w.Header().Set("Content-Type", writer.FormDataContentType())
			w.Header().Set("cf-entrypoint", remote.MainModule)
			_, _ = w.Write(body.Bytes())
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, "bundle-fixture-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	submit := func(target string, body any) tasks.Task {
		t.Helper()
		encoded, _ := json.Marshal(body)
		response := call(s, http.MethodPost, target, string(encoded), cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		task = waitForTask(t, a.Tasks, task.ID)
		data, err := a.Store.Read("tasks/"+task.ID+".json", 1<<20)
		if err != nil || bytes.Contains(data, bundle.Modules[1].Content) || bytes.Contains(data, []byte(base64.StdEncoding.EncodeToString(bundle.Modules[1].Content))) {
			t.Fatal("source/bundle leaked to persistent task")
		}
		return task
	}
	create := map[string]any{"name": "bundle-fixture", "confirmName": "bundle-fixture", "compatibilityDate": "2026-01-01", "bundle": bundle}
	if linked {
		create["sourceBuildId"] = strings.Repeat("b", 24)
	}
	if resources {
		hook := a.Apps.BeforeBuildResources
		a.Apps.BeforeBuildResources = func() error { return fmt.Errorf("fixture source schema failure") }
		if task := submit(base, create); task.State != "failed" || mutations != 0 {
			t.Fatal("source schema failure reached cloud write", task)
		}
		a.Apps.BeforeBuildResources = hook
	}
	mode = "helper-drift"
	if task := submit(base, create); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatalf("auxiliary drift was reported as deployed: %+v", task)
	}
	if task := submit(base, create); task.State != "failed" || mutations != 1 {
		t.Fatal("unverified creation was replayed")
	}
	remote.Modules[1].Content = bundle.Modules[1].Content
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "bundle-fixture")
	if err != nil || snapshot.Record.Status != "ready" || mutations != 1 {
		t.Fatalf("read-only creation recovery: %+v %v", snapshot.Record, err)
	}
	editor := func() apps.WorkerEditor {
		t.Helper()
		response := call(s, http.MethodGet, base+"/bundle-fixture/edit", "", cookie, csrf, "")
		if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("editor: %d %s", response.Code, response.Body)
		}
		var state apps.WorkerEditor
		if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	state := editor()
	if state.BundleSHA256 != cloudflareapi.WorkerBundleHash(bundle) {
		t.Fatal("editor lost module bytes or paths")
	}
	request := apps.WorkerUpdateRequest{ConfirmName: "bundle-fixture", Revision: state.Revision, Fingerprint: state.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bundle: &bundle}}
	if linked {
		request.SourceBuildID = strings.Repeat("b", 24)
	}
	remote.Modules[1].Content = []byte("export default 'changed outside panel'")
	if task := submit(base+"/bundle-fixture/update", request); task.State != "failed" || mutations != 1 {
		t.Fatal("auxiliary drift was invisible to preflight")
	}
	remote.Modules[1].Content = bundle.Modules[1].Content
	mode = "success"
	bundle.MainModule, bundle.Modules[0].Name = "src/renamed.mjs", "src/renamed.mjs"
	bundle.Modules = bundle.Modules[:3]
	if task := submit(base+"/bundle-fixture/update", request); task.State != "succeeded" || mutations != 2 {
		t.Fatalf("complete bundle replacement: %+v", task)
	}
	if cloudflareapi.WorkerBundleHash(remote) != cloudflareapi.WorkerBundleHash(bundle) {
		t.Fatal("entry rename or module removal was lost")
	}
	for _, scenario := range []string{"helper-drift", "lost-response"} {
		mode = scenario
		state = editor()
		request.Revision, request.Fingerprint = state.Revision, state.Fingerprint
		if task := submit(base+"/bundle-fixture/update", request); task.State != "partial" {
			t.Fatalf("unverified update completed: %+v", task)
		}
		before := mutations
		if task := submit(base+"/bundle-fixture/update", request); task.State != "failed" || mutations != before {
			t.Fatal("uncertain update was replayed")
		}
		files, err := backup.Collect(a.Store)
		if err != nil {
			t.Fatal(err)
		}
		packed, err := backup.Pack(files, "v0.17.0")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.RestoreBackup(ctx, packed); err != nil {
			t.Fatal(err)
		}
		data, err := a.Store.Read(recordPath, 64<<10)
		record, parseErr := apps.ParseRecord(recordPath, data)
		if err != nil || parseErr != nil || record.Status != "unknown" || record.Update.BundleSHA256 != cloudflareapi.WorkerBundleHash(bundle) {
			t.Fatal("backup lost pending artifact identity")
		}
		if consumers && (record.Schema != 20 || len(record.BuildSource.Receipt.Params.QueueConsumers) != 1 || !record.BuildSource.Receipt.Params.QueueConsumers[0].Settings.ConcurrencyAutomatic) {
			t.Fatal("backup lost consumer source metadata")
		}
		if delayed && (record.Schema != 21 || len(record.BuildSource.Receipt.Params.Queues) != 1 || record.BuildSource.Receipt.Params.Queues[0].DeliveryDelay == nil || *record.BuildSource.Receipt.Params.Queues[0].DeliveryDelay != 0) {
			t.Fatal("backup lost producer delay source metadata")
		}
		if resources && (record.Schema != 22 || len(record.BuildSource.Receipt.Params.Resources) != 1 || record.BuildSource.Receipt.Params.Resources[0].Resource != strings.Repeat("b", 32)) {
			t.Fatal("backup lost resource source metadata")
		}
		cfg := a.Config()
		if resources {
			cfg.SchemaVersion = 43
		} else if consumers {
			cfg.SchemaVersion = 40
		} else if delayed {
			cfg.SchemaVersion = 42
		} else {
			cfg.SchemaVersion = 6
		}
		files["config.json"], _ = json.Marshal(cfg)
		incompatible, _ := backup.Pack(files, "v0.16.0")
		if _, err := a.ValidateBackup(incompatible); err == nil {
			t.Fatal("bundle record accepted without schema 7")
		}
		if scenario == "helper-drift" {
			snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", "bundle-fixture")
			if err != nil || snapshot.Record.Status != "unknown" {
				t.Fatal("auxiliary mismatch verified during refresh")
			}
			remote.Modules[1].Content = bundle.Modules[1].Content
		}
		snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", "bundle-fixture")
		if err != nil || snapshot.Record.Status != "ready" || mutations != before {
			t.Fatal("bundle update did not recover read-only")
		}
	}
}

func TestWorkerArchivePreviewRequiresSessionAndCSRFWithoutCloudWrite(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("archive preview contacted Cloudflare")
		w.WriteHeader(500)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	part, _ := writer.Create("src/main.js")
	_, _ = io.WriteString(part, "export default {}")
	_ = writer.Close()
	upload := func(auth bool, token string, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "worker.zip")
		_, _ = part.Write(data)
		_ = writer.Close()
		r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/apps/worker-bundle/preview", &body)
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
	if response := upload(false, "", archive.Bytes()); response.Code != 401 {
		t.Fatalf("missing session: %d", response.Code)
	}
	if response := upload(true, "", archive.Bytes()); response.Code != 403 {
		t.Fatalf("missing CSRF: %d", response.Code)
	}
	if response := upload(true, csrf, []byte("not a ZIP")); response.Code != 422 {
		t.Fatalf("malformed ZIP: %d", response.Code)
	}
	response := upload(true, csrf, archive.Bytes())
	var bundle cloudflareapi.WorkerBundle
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &bundle) != nil || bundle.MainModule != "src/main.js" || cloudflareapi.ValidateWorkerBundle(bundle) != nil {
		t.Fatalf("archive preview: %d %s", response.Code, response.Body)
	}
}
