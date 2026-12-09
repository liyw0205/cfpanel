package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerRefreshAndExplicitAdoption(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	legacyID, secondID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	var mutations int
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mutations++
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer global-worker-token" {
			t.Errorf("unexpected token on %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		parts := strings.Split(r.URL.Path, "/")
		if len(parts) == 5 && parts[1] == "accounts" && (parts[2] == legacyID || parts[2] == secondID) && parts[3] == "workers" && parts[4] == "scripts" {
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"fixture-worker","etag":"etag-1","tag":"tag-1","modified_on":"2026-12-01T00:00:00Z","has_modules":true}]}`))
			return
		}
		if len(parts) == 7 && parts[1] == "accounts" && (parts[2] == legacyID || parts[2] == secondID) && parts[3] == "workers" && parts[4] == "scripts" && parts[5] == "fixture-worker" && parts[6] == "settings" {
			_, _ = w.Write([]byte(`{"success":true,"result":{"compatibility_date":"2026-01-01","compatibility_flags":["nodejs_compat"],"bindings":[{"name":"MODE","type":"plain_text","text":"production"},{"name":"API_KEY","type":"secret_text","text":"hidden-fixture-secret"}]}}`))
			return
		}
		t.Errorf("unexpected API path %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	ctx := context.Background()
	if err := a.Apps.Configure(ctx, "legacy", legacyID, "global-worker-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	if cached, err := a.Apps.Cached("legacy", "workers"); err != nil || !cached.DiscoveryLimited || cached.DiscoverySource != "scripts" {
		t.Fatal("legacy configuration cache lost its discovery scope", cached, err)
	}
	profile, err := a.Accounts.Create("Worker account")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.Bind(ctx, profile.ID, secondID, "workers"); err != nil {
		t.Fatal(err)
	}
	requestTask := func(target, body string) tasks.Task {
		t.Helper()
		response := call(s, http.MethodPost, target, body, cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s", target, response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	base := "/api/apps/accounts/" + profile.ID + "/workers/fixture-worker"
	refresh := requestTask(base+"/refresh", `{"automatic":false}`)
	if refresh.State != "succeeded" || refresh.Kind != "apps.worker.refresh" {
		t.Fatalf("worker refresh failed: %+v", refresh)
	}
	response := call(s, http.MethodGet, base, "", cookie, csrf, "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "hidden-fixture-secret") || !strings.Contains(response.Body.String(), "production") {
		t.Fatalf("worker snapshot is unsafe or incomplete: %d %s", response.Code, response.Body)
	}
	var snapshot apps.WorkerSnapshot
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil || snapshot.Worker == nil || snapshot.Worker.Fingerprint == "" || snapshot.Record != nil {
		t.Fatalf("worker was not presented for explicit adoption: %+v %v", snapshot, err)
	}
	wrong := requestTask(base+"/adopt", `{"confirmName":"fixture-worker","fingerprint":"`+strings.Repeat("0", 64)+`"}`)
	if wrong.State != "failed" || wrong.Error == "" {
		t.Fatalf("stale worker fingerprint was accepted: %+v", wrong)
	}
	if records, err := apps.RecordFiles(a.Store, 10); err != nil || len(records) != 0 {
		t.Fatalf("stale adoption left a local ownership record: %v %v", records, err)
	}
	badName := call(s, http.MethodPost, base+"/adopt", `{"confirmName":"another-worker","fingerprint":"`+snapshot.Worker.Fingerprint+`"}`, cookie, csrf, "http://panel.test")
	if badName.Code != http.StatusBadRequest {
		t.Fatalf("worker name confirmation was not enforced: %d %s", badName.Code, badName.Body)
	}
	badFingerprint := call(s, http.MethodPost, base+"/adopt", `{"confirmName":"fixture-worker","fingerprint":"invalid"}`, cookie, csrf, "http://panel.test")
	if badFingerprint.Code != http.StatusBadRequest {
		t.Fatalf("malformed worker fingerprint created a task: %d %s", badFingerprint.Code, badFingerprint.Body)
	}
	adopted := requestTask(base+"/adopt", `{"confirmName":"fixture-worker","fingerprint":"`+snapshot.Worker.Fingerprint+`"}`)
	if adopted.State != "succeeded" || adopted.Kind != "apps.worker.adopt" || adopted.Result["ownership"] != "adopted" {
		t.Fatalf("explicit adoption failed: %+v", adopted)
	}
	if a.Config().SchemaVersion != 4 {
		t.Fatalf("application records did not upgrade schema: %d", a.Config().SchemaVersion)
	}
	if err := a.Accounts.Delete(profile.ID); err == nil {
		t.Fatal("account with an adopted Worker was deleted")
	}
	final := call(s, http.MethodGet, base, "", cookie, csrf, "")
	if final.Code != http.StatusOK || !strings.Contains(final.Body.String(), `"ownership":"adopted"`) || strings.Contains(final.Body.String(), "hidden-fixture-secret") {
		t.Fatalf("adopted state was not safely returned: %d %s", final.Code, final.Body)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	recordPath := apps.RecordPath(profile.ID, "workers", "fixture-worker")
	if len(files[recordPath]) == 0 || strings.Contains(string(files[recordPath]), "hidden-fixture-secret") {
		t.Fatal("backup did not contain a credential-free adoption record")
	}
	packed, err := backup.Pack(files, "v0.14.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatalf("adoption backup validation failed: %v", err)
	}
	if err := a.Store.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatalf("adoption backup restore failed: %v", err)
	}
	if _, err := a.Apps.RefreshWorker(ctx, profile.ID, "fixture-worker"); err != nil {
		t.Fatalf("worker refresh after restore failed: %v", err)
	}
	if err := a.Apps.ClearGlobal(1); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.CachedWorker(profile.ID, "fixture-worker"); !errors.Is(err, apps.ErrTokenRequired) {
		t.Fatalf("cached worker was exposed without a token: %v", err)
	}
	if global, err := cloudflareapi.ReadGlobalToken(a.Store); err != nil || global.Token != "" {
		t.Fatalf("global token was not cleared locally: %+v %v", global, err)
	}
	legacyConfig := a.Config()
	legacyConfig.SchemaVersion = 3
	legacyConfigData, err := json.Marshal(legacyConfig)
	if err != nil {
		t.Fatal(err)
	}
	legacyBackup, err := backup.Pack(map[string][]byte{"config.json": legacyConfigData}, "v0.13.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, legacyBackup); err != nil {
		t.Fatalf("legacy backup restore failed: %v", err)
	}
	if _, err := a.Store.Stat(recordPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy backup retained an unlisted Worker record: %v", err)
	}
	if a.Config().SchemaVersion != 4 {
		t.Fatal("restoring an older backup downgraded the current schema")
	}
	if mutations != 0 {
		t.Fatalf("read/adopt flow mutated Cloudflare %d times", mutations)
	}
}

func TestWorkerCreationVerifiesResultAndKeepsUncertainDeploymentsLocked(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID := strings.Repeat("c", 32)
	type uploadedWorker struct {
		date     string
		flags    []string
		bindings []map[string]string
		source   string
	}
	created := map[string]uploadedWorker{}
	var mutations int
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer global-worker-token" {
			t.Errorf("unexpected token on %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		prefix := "/accounts/" + accountID + "/workers/scripts"
		if r.Method == http.MethodGet && r.URL.Path == prefix {
			items := []map[string]any{}
			for name := range created {
				items = append(items, map[string]any{"id": name, "etag": "etag-" + name, "tag": "tag-" + name, "modified_on": "2026-12-07T00:00:00Z", "has_modules": true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
			return
		}
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, prefix+"/") && !strings.HasSuffix(r.URL.Path, "/secrets") {
			mutations++
			name := strings.TrimPrefix(r.URL.Path, prefix+"/")
			media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || media != "multipart/form-data" {
				t.Errorf("invalid multipart request: %s", r.Header.Get("Content-Type"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reader := multipart.NewReader(r.Body, params["boundary"])
			part, err := reader.NextPart()
			if err != nil || part.FormName() != "metadata" {
				t.Errorf("missing Worker metadata: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var metadata struct {
				Date     string              `json:"compatibility_date"`
				Flags    []string            `json:"compatibility_flags"`
				Bindings []map[string]string `json:"bindings"`
			}
			if err := json.NewDecoder(part).Decode(&metadata); err != nil {
				t.Errorf("invalid Worker metadata: %v", err)
			}
			if metadata.Date != "2026-12-01" || len(metadata.Flags) != 1 || metadata.Flags[0] != "nodejs_compat" || len(metadata.Bindings) < 1 || metadata.Bindings[0]["name"] != "MODE" || metadata.Bindings[0]["type"] != "plain_text" || metadata.Bindings[0]["text"] != "production" {
				t.Error("unexpected Worker metadata")
			}
			part, err = reader.NextPart()
			if err != nil || part.FormName() != "index.js" {
				t.Errorf("missing Worker module: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			source, _ := io.ReadAll(part)
			created[name] = uploadedWorker{date: metadata.Date, flags: metadata.Flags, bindings: metadata.Bindings, source: string(source)}
			if name == "different-code" {
				worker := created[name]
				worker.source = "export default { fetch() { return new Response('different') } }"
				created[name] = worker
			}
			if strings.HasPrefix(name, "uncertain-") {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"fixture response lost after mutation"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/") && strings.HasSuffix(r.URL.Path, "/settings") {
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/settings")
			worker, ok := created[name]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			bindings := make([]map[string]any, 0, len(worker.bindings))
			for _, binding := range worker.bindings {
				item := map[string]any{"name": binding["name"], "type": binding["type"]}
				if binding["type"] == "plain_text" {
					item["text"] = binding["text"]
				}
				bindings = append(bindings, item)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"compatibility_date": worker.date, "compatibility_flags": worker.flags, "bindings": bindings}})
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/") {
			name := strings.TrimPrefix(r.URL.Path, prefix+"/")
			if worker, ok := created[name]; ok {
				w.Header().Set("Content-Type", "application/javascript")
				_, _ = w.Write([]byte(worker.source))
				return
			}
		}
		t.Errorf("unexpected API request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, "global-worker-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	createTask := func(name, secret string) tasks.Task {
		t.Helper()
		bindings := []map[string]string{{"name": "MODE", "type": "plain_text", "value": "production"}}
		if secret != "" {
			bindings = append(bindings, map[string]string{"name": "API_KEY", "type": "secret_text", "value": secret})
		}
		body, err := json.Marshal(map[string]any{
			"name": name, "confirmName": name,
			"source":            "export default { fetch() { return new Response('hello') } }",
			"compatibilityDate": "2026-12-01", "compatibilityFlags": []string{"nodejs_compat"},
			"bindings": bindings,
		})
		if err != nil {
			t.Fatal(err)
		}
		response := call(s, http.MethodPost, "/api/apps/accounts/legacy/workers", string(body), cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("create Worker: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}

	createdTask := createTask("new-worker", "secret-fixture-value")
	if createdTask.State != "succeeded" || createdTask.Kind != "apps.worker.create" || createdTask.Result["workerListed"] != true || createdTask.Result["settingsVerified"] != true || createdTask.Result["sourceVerified"] != true {
		t.Fatalf("Worker create was not verified: %+v", createdTask)
	}
	serializedTask, _ := json.Marshal(createdTask)
	if strings.Contains(string(serializedTask), "secret-fixture-value") || strings.Contains(string(serializedTask), "return new Response") {
		t.Fatalf("task result exposed Worker source or Secret: %s", serializedTask)
	}
	record, err := a.Apps.CachedWorker("legacy", "new-worker")
	if err != nil || record.Record == nil || record.Record.Ownership != "created" || record.Record.Status != "ready" || record.Worker == nil {
		t.Fatalf("created Worker was not stored as managed state: %+v %v", record, err)
	}
	response := call(s, http.MethodGet, "/api/apps/accounts/legacy/workers/new-worker", "", cookie, csrf, "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "secret-fixture-value") || !strings.Contains(response.Body.String(), "production") {
		t.Fatalf("created Worker details exposed sensitive values or were incomplete: %d %s", response.Code, response.Body)
	}
	if _, err := a.Apps.CreateWorker(context.Background(), "legacy", "new-worker", "export default {}", "2026-12-01", nil, nil, strings.Repeat("1", 24), &tasks.Run{}); !errors.Is(err, apps.ErrWorkerExists) {
		t.Fatalf("duplicate local Worker creation was not blocked: %v", err)
	}

	uncertain := createTask("uncertain-worker", "")
	if uncertain.State != "partial" || uncertain.Result["status"] != "unknown" || uncertain.Result["verifyRequired"] != true {
		t.Fatalf("ambiguous API result was not kept for verification: %+v", uncertain)
	}
	path := apps.RecordPath("legacy", "workers", "uncertain-worker")
	data, err := a.Store.Read(path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	uncertainRecord, err := apps.ParseRecord(path, data)
	if err != nil || uncertainRecord.Status != "unknown" || uncertainRecord.Ownership != "created" {
		t.Fatalf("uncertain remote write was not durably locked: %+v %v", uncertainRecord, err)
	}
	verified, err := a.Apps.RefreshWorker(context.Background(), "legacy", "uncertain-worker")
	if err != nil || verified.Record == nil || verified.Record.Status != "ready" || verified.Record.Fingerprint == strings.Repeat("0", 64) {
		t.Fatalf("read-only verification did not reconcile the completed deployment: %+v %v", verified, err)
	}
	before := mutations
	if _, err := a.Apps.CreateWorker(context.Background(), "legacy", "uncertain-worker", "export default {}", "2026-12-01", nil, nil, strings.Repeat("2", 24), &tasks.Run{}); !errors.Is(err, apps.ErrWorkerExists) {
		t.Fatalf("verified Worker was eligible for duplicate creation: %v", err)
	}
	if mutations != before || mutations != 2 {
		t.Fatalf("duplicate/uncertain deployment made %d API mutations", mutations)
	}
	for _, scenario := range []struct{ name, secret string }{{"uncertain-secret", "unreadable-secret"}, {"different-code", ""}, {"uncertain-missing", ""}} {
		task := createTask(scenario.name, scenario.secret)
		if task.State != "partial" {
			t.Fatalf("unverified deployment reported success: %+v", task)
		}
		snapshot, err := a.Apps.CachedWorker("legacy", scenario.name)
		if err != nil {
			t.Fatal(err)
		}
		if snapshot.Record == nil || snapshot.Record.Status != "unknown" {
			t.Fatalf("unverifiable deployment reported ready: %+v", snapshot.Record)
		}
		if scenario.name == "uncertain-missing" {
			// Simulate a lost write whose remote resource is no longer present.
			delete(created, scenario.name)
			if _, err := a.Apps.RefreshWorker(context.Background(), "legacy", scenario.name); !errors.Is(err, cloudflareapi.ErrWorkerMissing) {
				t.Fatalf("missing worker: %v", err)
			}
			snapshot, err = a.Apps.CachedWorker("legacy", scenario.name)
			if err != nil || snapshot.Worker != nil || snapshot.Record == nil {
				t.Fatalf("missing worker retained stale remote details: %+v %v", snapshot, err)
			}
		} else {
			snapshot, err = a.Apps.RefreshWorker(context.Background(), "legacy", scenario.name)
			if err != nil || snapshot.Record == nil || snapshot.Record.Status != "unknown" {
				t.Fatalf("read-only verification accepted an unverifiable deployment: %+v %v", snapshot.Record, err)
			}
			if err := a.Apps.ForgetWorker(context.Background(), "legacy", scenario.name, snapshot.Record.Revision); !errors.Is(err, apps.ErrWorkerPending) {
				t.Fatalf("unverified live Worker could be forgotten: %v", err)
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, err := backup.Pack(files, "v0.14.0")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.RestoreBackup(context.Background(), packed); err != nil {
				t.Fatalf("deployment intent backup: %v", err)
			}
			path := apps.RecordPath("legacy", "workers", scenario.name)
			data, err := a.Store.Read(path, 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			record, err := apps.ParseRecord(path, data)
			if err != nil || record.Status != "unknown" || strings.Contains(string(data), "unreadable-secret") {
				t.Fatalf("restored intent changed or exposed Secret: %v", err)
			}
			adopted, err := a.Apps.AdoptWorker(context.Background(), "legacy", scenario.name, snapshot.Worker.Fingerprint)
			if err != nil || adopted.Status != "ready" || adopted.Ownership != "adopted" || adopted.Intent != nil {
				t.Fatalf("explicit adoption did not resolve uncertainty: %+v %v", adopted, err)
			}
			snapshot.Record = &adopted
		}
		cached, err := a.Apps.Cached("legacy", "workers")
		if err != nil || len(cached.Records) == 0 {
			t.Fatalf("local records are missing from list: %+v %v", cached, err)
		}
		if err := a.Apps.ForgetWorker(context.Background(), "legacy", scenario.name, snapshot.Record.Revision+1); !errors.Is(err, apps.ErrRevision) {
			t.Fatalf("stale release accepted: %v", err)
		}
		body, _ := json.Marshal(map[string]any{"confirmName": scenario.name, "revision": snapshot.Record.Revision})
		response := call(s, http.MethodPost, "/api/apps/accounts/legacy/workers/"+scenario.name+"/forget", string(body), cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("forget request: %d %s", response.Code, response.Body)
		}
		var release tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &release); err != nil {
			t.Fatal(err)
		}
		release = waitForTask(t, a.Tasks, release.ID)
		if release.State != "succeeded" || release.Result["remoteChanged"] != false {
			t.Fatalf("forget did not succeed locally: %+v", release)
		}
		if _, err := a.Store.Stat(apps.RecordPath("legacy", "workers", scenario.name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("release left a management record: %v", err)
		}
		if _, exists := created[scenario.name]; scenario.name != "uncertain-missing" && !exists {
			t.Fatal("forget deleted a remote Worker")
		}
	}
	if mutations != 5 {
		t.Fatalf("verification/adoption/forget made extra mutations: %d", mutations)
	}
}
