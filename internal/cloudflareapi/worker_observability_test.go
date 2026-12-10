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

const fullWorkerObservability = `{
	"enabled":true,"head_sampling_rate":null,"redact_query_string":true,
	"agents":{"enabled":true,"head_sampling_rate":0.5,"persist":true},
	"issues":{"enabled":true},
	"logs":{"enabled":true,"invocation_logs":true,"head_sampling_rate":0.75,"persist":true,"destinations":["logs"]},
	"traces":{"enabled":true,"head_sampling_rate":0.25,"persist":true,"destinations":["traces"],"propagation_policy":"authenticated"}
}`

func observabilityInput(t *testing.T, raw string) WorkerUpdateInput {
	t.Helper()
	var input WorkerUpdateInput
	if err := json.Unmarshal([]byte(`{"scriptSettings":{"observability":`+raw+`}}`), &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func setObservabilityFixture(t *testing.T, state *WorkerEditState, raw string) {
	t.Helper()
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(state.Worker.Settings, &settings); err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		delete(settings, "observability")
	} else {
		settings["observability"] = json.RawMessage(raw)
	}
	state.Worker.Settings, _ = json.Marshal(settings)
}

func TestWorkerObservabilityThreeStatesRoundTrip(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"observability":null}`, `{"observability":{"enabled":false,"headSamplingRate":0}}`,
		`{"observability":{"headSamplingRate":null,"agents":null,"issues":null,"logs":null,"traces":null}}`,
		`{"observability":{"logs":{"destinations":[],"persist":false},"traces":{"propagationPolicy":null}}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var change WorkerScriptSettingsChange
			if err := json.Unmarshal([]byte(raw), &change); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(change)
			if err != nil || workerDigest(json.RawMessage(encoded)) != workerDigest(json.RawMessage(raw)) {
				t.Fatalf("omitted/null/zero fields changed: %s %v", encoded, err)
			}
			if raw == `{}` && change.Observability.Present || raw == `{"observability":null}` && (!change.Observability.Present || !change.Observability.Null) {
				t.Fatal("omitted and null objects were conflated")
			}
		})
	}
}

func TestReadWorkerObservabilityCompleteAndSafe(t *testing.T) {
	for _, test := range []struct {
		name, raw string
		editable  bool
	}{
		{"absent", "", true}, {"null", "null", true}, {"complete", fullWorkerObservability, true},
		{"unknown root", `{"enabled":false,"future_token":"fixture-observability-private"}`, false},
		{"unknown nested", `{"enabled":true,"traces":{"enabled":false,"future_token":"fixture-observability-private"}}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := updateFixture()
			setObservabilityFixture(t, &state, test.raw)
			worker, err := readWorkerSettings(state.Worker)
			if err != nil {
				t.Fatal(err)
			}
			got := worker.ScriptSettings
			if got.ObservabilityEditable != test.editable || got.Observability.Present != (test.raw != "") || got.Observability.Null != (test.raw == "null") {
				t.Fatal("read view lost object state or unknown-field protection")
			}
			encoded, err := json.Marshal(got)
			if err != nil || strings.Contains(string(encoded), "fixture-observability-private") || strings.Contains(string(encoded), "future_token") || strings.Contains(string(encoded), `"Present"`) {
				t.Fatalf("read view exposed private fields: %s %v", encoded, err)
			}
			if test.name == "complete" {
				var view map[string]json.RawMessage
				_ = json.Unmarshal(encoded, &view)
				if workerDigest(view["observability"]) != workerDigest(json.RawMessage(test.raw)) {
					t.Fatalf("complete projection lost fields/null/false/arrays: %s", view["observability"])
				}
			}
		})
	}
}

func TestWorkerObservabilityInputValidation(t *testing.T) {
	for _, raw := range []string{
		`null`, `{"enabled":false}`, `{"headSamplingRate":0}`, `{"headSamplingRate":null}`,
		`{"redactQueryString":false,"agents":null,"issues":null,"logs":null,"traces":null}`,
		`{"agents":{"enabled":false,"headSamplingRate":1,"persist":false},"issues":{"enabled":false}}`,
		`{"logs":{"headSamplingRate":null,"destinations":[],"persist":false}}`,
		`{"traces":{"headSamplingRate":0,"destinations":["trace-destination"],"propagationPolicy":"accept"}}`,
		`{"traces":{"propagationPolicy":"authenticated"}}`, `{"traces":{"propagationPolicy":null}}`,
	} {
		if err := ValidateWorkerUpdate(observabilityInput(t, raw)); err != nil {
			t.Fatalf("supported change rejected: %s %v", raw, err)
		}
	}
	for _, raw := range []string{
		`{}`, `{"enabled":null}`, `{"redactQueryString":null}`, `{"headSamplingRate":-0.01}`, `{"headSamplingRate":1.01}`,
		`{"future_option":true}`, `{"head_sampling_rate":0.5}`, `{"agents":{}}`, `{"agents":{"persist":null}}`,
		`{"issues":{"enabled":null}}`, `{"logs":{}}`, `{"logs":{"invocationLogs":null}}`,
		`{"logs":{"destinations":null}}`, `{"logs":{"destinations":[" "]}}`, `{"logs":{"headSamplingRate":2}}`,
		`{"traces":{"propagationPolicy":"default"}}`, `{"traces":{"future_option":true}}`,
	} {
		if err := ValidateWorkerUpdate(observabilityInput(t, raw)); err == nil {
			t.Fatalf("unsupported change accepted: %s", raw)
		}
	}
}

func TestWorkerObservabilityRecursiveMergePreservesUneditedFields(t *testing.T) {
	state := updateFixture()
	setObservabilityFixture(t, &state, fullWorkerObservability)
	input := observabilityInput(t, `{
		"agents":{"headSamplingRate":0,"persist":false},"issues":null,
		"logs":{"headSamplingRate":null,"destinations":[]},
		"traces":{"enabled":false,"propagationPolicy":null}
	}`)
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	want := json.RawMessage(`{
		"enabled":true,"head_sampling_rate":null,"redact_query_string":true,
		"agents":{"enabled":true,"head_sampling_rate":0,"persist":false},"issues":null,
		"logs":{"enabled":true,"invocation_logs":true,"head_sampling_rate":null,"persist":true,"destinations":[]},
		"traces":{"enabled":false,"head_sampling_rate":0.25,"persist":true,"destinations":["traces"],"propagation_policy":null}
	}`)
	if workerDigest(plan.metadata["observability"]) != workerDigest(want) || !plan.HasExtendedObservability {
		t.Fatalf("recursive merge lost unedited fields or collapsed null/false/zero: %s", plan.metadata["observability"])
	}
}

func TestWorkerObservabilityResetAndRequiredFields(t *testing.T) {
	for _, test := range []struct{ before, change, want string }{
		{fullWorkerObservability, `null`, `null`},
		{`null`, `{"enabled":false}`, `{"enabled":false}`},
		{`{"enabled":true,"logs":{"enabled":true,"invocation_logs":false}}`, `{"logs":null}`, `{"enabled":true,"logs":null}`},
		{`{"enabled":true}`, `{"logs":{"enabled":false,"invocationLogs":false}}`, `{"enabled":true,"logs":{"enabled":false,"invocation_logs":false}}`},
	} {
		state := updateFixture()
		setObservabilityFixture(t, &state, test.before)
		plan, err := PrepareWorkerUpdate(state, observabilityInput(t, test.change))
		if err != nil || workerDigest(plan.metadata["observability"]) != workerDigest(json.RawMessage(test.want)) {
			t.Fatalf("explicit reset or zero changed: %s %v", plan.metadata["observability"], err)
		}
	}
	for _, test := range []struct{ before, change string }{
		{`null`, `{"headSamplingRate":0}`}, {`{"enabled":true}`, `{"logs":{"enabled":false}}`},
	} {
		state := updateFixture()
		setObservabilityFixture(t, &state, test.before)
		if _, err := PrepareWorkerUpdate(state, observabilityInput(t, test.change)); !errors.Is(err, ErrWorkerUpdateUnsupported) {
			t.Fatalf("incomplete final object accepted: %v", err)
		}
	}
}

func TestWorkerObservabilityUnknownFieldsAreReadOnlyAndPreserved(t *testing.T) {
	for _, raw := range []string{
		`{"enabled":true,"future_option":{"token":"fixture-private"}}`,
		`{"enabled":true,"logs":{"enabled":true,"invocation_logs":false,"future_option":"fixture-private"}}`,
	} {
		state := updateFixture()
		setObservabilityFixture(t, &state, raw)
		for _, change := range []string{`null`, `{"enabled":false}`} {
			if _, err := PrepareWorkerUpdate(state, observabilityInput(t, change)); !errors.Is(err, ErrWorkerUpdateUnsupported) {
				t.Fatal("editing dropped unknown settings")
			}
		}
		plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source})
		if err != nil || string(plan.metadata["observability"]) != raw || !plan.HasExtendedObservability {
			t.Fatalf("unrelated update lost unknown settings: %s %v", plan.metadata["observability"], err)
		}
	}
}

func TestWorkerObservabilityReadbackDistinguishesNullOmittedAndDefaults(t *testing.T) {
	state := updateFixture()
	plan, err := PrepareWorkerUpdate(state, observabilityInput(t, `{"headSamplingRate":null,"traces":null}`))
	if err != nil {
		t.Fatal(err)
	}
	setObservabilityFixture(t, &state, string(plan.metadata["observability"]))
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("exact null readback did not verify")
	}
	for _, raw := range []string{
		`{"enabled":true,"head_sampling_rate":0,"traces":null}`,
		`{"enabled":true,"head_sampling_rate":null}`,
		`{"enabled":true,"head_sampling_rate":null,"traces":{}}`,
	} {
		setObservabilityFixture(t, &state, raw)
		if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
			t.Fatalf("default/omitted object replaced explicit null: %s", raw)
		}
	}
}

func TestWorkerObservabilityFixedVersionUsesIndependentPatch(t *testing.T) {
	content := versionUpdateContent(t, false)
	script := json.RawMessage(`{"logpush":false,"tags":[],"observability":{"enabled":true,"logs":{"enabled":true,"invocation_logs":false,"persist":true}}}`)
	state, err := workerVersionEditState("fixture", versionEditDeploymentID, content, script)
	if err != nil {
		t.Fatal(err)
	}
	beforeRuntime, beforeScript, err := WorkerVersionStateDigests(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ change, want string }{
		{`null`, `null`},
		{`{"logs":{"headSamplingRate":null},"traces":{"enabled":false,"propagationPolicy":null}}`, `{"enabled":true,"logs":{"enabled":true,"invocation_logs":false,"persist":true,"head_sampling_rate":null},"traces":{"enabled":false,"propagation_policy":null}}`},
	} {
		plan, err := PrepareWorkerVersionUpdate("fixture", content, script, WorkerVersionUpdateInput{WorkerUpdateInput: observabilityInput(t, test.change)})
		if err != nil {
			t.Fatal(err)
		}
		var patch map[string]json.RawMessage
		_ = json.Unmarshal(plan.ScriptSettingsPatch(), &patch)
		if len(patch) != 1 || workerDigest(patch["observability"]) != workerDigest(json.RawMessage(test.want)) || !plan.HasExtendedObservability || plan.RuntimeSettingsSHA256 != beforeRuntime || plan.ScriptSettingsSHA256 == beforeScript {
			t.Fatalf("fixed update lost independent full settings/null: %s", plan.ScriptSettingsPatch())
		}
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != http.MethodPatch || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/workers/scripts/fixture/script-settings" {
				t.Error("settings sent to the wrong version endpoint")
			}
			var body map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&body) != nil || workerDigest(body) != workerDigest(patch) {
				t.Error("independent PATCH did not send complete settings/null")
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
		}))
		client := &Client{HTTP: server.Client(), BaseURL: server.URL}
		err = client.ApplyWorkerVersionScriptSettings(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
		server.Close()
		if err != nil || calls != 1 {
			t.Fatalf("independent settings patch failed: %v calls=%d", err, calls)
		}
	}
}

func TestWorkerObservabilityExtensionProtectionDetectsNestedNull(t *testing.T) {
	for _, raw := range []string{
		`null`, `{"enabled":true,"head_sampling_rate":null}`, `{"enabled":true,"logs":null}`,
		`{"enabled":true,"logs":{"enabled":null,"invocation_logs":false}}`,
		`{"enabled":true,"logs":{"enabled":false,"invocation_logs":null}}`,
	} {
		if !workerObservabilityExtended(json.RawMessage(raw)) {
			t.Fatalf("nullable settings lost extension protection: %s", raw)
		}
	}
	if workerObservabilityExtended(json.RawMessage(`{"enabled":false,"head_sampling_rate":0,"logs":{"enabled":false,"invocation_logs":false}}`)) {
		t.Fatal("old non-null fields unnecessarily require a new format")
	}
}
