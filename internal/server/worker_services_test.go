package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerServicesCreateEditDeleteAndReadOnlyRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx, account := context.Background(), strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/workers"
	statePath := apps.RecordPath("legacy", "workers", "caller")
	version, writes, mode := 0, 0, "success"
	source := "export default {}"
	bindings := []map[string]string{}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-service-token" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/workers/scripts") {
			t.Error("wrong scope or credential")
			w.WriteHeader(403)
			return
		}
		if r.Method == http.MethodPut {
			writes++
			raw, err := a.Store.Read(statePath, 64<<10)
			record, parseErr := apps.ParseRecord(statePath, raw)
			if err != nil || parseErr != nil || record.Schema != 13 || record.Status != "deploying" || a.Config().SchemaVersion != 32 {
				t.Error("write preceded durable schema-protected intent")
			}
			if version > 0 {
				if r.URL.Query().Get("bindings_inherit") != "strict" {
					t.Error("strict inheritance missing")
				}
				if _, err := a.Apps.ReadWorkerHistory("legacy", "caller", record.TaskID); err != nil {
					t.Error("write preceded snapshot", err)
				}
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
			var metadata struct {
				Bindings []map[string]string `json:"bindings"`
			}
			if json.NewDecoder(part).Decode(&metadata) != nil {
				t.Error("invalid metadata")
				return
			}
			old := map[string]map[string]string{}
			for _, item := range bindings {
				old[item["name"]] = item
			}
			bindings = nil
			for _, item := range metadata.Bindings {
				if item["type"] == "inherit" {
					item = old[item["name"]]
				}
				bindings = append(bindings, item)
			}
			part, err = reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(part)
			source = string(data)
			version++
			if mode == "lost" {
				w.WriteHeader(503)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Error("target Worker lifecycle or business endpoint mutated")
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			if mode == "denied" {
				w.WriteHeader(403)
				return
			}
			items := []map[string]any{{"id": "internal-api", "has_modules": true}, {"id": "internal-api-next", "has_modules": true}}
			if version > 0 {
				items = append(items, map[string]any{"id": "caller", "etag": fmt.Sprint(version), "has_modules": true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
		case strings.HasSuffix(r.URL.Path, "/settings"):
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
	if err := a.Apps.Configure(ctx, "legacy", account, "fixture-service-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	listURL := "/api/apps/accounts/legacy/worker-services"
	if response := call(s, http.MethodGet, listURL, "", nil, "", ""); response.Code != 401 {
		t.Fatal("unauthenticated discovery")
	}
	if response := call(s, http.MethodGet, listURL, "", cookie, csrf, ""); response.Code != 200 || strings.Contains(response.Body.String(), "fixture-service-token") || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unsafe service discovery", response.Body)
	}
	submit := func(url string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, url, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := map[string]any{"name": "caller", "confirmName": "caller", "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "API", Type: "service", Service: "internal-api", Entrypoint: "Api"}}}
	mode = "denied"
	if task := submit(base, create); task.State != "failed" || writes != 0 {
		t.Fatal("denied target reached upload")
	}
	keyBody, _ := json.Marshal(create)
	keyResponse := callWithKey(s, http.MethodPost, base, string(keyBody), cookie, csrf, "service-create-key")
	var keyedTask tasks.Task
	if keyResponse.Code != 202 || json.Unmarshal(keyResponse.Body.Bytes(), &keyedTask) != nil {
		t.Fatal("keyed creation rejected")
	}
	waitForTask(t, a.Tasks, keyedTask.ID)
	for _, changed := range []cloudflareapi.UploadBinding{
		{Name: "API", Type: "service", Service: "internal-api-next", Entrypoint: "Api"},
		{Name: "API", Type: "service", Service: "internal-api", Entrypoint: "Other"},
	} {
		create["bindings"] = []cloudflareapi.UploadBinding{changed}
		changedBody, _ := json.Marshal(create)
		if response := callWithKey(s, http.MethodPost, base, string(changedBody), cookie, csrf, "service-create-key"); response.Code != 409 {
			t.Fatalf("changed service reused task identity: %d", response.Code)
		}
	}
	create["bindings"] = []cloudflareapi.UploadBinding{{Name: "API", Type: "service", Service: "internal-api", Entrypoint: "Api"}}
	mode = "success"
	if task := submit(base, create); task.State != "succeeded" || writes != 1 {
		t.Fatal("service creation not verified", task)
	}
	data, _ := a.Store.Read(statePath, 64<<10)
	record, err := apps.ParseRecord(statePath, data)
	if err != nil || record.Intent.Bindings[0].Service != "internal-api" || record.Intent.Bindings[0].Entrypoint != "Api" {
		t.Fatal("service intent not preserved", err)
	}
	oldRecord := record
	oldRecord.Schema = 12
	oldData, _ := json.Marshal(oldRecord)
	if _, err := apps.ParseRecord(statePath, oldData); err == nil {
		t.Fatal("service intent accepted under old record schema")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.53.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("service backup rejected", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 31
	files["config.json"], _ = json.Marshal(cfg)
	packed, _ = backup.Pack(files, "v0.52.0")
	if _, err := a.ValidateBackup(packed); err == nil {
		t.Fatal("new service state accepted under old schema")
	}
	editor, err := a.Apps.ReadWorkerEditor(ctx, "legacy", "caller")
	if err != nil {
		t.Fatal(err)
	}
	if !editor.Worker.Bindings[0].ServiceEditable || editor.Worker.Bindings[0].Entrypoint != "Api" {
		t.Fatal("service editor missing")
	}
	request := apps.WorkerUpdateRequest{ConfirmName: "caller", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Services: []cloudflareapi.WorkerServiceChange{{Name: "API", Action: "set", Service: "missing"}}}}
	if task := submit(base+"/caller/update", request); task.State != "failed" || writes != 1 {
		t.Fatal("missing target bound")
	}
	request.Services[0].Service = "internal-api-next"
	mode = "lost"
	if task := submit(base+"/caller/update", request); task.State != "partial" || writes != 2 {
		t.Fatal("lost service response reported success", task)
	}
	if task := submit(base+"/caller/update", request); task.State != "failed" || writes != 2 {
		t.Fatal("unknown service write replayed")
	}
	mode = "success"
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "caller")
	if err != nil || snapshot.Record.Status != "ready" || writes != 2 || source != "export default {}" {
		t.Fatal("read-only service recovery", err)
	}
	editor, err = a.Apps.ReadWorkerEditor(ctx, "legacy", "caller")
	if err != nil {
		t.Fatal(err)
	}
	request.Revision, request.Fingerprint = editor.Revision, editor.Fingerprint
	request.Services = []cloudflareapi.WorkerServiceChange{{Name: "API", Action: "delete"}}
	if task := submit(base+"/caller/update", request); task.State != "succeeded" || writes != 3 || len(bindings) != 0 {
		t.Fatal("explicit unbind did not verify", task)
	}
}
