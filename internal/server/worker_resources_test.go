package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerResourceCreationUpdateAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID := strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/workers"
	recordPath := apps.RecordPath("legacy", "workers", "resource-worker")
	kv, kvNext := strings.Repeat("1", 32), strings.Repeat("2", 32)
	db := "11111111-2222-3333-4444-555555555555"
	token := "global-resource-token"
	version, mutations, resourceReads := 0, 0, 0
	expectedSchema, expectedConfigSchema := 5, 8
	mode := "success"
	var bindings []map[string]string
	source := "export default {}"
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong resource/application credential")
			w.WriteHeader(403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("resource escaped selected account")
			w.WriteHeader(404)
			return
		}
		if !strings.Contains(r.URL.Path, "/workers/scripts") {
			resourceReads++
			if r.Method != http.MethodGet {
				t.Error("resource content or lifecycle was modified")
				w.WriteHeader(405)
				return
			}
			if mode == "denied" {
				w.WriteHeader(403)
				return
			}
			var item map[string]string
			switch {
			case strings.Contains(r.URL.Path, "/storage/kv/namespaces"):
				id := path.Base(r.URL.Path)
				if id == "namespaces" {
					id = kv
				}
				item = map[string]string{"id": id, "title": "KV fixture"}
			case strings.Contains(r.URL.Path, "/d1/database/"):
				item = map[string]string{"uuid": path.Base(r.URL.Path), "name": "D1 fixture"}
			case strings.Contains(r.URL.Path, "/r2/buckets/"):
				item = map[string]string{"name": path.Base(r.URL.Path), "jurisdiction": r.Header.Get("cf-r2-jurisdiction")}
				if item["jurisdiction"] == "" {
					t.Error("lost selected R2 jurisdiction")
				}
			default:
				t.Errorf("unexpected resource endpoint: %s", r.URL)
				w.WriteHeader(404)
				return
			}
			var result any = item
			if r.URL.Query().Get("per_page") != "" {
				result = []map[string]string{item}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			return
		}
		if r.Method == http.MethodPut {
			mutations++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if record.Update != nil {
				expectedConfigSchema = 11
			}
			if err != nil || parseErr != nil || record.Schema != expectedSchema || record.Status != "deploying" || a.Config().SchemaVersion != expectedConfigSchema {
				t.Error("resource mutation preceded protected durable intent")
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
			if err := json.NewDecoder(part).Decode(&metadata); err != nil {
				t.Error(err)
				return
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
				if binding["type"] == "d1" {
					binding["id"] = binding["database_id"]
					delete(binding, "database_id")
				}
				if mode == "drift" && binding["type"] == "r2_bucket" {
					binding["jurisdiction"] = "eu"
				}
				bindings = append(bindings, binding)
			}
			part, err = reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			content, _ := io.ReadAll(part)
			source = string(content)
			version++
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Error("unexpected mutation")
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			items := []map[string]any{}
			if version > 0 {
				items = append(items, map[string]any{"id": "resource-worker", "has_modules": true, "etag": fmt.Sprint(version)})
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
	if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	for _, override := range []bool{false, true} {
		if override {
			token = "override-resource-token"
			if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, false); err != nil {
				t.Fatal(err)
			}
		}
		response := call(s, http.MethodGet, "/api/apps/accounts/legacy/resources?type=kv_namespace", "", cookie, csrf, "")
		if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), token) || !strings.Contains(response.Body.String(), kv) {
			t.Fatalf("resource list: %d %s", response.Code, response.Body)
		}
	}
	before := resourceReads
	if response := call(s, http.MethodGet, "/api/apps/accounts/legacy/resources?type=kv_namespace", "", nil, "", ""); response.Code != 401 || resourceReads != before {
		t.Fatal("unauthenticated discovery reached Cloudflare")
	}
	submit := func(target string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, target, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := map[string]any{"name": "resource-worker", "confirmName": "resource-worker", "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "KV", Type: "kv_namespace", Resource: kv}, {Name: "DB", Type: "d1", Resource: db}, {Name: "BUCKET", Type: "r2_bucket", Resource: "old-bucket", Jurisdiction: "eu"}, {Name: "KEY", Type: "secret_text", Value: "private-resource-secret"}}}
	mode = "denied"
	if task := submit(base, create); task.State != "failed" || mutations != 0 {
		t.Fatal("resource permission failure did not stop creation")
	}
	mode = "success"
	if task := submit(base, create); task.State != "succeeded" || mutations != 1 {
		t.Fatalf("create with resources: %+v", task)
	}
	response := call(s, http.MethodGet, base+"/resource-worker/edit", "", cookie, csrf, "")
	var editor apps.WorkerEditor
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &editor) != nil || strings.Contains(response.Body.String(), "private-resource-secret") {
		t.Fatal("editor exposed a secret or failed")
	}
	for _, binding := range editor.Worker.Bindings {
		if cloudflareapi.IsWorkerResource(binding.Type) && !binding.ResourceEditable {
			t.Fatal("supported resource not editable")
		}
	}
	request := apps.WorkerUpdateRequest{ConfirmName: "resource-worker", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Resources: []cloudflareapi.WorkerResourceChange{{Name: "KV", Type: "kv_namespace", Action: "set", Resource: kvNext}, {Name: "DB", Type: "d1", Action: "delete"}, {Name: "BUCKET", Type: "r2_bucket", Action: "set", Resource: "new-bucket", Jurisdiction: "us"}}}}
	mode = "denied"
	if task := submit(base+"/resource-worker/update", request); task.State != "failed" || mutations != 1 {
		t.Fatal("unverifiable resource was bound")
	}
	mode = "drift"
	if task := submit(base+"/resource-worker/update", request); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatalf("jurisdiction drift reported success: %+v", task)
	}
	if task := submit(base+"/resource-worker/update", request); task.State != "failed" || mutations != 2 {
		t.Fatal("unknown binding operation was replayed")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.18.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal(err)
	}
	data, err := a.Store.Read(recordPath, 64<<10)
	record, parseErr := apps.ParseRecord(recordPath, data)
	if err != nil || parseErr != nil || record.Status != "unknown" || len(record.Update.Resources) != 3 || strings.Contains(string(data), "private-resource-secret") {
		t.Fatal("backup lost resource intent or persisted secret")
	}
	cfg := a.Config()
	cfg.SchemaVersion = 7
	files["config.json"], _ = json.Marshal(cfg)
	incompatible, _ := backup.Pack(files, "v0.17.0")
	if _, err := a.ValidateBackup(incompatible); err == nil {
		t.Fatal("resource state accepted without schema 8")
	}
	for _, binding := range bindings {
		if binding["name"] == "DB" {
			t.Fatal("explicitly removed binding still exists")
		}
		if binding["name"] == "BUCKET" {
			binding["jurisdiction"] = "us"
		}
	}
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "resource-worker")
	if err != nil || snapshot.Record.Status != "ready" || mutations != 2 {
		t.Fatalf("resource read-only recovery: %v", err)
	}
	mode = "success"
	editor, err = a.Apps.ReadWorkerEditor(ctx, "legacy", "resource-worker")
	if err != nil {
		t.Fatal(err)
	}
	request = apps.WorkerUpdateRequest{ConfirmName: "resource-worker", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bindings: []cloudflareapi.WorkerBindingChange{{Name: "MODE", Action: "set", Type: "plain_text", Value: "production"}}}}
	if task := submit(base+"/resource-worker/update", request); task.State != "succeeded" {
		t.Fatalf("subsequent variable update: %+v", task)
	}
	snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", "resource-worker")
	if err != nil || snapshot.Record.Schema != 5 {
		t.Fatal("later operation downgraded resource record")
	}
	// Existing access-management records must retain their schema during later resource edits.
	expectedSchema, expectedConfigSchema = 6, 9
	snapshot.Record.Schema = 6
	if err := a.Apps.BeforeWorkerAccess(); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.WriteJSON(recordPath, snapshot.Record); err != nil {
		t.Fatal(err)
	}
	editor, err = a.Apps.ReadWorkerEditor(ctx, "legacy", "resource-worker")
	if err != nil {
		t.Fatal(err)
	}
	request = apps.WorkerUpdateRequest{ConfirmName: "resource-worker", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Resources: []cloudflareapi.WorkerResourceChange{{Name: "KV", Type: "kv_namespace", Action: "set", Resource: kv}}}}
	if task := submit(base+"/resource-worker/update", request); task.State != "succeeded" {
		t.Fatalf("resource update after access management: %+v", task)
	}
	if snapshot, err := a.Apps.CachedWorker("legacy", "resource-worker"); err != nil || snapshot.Record.Schema != 6 {
		t.Fatal("resource update downgraded access record")
	}
}
