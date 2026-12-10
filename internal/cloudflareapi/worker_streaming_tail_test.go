package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerStreamingTailInputsAndUnknownFieldProtection(t *testing.T) {
	for _, consumers := range [][]WorkerStreamingTailConsumer{nil, {}, {{Service: "logger"}}, {{Service: "logger-a"}, {Service: "logger-b"}}} {
		if err := ValidateWorkerUpdate(WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{StreamingTailConsumers: &consumers}}); err != nil {
			t.Fatal("valid streaming tail change rejected", err)
		}
	}
	for _, consumers := range [][]WorkerStreamingTailConsumer{{{Service: ""}}, {{Service: "bad name"}}, {{Service: "logger"}, {Service: "logger"}}, make([]WorkerStreamingTailConsumer, 101)} {
		if err := ValidateWorkerUpdate(WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{StreamingTailConsumers: &consumers}}); err == nil {
			t.Fatal("invalid streaming tail change accepted")
		}
	}
	for _, raw := range []string{`[]`, `null`, `[{"service":"logger"}]`} {
		if !workerStreamingTailConsumersEditable(json.RawMessage(raw)) {
			t.Fatal("supported streaming tail baseline rejected", raw)
		}
	}
	for _, raw := range []string{`[null]`, `[{}]`, `[{"service":"logger","environment":"production"}]`, `[{"service":"logger","future":true}]`} {
		if workerStreamingTailConsumersEditable(json.RawMessage(raw)) {
			t.Fatal("unknown streaming tail fields became editable", raw)
		}
	}
}

func TestWorkerStreamingTailPreservesBaselineAndDetectsDrift(t *testing.T) {
	state := updateFixture()
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &fields)
	fields["streaming_tail_consumers"] = json.RawMessage(`[{"service":"logger","future":true}]`)
	state.Worker.Settings, _ = json.Marshal(fields)
	before, err := readWorkerSettings(state.Worker)
	if err != nil || before.ScriptSettings.StreamingTailConsumersEditable || before.ScriptSettings.StreamingTailConsumers == nil {
		t.Fatal("unknown fields lost read-only projection", err)
	}
	logpush := true
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Logpush: &logpush}})
	if err != nil || !plan.HasStreamingTail || string(plan.metadata["streaming_tail_consumers"]) != string(fields["streaming_tail_consumers"]) {
		t.Fatal("unrelated change dropped streaming tail fields", err)
	}
	clear := []WorkerStreamingTailConsumer{}
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{StreamingTailConsumers: &clear}}); !errors.Is(err, ErrWorkerUpdateUnsupported) {
		t.Fatal("unknown fields were overwritten", err)
	}
	fields["streaming_tail_consumers"] = json.RawMessage(`[{"service":"logger"}]`)
	state.Worker.Settings, _ = json.Marshal(fields)
	plan, err = PrepareWorkerUpdate(state, WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{StreamingTailConsumers: &clear}})
	if err != nil || string(plan.metadata["streaming_tail_consumers"]) != `[]` || WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("explicit clear did not change verified settings", err)
	}
	fields["streaming_tail_consumers"] = json.RawMessage(`[]`)
	state.Worker.Settings, _ = json.Marshal(fields)
	after, err := readWorkerSettings(state.Worker)
	if err != nil || after.Fingerprint == before.Fingerprint || !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("streaming tail update did not affect the fingerprint or verify", err)
	}
}

func TestWorkerVersionStreamingTailIsIndependentAndFullyVerified(t *testing.T) {
	content := versionUpdateContent(t, false)
	script := json.RawMessage(`{"tags":["keep"],"streaming_tail_consumers":[{"service":"original-stream"}],"observability":{"enabled":true,"agents":{"enabled":true}}}`)
	state, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, script)
	if err != nil || state.Worker.ScriptSettings.StreamingTailConsumers == nil || !state.Worker.ScriptSettings.StreamingTailConsumersEditable {
		t.Fatal("full fixed snapshot omitted streaming tail settings", err)
	}
	beforeRuntime, beforeScript, err := WorkerVersionStateDigests(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	consumers := []WorkerStreamingTailConsumer{{Service: "updated-stream"}}
	plan, err := PrepareWorkerVersionUpdate("fixture", content, script, WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{StreamingTailConsumers: &consumers}}})
	if err != nil || !plan.HasStreamingTail || plan.RuntimeSettingsSHA256 != beforeRuntime || plan.ScriptSettingsSHA256 == beforeScript || string(plan.ScriptSettingsPatch()) != `{"streaming_tail_consumers":[{"service":"updated-stream"}]}` {
		t.Fatal("streaming tail was not an independent non-versioned change", err)
	}
	state, err = WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, json.RawMessage(`{"tags":["keep"],"streaming_tail_consumers":[{"service":"updated-stream"}],"observability":{"enabled":true,"agents":{"enabled":true}}}`))
	gotRuntime, gotScript, digestErr := WorkerVersionStateDigests(state, nil)
	if err != nil || digestErr != nil || gotRuntime != plan.RuntimeSettingsSHA256 || gotScript != plan.ScriptSettingsSHA256 {
		t.Fatal("readback could not verify full independent settings", err, digestErr)
	}
	uploads, patches := 0, 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid body")
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/workers/workers/fixture/versions") {
			uploads++
			if body["streaming_tail_consumers"] != nil || body["tags"] != nil || body["observability"] != nil {
				t.Error("non-versioned fields entered the version upload")
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"22222222-2222-4222-8222-222222222222","number":4,"created_on":"2026-12-10T00:00:00Z"}}`))
		} else if r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/script-settings") {
			patches++
			if len(body) != 1 || string(body["streaming_tail_consumers"]) != `[{"service":"updated-stream"}]` {
				t.Error("independent patch changed unrelated settings")
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
		} else {
			t.Error("unexpected mutation", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	if _, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); err != nil {
		t.Fatal(err)
	}
	if err := client.ApplyWorkerVersionScriptSettings(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); err != nil || uploads != 1 || patches != 1 {
		t.Fatal("streaming tail did not use exactly one independent write", err, uploads, patches)
	}
}

func TestWorkerStreamingTailSetOrderDoesNotChangeDigest(t *testing.T) {
	state := updateFixture()
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &fields)
	fields["streaming_tail_consumers"] = json.RawMessage(`[{"service":"z-logger"},{"service":"a-logger"}]`)
	first, _ := json.Marshal(fields)
	fields["streaming_tail_consumers"] = json.RawMessage(`[{"service":"a-logger"},{"service":"z-logger"}]`)
	second, _ := json.Marshal(fields)
	a, err := workerSettingsDigest(first)
	b, other := workerSettingsDigest(second)
	if err != nil || other != nil || a != b {
		t.Fatal("streaming tail response ordering changed the settings identity", err, other)
	}
}
