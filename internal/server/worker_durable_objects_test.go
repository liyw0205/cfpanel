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

func TestDurableObjectCreateEditUnbindAndReadOnlyRecovery(t *testing.T) {
	for _, fixture := range []struct{ name, firstClass, secondClass string }{
		{"ordinary", "ChatRoom", "NextRoom"},
		{"long-class", "Room" + strings.Repeat("x", 124), "Next" + strings.Repeat("x", 124)},
		{"dollar-class", "$ChatRoom", "Next$Room"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			testDurableObjectCreateEditUnbindAndReadOnlyRecovery(t, fixture.firstClass, fixture.secondClass)
		})
	}
}

func testDurableObjectCreateEditUnbindAndReadOnlyRecovery(t *testing.T, firstClass, secondClass string) {
	a, s, cookie, csrf := testServer(t)
	ctx, account, first, second := context.Background(), strings.Repeat("c", 32), strings.Repeat("d", 32), strings.Repeat("e", 32)
	base, statePath := "/api/apps/accounts/legacy/workers", apps.RecordPath("legacy", "workers", "caller")
	version, writes, mode := 0, 0, "success"
	source := "export default {}"
	bindings := []map[string]string{}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-do-token" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/workers/") {
			t.Error("wrong scope/credential")
			w.WriteHeader(403)
			return
		}
		if r.Method == http.MethodPut {
			if r.URL.Path != "/accounts/"+account+"/workers/scripts/caller" {
				t.Error("namespace/implementation mutated")
				w.WriteHeader(405)
				return
			}
			writes++
			raw, err := a.Store.Read(statePath, 64<<10)
			record, parseErr := apps.ParseRecord(statePath, raw)
			if err != nil || parseErr != nil || record.Schema != 15 || record.Status != "deploying" || a.Config().SchemaVersion != 34 {
				t.Error("write preceded durable schema-protected intent", err, parseErr)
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
			var metadata map[string]json.RawMessage
			if json.NewDecoder(part).Decode(&metadata) != nil || metadata["migrations"] != nil || metadata["exports"] != nil {
				t.Error("class lifecycle metadata submitted")
				return
			}
			var incoming []map[string]string
			if json.Unmarshal(metadata["bindings"], &incoming) != nil {
				t.Error("invalid bindings")
				return
			}
			old := map[string]map[string]string{}
			for _, item := range bindings {
				old[item["name"]] = item
			}
			bindings = nil
			for _, item := range incoming {
				if item["type"] == "inherit" {
					item = old[item["name"]]
				}
				if item["type"] == "durable_object_namespace" {
					if item["namespace_id"] != "" {
						t.Error("read-only namespace ID uploaded")
					}
					switch item["class_name"] {
					case firstClass:
						item["namespace_id"] = first
					case secondClass:
						item["namespace_id"] = second
					default:
						t.Error("unexpected class")
					}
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
			t.Error("unexpected remote mutation")
			w.WriteHeader(405)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/durable_objects/namespaces"):
			if mode == "denied" {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []map[string]string{{"id": first, "name": "rooms/" + firstClass, "script": "rooms", "class": firstClass}, {"id": second, "name": "rooms/" + secondClass, "script": "rooms", "class": secondClass}}})
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			items := []map[string]any{{"id": "rooms", "has_modules": true}}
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
	if err := a.Apps.Configure(ctx, "legacy", account, "fixture-do-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	listURL := "/api/apps/accounts/legacy/worker-durable-objects"
	if response := call(s, http.MethodGet, listURL, "", nil, "", ""); response.Code != 401 {
		t.Fatal("unauthenticated namespace discovery")
	}
	if response := call(s, http.MethodGet, listURL, "", cookie, csrf, ""); response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "fixture-do-token") {
		t.Fatal("unsafe discovery", response.Body)
	}
	submit := func(url string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, url, string(data), cookie, csrf, "http://panel.test")
		var task tasks.Task
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := map[string]any{"name": "caller", "confirmName": "caller", "source": source, "compatibilityDate": "2026-01-01", "bindings": []cloudflareapi.UploadBinding{{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: first, ClassName: firstClass, ScriptName: "rooms"}}}
	mode = "denied"
	if task := submit(base, create); task.State != "failed" || writes != 0 {
		t.Fatal("denied namespace reached upload", task)
	}
	keyBody, _ := json.Marshal(create)
	keyResponse := callWithKey(s, http.MethodPost, base, string(keyBody), cookie, csrf, "do-create-key")
	var keyedTask tasks.Task
	if keyResponse.Code != 202 || json.Unmarshal(keyResponse.Body.Bytes(), &keyedTask) != nil {
		t.Fatal("keyed creation rejected")
	}
	waitForTask(t, a.Tasks, keyedTask.ID)
	for _, changed := range []cloudflareapi.UploadBinding{
		{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: second, ClassName: firstClass, ScriptName: "rooms"},
		{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: first, ClassName: secondClass, ScriptName: "rooms"},
		{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: first, ClassName: firstClass, ScriptName: "other"},
	} {
		create["bindings"] = []cloudflareapi.UploadBinding{changed}
		changedBody, _ := json.Marshal(create)
		if response := callWithKey(s, http.MethodPost, base, string(changedBody), cookie, csrf, "do-create-key"); response.Code != 409 {
			t.Fatalf("changed DO reference reused task identity: %d", response.Code)
		}
	}
	create["bindings"] = []cloudflareapi.UploadBinding{{Name: "ROOM", Type: "durable_object_namespace", NamespaceID: first, ClassName: firstClass, ScriptName: "rooms"}}
	mode = "success"
	if task := submit(base, create); task.State != "succeeded" || writes != 1 {
		t.Fatal("DO creation not verified", task)
	}
	raw, _ := a.Store.Read(statePath, 64<<10)
	record, err := apps.ParseRecord(statePath, raw)
	if err != nil || record.Intent.Bindings[0].NamespaceID != first {
		t.Fatal("namespace intent not preserved", err)
	}
	oldRecord := record
	oldRecord.Schema = 14
	old, _ := json.Marshal(oldRecord)
	if _, err := apps.ParseRecord(statePath, old); err == nil {
		t.Fatal("DO intent accepted under old schema")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, _ := backup.Pack(files, "v0.55.0")
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("DO backup rejected", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 33
	files["config.json"], _ = json.Marshal(cfg)
	packed, _ = backup.Pack(files, "v0.54.0")
	if _, err := a.ValidateBackup(packed); err == nil {
		t.Fatal("new DO state accepted under old config")
	}
	editor, err := a.Apps.ReadWorkerEditor(ctx, "legacy", "caller")
	if err != nil {
		t.Fatal(err)
	}
	if !editor.Worker.Bindings[0].DurableObjectEditable || editor.Worker.Bindings[0].ClassName != firstClass {
		t.Fatal("DO editor missing")
	}
	request := apps.WorkerUpdateRequest{ConfirmName: "caller", Revision: editor.Revision, Fingerprint: editor.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{DurableObjects: []cloudflareapi.WorkerDurableObjectChange{{Name: "ROOM", Action: "set", NamespaceID: second, ClassName: "WrongClass", ScriptName: "rooms"}}}}
	if task := submit(base+"/caller/update", request); task.State != "failed" || writes != 1 {
		t.Fatal("wrong namespace/class submitted")
	}
	request.DurableObjects[0].ClassName = secondClass
	mode = "lost"
	if task := submit(base+"/caller/update", request); task.State != "partial" || writes != 2 {
		t.Fatal("lost DO response reported success", task)
	}
	if task := submit(base+"/caller/update", request); task.State != "failed" || writes != 2 {
		t.Fatal("unknown DO write replayed")
	}
	mode = "success"
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "caller")
	if err != nil || snapshot.Record.Status != "ready" || writes != 2 || source != "export default {}" {
		t.Fatal("read-only recovery failed", err)
	}
	editor, err = a.Apps.ReadWorkerEditor(ctx, "legacy", "caller")
	if err != nil {
		t.Fatal(err)
	}
	request.Revision, request.Fingerprint = editor.Revision, editor.Fingerprint
	request.DurableObjects = []cloudflareapi.WorkerDurableObjectChange{{Name: "ROOM", Action: "delete"}}
	if task := submit(base+"/caller/update", request); task.State != "succeeded" || writes != 3 || len(bindings) != 0 {
		t.Fatal("unbind not verified", task)
	}
}
