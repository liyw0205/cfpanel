package cloudflareapi

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestWorkerScriptSettingsAreAppliedAndVerified(t *testing.T) {
	state := updateFixture()
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(state.Worker.Settings, &settings); err != nil {
		t.Fatal(err)
	}
	settings["observability"] = json.RawMessage(`{"enabled":false,"agents":{"enabled":true},"logs":{"enabled":false,"invocation_logs":false,"persist":false}}`)
	state.Worker.Settings, _ = json.Marshal(settings)
	logpush := true
	tags := []string{"api", "team-a"}
	consumers := []WorkerTailConsumer{{Service: "log-worker", Environment: "production", Namespace: "default"}}
	observabilityEnabled, logsEnabled, invocationLogs, sampling := true, true, true, 0.25
	input := WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{
		Logpush: &logpush, Tags: &tags, TailConsumers: &consumers,
		Observability: WorkerSettingValue(WorkerObservabilityChange{
			Enabled: WorkerSettingValue(observabilityEnabled), HeadSamplingRate: WorkerSettingValue(sampling),
			Logs: WorkerSettingValue(WorkerObservabilityLogsChange{Enabled: WorkerSettingValue(logsEnabled), InvocationLogs: WorkerSettingValue(invocationLogs)}),
		}),
	}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	if string(plan.metadata["logpush"]) != "true" || string(plan.metadata["tags"]) != `["api","team-a"]` || string(plan.metadata["tail_consumers"]) != `[{"service":"log-worker","environment":"production","namespace":"default"}]` {
		t.Fatalf("script settings not encoded: %s %s %s", plan.metadata["logpush"], plan.metadata["tags"], plan.metadata["tail_consumers"])
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(plan.metadata["observability"], &got); err != nil {
		t.Fatal(err)
	}
	var gotLogs map[string]json.RawMessage
	if err := json.Unmarshal(got["logs"], &gotLogs); err != nil {
		t.Fatal(err)
	}
	if string(got["enabled"]) != "true" || string(got["head_sampling_rate"]) != "0.25" || string(gotLogs["enabled"]) != "true" || string(gotLogs["invocation_logs"]) != "true" || string(gotLogs["persist"]) != "false" || string(got["agents"]) != `{"enabled":true}` {
		t.Fatalf("observability update did not preserve unedited fields: %s", plan.metadata["observability"])
	}
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("old settings matched after a script-settings change")
	}
	settings["logpush"], settings["tags"], settings["tail_consumers"] = plan.metadata["logpush"], plan.metadata["tags"], plan.metadata["tail_consumers"]
	settings["observability"] = plan.metadata["observability"]
	state.Worker.Settings, _ = json.Marshal(settings)
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("updated script settings did not verify")
	}
}

func TestWorkerScriptSettingsValidation(t *testing.T) {
	valid := WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Tags: &[]string{}}}
	if err := ValidateWorkerUpdate(valid); err != nil {
		t.Fatalf("script-settings-only update rejected: %v", err)
	}
	tooManyTags := make([]string, 11)
	for i := range tooManyTags {
		tooManyTags[i] = "tag"
	}
	badRate := 1.01
	for _, input := range []WorkerUpdateInput{
		{ScriptSettings: &WorkerScriptSettingsChange{}},
		{ScriptSettings: &WorkerScriptSettingsChange{Tags: &[]string{"same", "same"}}},
		{ScriptSettings: &WorkerScriptSettingsChange{Tags: &tooManyTags}},
		{ScriptSettings: &WorkerScriptSettingsChange{TailConsumers: &[]WorkerTailConsumer{{Service: "bad name"}}}},
		{ScriptSettings: &WorkerScriptSettingsChange{Observability: WorkerSettingValue(WorkerObservabilityChange{HeadSamplingRate: WorkerSettingValue(badRate)})}},
	} {
		if err := ValidateWorkerUpdate(input); err == nil {
			t.Fatalf("invalid script setting accepted: %+v", input)
		}
	}
	zero := 0.0
	if err := ValidateWorkerUpdate(WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Observability: WorkerSettingValue(WorkerObservabilityChange{HeadSamplingRate: WorkerSettingValue(zero)})}}); err != nil {
		t.Fatalf("zero sampling rate should be valid: %v", err)
	}
}

func TestWorkerTailConsumerUnknownFieldsCannotBeDropped(t *testing.T) {
	state := updateFixture()
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &settings)
	settings["tail_consumers"] = json.RawMessage(`[{"service":"logger","future_option":true}]`)
	state.Worker.Settings, _ = json.Marshal(settings)
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{TailConsumers: &[]WorkerTailConsumer{}}}); !errors.Is(err, ErrWorkerUpdateUnsupported) {
		t.Fatalf("unsupported consumer fields were dropped: %v", err)
	}
	logpush := true
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{ScriptSettings: &WorkerScriptSettingsChange{Logpush: &logpush}})
	if err != nil || string(plan.metadata["tail_consumers"]) != string(settings["tail_consumers"]) {
		t.Fatalf("unrelated change lost unknown consumer settings: %v", err)
	}
}

func TestWorkerScriptSettingSetsAndPreviousDigestRemainCompatible(t *testing.T) {
	state := updateFixture()
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &settings)
	settings["tags"] = json.RawMessage(`["z","a"]`)
	settings["tail_consumers"] = json.RawMessage(`[{"service":"z-logger"},{"service":"a-logger"}]`)
	state.Worker.Settings, _ = json.Marshal(settings)
	previous, err := workerSettingsDigestWithAliases(state.Worker.Settings, true)
	if err != nil {
		t.Fatal(err)
	}
	newDigest, err := workerSettingsDigest(state.Worker.Settings)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source})
	if err != nil || !WorkerUpdateMatches(state, plan.SourceSHA256, previous) {
		t.Fatalf("previous pending digest stopped verifying: %v", err)
	}
	settings["tags"] = json.RawMessage(`["a","z"]`)
	settings["tail_consumers"] = json.RawMessage(`[{"service":"a-logger"},{"service":"z-logger"}]`)
	reordered, _ := json.Marshal(settings)
	got, err := workerSettingsDigest(reordered)
	if err != nil || got != newDigest {
		t.Fatalf("Cloudflare collection ordering changed settings identity: %v", err)
	}
}
