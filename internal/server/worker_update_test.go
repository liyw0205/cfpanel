package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerUpdateLifecycleAndUnknownResultRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID := strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/workers/fixture"
	recordPath := apps.RecordPath("legacy", "workers", "fixture")
	source := "export default { fetch() { return new Response('original') } }"
	bindings := []map[string]string{{"name": "KEEP", "type": "secret_text", "text": "old-secret-fixture"}, {"name": "MODE", "type": "plain_text", "text": "original"}, {"name": "DATA", "type": "kv_namespace", "namespace_id": "fixture-kv"}}
	version, mutations, readFailures := 1, 0, 0
	compatibilityDate, compatibilityFlags := "2026-01-01", []string{"nodejs_compat"}
	scriptSettings := map[string]json.RawMessage{
		"logpush": json.RawMessage(`false`), "tags": json.RawMessage(`[]`), "tail_consumers": json.RawMessage(`[]`),
		"observability": json.RawMessage(`{"enabled":false,"logs":{"enabled":false,"invocation_logs":false,"persist":false}}`),
	}
	mode := "success"
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-update-token" {
			t.Error("update did not use the effective application credential")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut {
			mutations++
			data, err := a.Store.Read(recordPath, 64<<10)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			record, err := apps.ParseRecord(recordPath, data)
			if err != nil || record.Status != "deploying" || record.Update == nil || record.Schema != 28 || a.Config().SchemaVersion != 51 {
				t.Errorf("remote mutation preceded durable intent/schema protection: %+v %v", record, err)
			}
			history, err := a.Apps.ReadWorkerHistory("legacy", "fixture", record.TaskID)
			if err != nil || cloudflareapi.WorkerBundleEntry(history.Bundle) != source || history.Entry.VersionID != fmt.Sprintf("version-%d", version) || strings.Contains(string(history.Settings), "secret-fixture") {
				t.Errorf("remote write preceded complete private snapshot: %v", err)
			}
			if r.URL.Query().Get("bindings_inherit") != "strict" {
				t.Error("strict inheritance not used")
			}
			if mode == "reject" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":10000,"message":"new-secret-fixture"}]}`)
				return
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
				Bindings           []map[string]string `json:"bindings"`
				KeepAssets         bool                `json:"keep_assets"`
				CompatibilityDate  string              `json:"compatibility_date"`
				CompatibilityFlags []string            `json:"compatibility_flags"`
				Logpush            json.RawMessage     `json:"logpush"`
				Tags               json.RawMessage     `json:"tags"`
				TailConsumers      json.RawMessage     `json:"tail_consumers"`
				Observability      json.RawMessage     `json:"observability"`
			}
			if err := json.NewDecoder(part).Decode(&metadata); err != nil {
				t.Error(err)
				return
			}
			if !metadata.KeepAssets {
				t.Error("static assets were not preserved")
			}
			compatibilityDate, compatibilityFlags = metadata.CompatibilityDate, metadata.CompatibilityFlags
			scriptSettings["logpush"], scriptSettings["tags"] = metadata.Logpush, metadata.Tags
			scriptSettings["tail_consumers"], scriptSettings["observability"] = metadata.TailConsumers, metadata.Observability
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
			part, err = reader.NextPart()
			if err != nil || part.FormName() != "main.mjs" {
				t.Error("module identity was not preserved")
				return
			}
			content, _ := io.ReadAll(part)
			source = string(content)
			version++
			if mode == "readback-failure" {
				readFailures = 1
			}
			if mode == "lost-response" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/scripts"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":[{"id":"fixture","has_modules":true,"has_assets":true,"etag":"code-%d"}]}`, version)
		case strings.HasSuffix(r.URL.Path, "/versions"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":[{"id":"version-%d"}]}}`, version)
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-%d","versions":[{"version_id":"version-%d","percentage":100}]}]}}`, version, version)
		case strings.HasSuffix(r.URL.Path, "/settings"):
			if readFailures > 0 {
				readFailures--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			result := map[string]any{"bindings": bindings, "compatibility_date": compatibilityDate, "compatibility_flags": compatibilityFlags}
			for key, value := range scriptSettings {
				result[key] = value
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
		default:
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", `form-data; name="main.mjs"; filename="main.mjs"`)
			header.Set("Content-Type", "application/javascript+module")
			part, _ := writer.CreatePart(header)
			_, _ = io.WriteString(part, source)
			_ = writer.Close()
			w.Header().Set("Content-Type", writer.FormDataContentType())
			_, _ = w.Write(body.Bytes())
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	ctx := context.Background()
	if err := a.Apps.Configure(ctx, "legacy", accountID, "fixture-update-token", "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	if response := call(s, http.MethodGet, base+"/edit", "", cookie, csrf, ""); response.Code != http.StatusConflict {
		t.Fatalf("unmanaged Worker was editable: %d %s", response.Code, response.Body)
	}
	snapshot, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.AdoptWorker(ctx, "legacy", "fixture", snapshot.Worker.Fingerprint); err != nil {
		t.Fatal(err)
	}
	editor := func() apps.WorkerEditor {
		t.Helper()
		response := call(s, http.MethodGet, base+"/edit", "", cookie, csrf, "")
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "old-secret-fixture") || strings.Contains(response.Body.String(), "new-secret-fixture") {
			t.Fatalf("unsafe or failed editor response: %d %s", response.Code, response.Body)
		}
		var state apps.WorkerEditor
		if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	submit := func(request apps.WorkerUpdateRequest) tasks.Task {
		t.Helper()
		body, _ := json.Marshal(request)
		response := call(s, http.MethodPost, base+"/update", string(body), cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("update rejected: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		task = waitForTask(t, a.Tasks, task.ID)
		data, err := a.Store.Read("tasks/"+task.ID+".json", 1<<20)
		if err != nil || strings.Contains(string(data), "new-secret-fixture") || strings.Contains(string(data), "export default") {
			t.Fatal("task persisted source or secret values")
		}
		return task
	}
	requestFor := func(state apps.WorkerEditor) apps.WorkerUpdateRequest {
		return apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: state.Revision, Fingerprint: state.Fingerprint,
			WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bindings: []cloudflareapi.WorkerBindingChange{{Name: "KEY", Type: "secret_text", Action: "set", Value: "new-secret-fixture"}}}}
	}
	state := editor()
	for _, candidate := range []string{`{"date":"2025-02-29","flags":[]}`, `{"date":"2024-02-29","flags":["x","x"]}`, `{"date":"2024-02-29","flags":["bad flag"]}`} {
		body := fmt.Sprintf(`{"confirmName":"fixture","revision":%d,"fingerprint":%q,"compatibility":%s}`, state.Revision, state.Fingerprint, candidate)
		if response := call(s, http.MethodPost, base+"/update", body, cookie, csrf, "http://panel.test"); response.Code != http.StatusBadRequest || mutations != 0 {
			t.Fatalf("invalid compatibility reached remote upload: %d", response.Code)
		}
	}
	for _, candidate := range []string{`{}`, `{"tags":["same","same"]}`, `{"observability":{"headSamplingRate":2}}`} {
		body := fmt.Sprintf(`{"confirmName":"fixture","revision":%d,"fingerprint":%q,"scriptSettings":%s}`, state.Revision, state.Fingerprint, candidate)
		if response := call(s, http.MethodPost, base+"/update", body, cookie, csrf, "http://panel.test"); response.Code != http.StatusBadRequest || mutations != 0 {
			t.Fatalf("invalid script settings reached remote upload: %d", response.Code)
		}
	}
	blockedHook := a.Apps.BeforeWorkerHistory
	a.Apps.BeforeWorkerHistory = func() error { return apps.ErrWorkerHistory }
	if task := submit(requestFor(state)); task.State != "failed" || mutations != 0 {
		t.Fatalf("snapshot failure allowed a remote write: %+v", task)
	}
	a.Apps.BeforeWorkerHistory = blockedHook
	if err := a.Store.Write("worker-history", []byte("blocked storage fixture")); err != nil {
		t.Fatal(err)
	}
	if task := submit(requestFor(state)); task.State != "failed" || mutations != 0 {
		t.Fatalf("snapshot filesystem failure allowed a remote write: %+v", task)
	}
	if err := a.Store.Remove("worker-history"); err != nil {
		t.Fatal(err)
	}
	stale := requestFor(state)
	stale.Fingerprint = strings.Repeat("0", 64)
	if task := submit(stale); task.State != "failed" || mutations != 0 {
		t.Fatalf("stale preview was uploaded: %+v", task)
	}
	request := requestFor(state)
	newSource := "export default { fetch() { return new Response('updated') } }"
	request.Source = &newSource
	request.Compatibility = &cloudflareapi.WorkerCompatibility{Date: "2024-02-29", Flags: []string{}}
	request.Bindings = append(request.Bindings, cloudflareapi.WorkerBindingChange{Name: "MODE", Action: "delete"})
	if task := submit(request); task.State != "succeeded" || task.Result["versionId"] != "version-2" || mutations != 1 {
		t.Fatalf("update not verified: %+v", task)
	}
	if source != newSource {
		t.Fatal("code was not updated")
	}
	if compatibilityDate != "2024-02-29" || len(compatibilityFlags) != 0 {
		t.Fatal("compatibility was not updated atomically with code")
	}
	history, err := a.Apps.WorkerHistory("legacy", "fixture")
	if err != nil || len(history) != 1 {
		t.Fatalf("failed/stale request created history: %v", err)
	}
	checkWorkerHistoryHTTP(t, s, cookie, csrf, base, history[0])
	readRecord := func() apps.Record {
		t.Helper()
		data, err := a.Store.Read(recordPath, 64<<10)
		if err != nil {
			t.Fatal(err)
		}
		record, err := apps.ParseRecord(recordPath, data)
		if err != nil || strings.Contains(string(data), "secret-fixture") || strings.Contains(string(data), "export default") {
			t.Fatalf("unsafe/invalid record: %v", err)
		}
		return record
	}
	record := readRecord()
	if record.Status != "ready" || record.Update.ResolvedBy != "verified" || record.Update.Before.VersionID != "version-1" {
		t.Fatalf("missing previous version reference: %+v", record)
	}
	for _, scenario := range []string{"reject", "readback-failure", "lost-response"} {
		mode = scenario
		state = editor()
		request = requestFor(state)
		task := submit(request)
		record = readRecord()
		if scenario == "reject" {
			if task.State != "failed" || record.Status != "ready" || record.Update.ResolvedBy != "rejected" {
				t.Fatalf("explicit rejection remained locked: %+v %+v", task, record)
			}
			continue
		}
		if task.State != "partial" || task.Result["verifyRequired"] != true || record.Status != "unknown" {
			t.Fatalf("unverified update reported complete: %+v %+v", task, record)
		}
		before := mutations
		if retry := submit(request); retry.State != "failed" || mutations != before {
			t.Fatalf("uncertain update was replayed: %+v", retry)
		}
		mode = "success"
		snapshot, err = a.Apps.RefreshWorker(ctx, "legacy", "fixture")
		if err != nil {
			t.Fatal(err)
		}
		if scenario == "readback-failure" {
			if snapshot.Record.Status != "ready" || snapshot.Record.Update.ResolvedBy != "verified" || mutations != before {
				t.Fatal("accepted update could not be verified read-only")
			}
			continue
		}
		if snapshot.Record.Status != "unknown" || snapshot.Record.Update.UploadAccepted {
			t.Fatal("lost secret write response incorrectly verified")
		}
		if err := a.Apps.ForgetWorker(ctx, "legacy", "fixture", snapshot.Record.Revision); !errors.Is(err, apps.ErrWorkerPending) {
			t.Fatalf("unknown write could be forgotten: %v", err)
		}
		files, err := backup.Collect(a.Store)
		if err != nil {
			t.Fatal(err)
		}
		for name := range files {
			if strings.HasPrefix(name, "worker-history/") {
				t.Fatal("large snapshots entered configuration ZIP")
			}
		}
		packed, err := backup.Pack(files, "v0.16.0")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.RestoreBackup(ctx, packed); err != nil {
			t.Fatalf("pending update backup restore: %v", err)
		}
		if _, err := a.Apps.ReadWorkerHistory("legacy", "fixture", history[0].ID); err != nil {
			t.Fatal("local history lost on configuration restore", err)
		}
		if restored := readRecord(); restored.Status != "unknown" || restored.Update.Before.VersionID != record.Update.Before.VersionID {
			t.Fatal("backup lost unknown update intent")
		}
		config := a.Config()
		config.SchemaVersion = 6
		files["config.json"], _ = json.Marshal(config)
		incompatible, err := backup.Pack(files, "v0.15.0")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.ValidateBackup(incompatible); err == nil {
			t.Fatal("old schema accepted new deployment state")
		}
		accepted, err := a.Apps.AdoptWorker(ctx, "legacy", "fixture", snapshot.Worker.Fingerprint)
		if err != nil || accepted.Status != "ready" || accepted.Update.ResolvedBy != "acknowledged" || accepted.Schema != 28 {
			t.Fatalf("explicit acceptance lost record: %+v %v", accepted, err)
		}
		if mutations != before {
			t.Fatal("recovery or backup replayed the update")
		}
	}
	state = editor()
	detail, err := a.Apps.ReadWorkerHistory("legacy", "fixture", history[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var original struct {
		Date  string   `json:"compatibility_date"`
		Flags []string `json:"compatibility_flags"`
	}
	if json.Unmarshal(detail.Settings, &original) != nil || original.Date != "2026-01-01" {
		t.Fatal("history did not preserve the pre-update compatibility")
	}
	before := mutations
	request = apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: state.Revision, Fingerprint: state.Fingerprint,
		WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Compatibility: &cloudflareapi.WorkerCompatibility{Date: original.Date, Flags: original.Flags}}}
	if task := submit(request); task.State != "succeeded" || mutations != before+1 || source != newSource || compatibilityDate != original.Date || len(compatibilityFlags) != 1 {
		t.Fatalf("compatibility-only restoration did not preserve code: %+v", task)
	}
	state = editor()
	before = mutations
	logpush, enabled, sampling := true, true, 0.25
	tags := []string{"production", "api"}
	consumers := []cloudflareapi.WorkerTailConsumer{{Service: "logger"}}
	request = apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: state.Revision, Fingerprint: state.Fingerprint,
		WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{ScriptSettings: &cloudflareapi.WorkerScriptSettingsChange{
			Logpush: &logpush, Tags: &tags, TailConsumers: &consumers,
			Observability: cloudflareapi.WorkerSettingValue(cloudflareapi.WorkerObservabilityChange{Enabled: cloudflareapi.WorkerSettingValue(enabled), HeadSamplingRate: cloudflareapi.WorkerSettingValue(sampling),
				Logs: cloudflareapi.WorkerSettingValue(cloudflareapi.WorkerObservabilityLogsChange{Enabled: cloudflareapi.WorkerSettingValue(enabled), InvocationLogs: cloudflareapi.WorkerSettingValue(enabled)})}),
		}}}
	if task := submit(request); task.State != "succeeded" || mutations != before+1 || source != newSource || compatibilityDate != original.Date {
		t.Fatalf("settings-only update did not preserve code and compatibility: %+v", task)
	}
	state = editor()
	if got := state.Worker.ScriptSettings; got.Logpush == nil || !*got.Logpush || got.Tags == nil || len(*got.Tags) != 2 || got.TailConsumers == nil || len(*got.TailConsumers) != 1 || !got.Observability.Present || !got.Observability.Value.HeadSamplingRate.Present || got.Observability.Value.HeadSamplingRate.Value != sampling {
		t.Fatalf("updated settings missing from editor: %+v", got)
	}
	if !strings.Contains(string(scriptSettings["observability"]), `"persist":false`) {
		t.Fatal("settings-only update lost unedited observability fields")
	}
	for _, change := range []string{
		`{"redactQueryString":false,"agents":{"enabled":false,"headSamplingRate":0,"persist":false},"issues":null,"logs":{"headSamplingRate":null,"destinations":[]},"traces":{"enabled":true,"headSamplingRate":null,"persist":false,"destinations":["trace-output"],"propagationPolicy":null}}`,
		`null`,
	} {
		state = editor()
		before = mutations
		var settings cloudflareapi.WorkerScriptSettingsChange
		if err := json.Unmarshal([]byte(`{"observability":`+change+`}`), &settings); err != nil {
			t.Fatal(err)
		}
		request = apps.WorkerUpdateRequest{ConfirmName: "fixture", Revision: state.Revision, Fingerprint: state.Fingerprint,
			WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{ScriptSettings: &settings}}
		mode = "readback-failure"
		task := submit(request)
		if task.State != "partial" || readRecord().Status != "unknown" || mutations != before+1 {
			t.Fatal("unverified observability update was not retained", task.Error)
		}
		mode = "success"
		refreshed, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture")
		if err != nil || refreshed.Record.Status != "ready" || refreshed.Record.Update.ResolvedBy != "verified" || mutations != before+1 || source != newSource {
			t.Fatal("observability did not recover read-only", err)
		}
		if change == "null" {
			if string(scriptSettings["observability"]) != "null" || !refreshed.Worker.ScriptSettings.Observability.Null {
				t.Fatal("explicit reset was replaced with defaults")
			}
		} else if !bytes.Contains(scriptSettings["observability"], []byte(`"persist":false`)) || !bytes.Contains(scriptSettings["observability"], []byte(`"invocation_logs":true`)) || !bytes.Contains(scriptSettings["observability"], []byte(`"propagation_policy":null`)) {
			t.Fatal("extended observability lost null or unedited fields")
		}
	}
	state = editor()
	before = mutations
	scriptSettings["tags"] = json.RawMessage(`["changed-remotely"]`)
	request.Revision, request.Fingerprint = state.Revision, state.Fingerprint
	if task := submit(request); task.State != "failed" || mutations != before {
		t.Fatalf("script-setting drift allowed stale overwrite: %+v", task)
	}
}
