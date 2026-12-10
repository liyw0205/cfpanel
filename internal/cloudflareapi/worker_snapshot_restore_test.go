package cloudflareapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWorkerSnapshotChangesBindingsAndReferences(t *testing.T) {
	before := json.RawMessage(`{"bindings":[{"name":"AUTH","type":"secret_text","text":"private-current"},{"name":"PUBLIC","type":"plain_text","text":"new"},{"name":"REMOVE","type":"json","json":{"n":1}},{"name":"STORE","type":"kv_namespace","namespace_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},{"name":"SEND","type":"queue","queue_name":"new","delivery_delay":1}]}`)
	after := json.RawMessage(`{"bindings":[{"name":"AUTH","type":"secret_text","text":"private-history"},{"name":"PUBLIC","type":"plain_text","text":"old"},{"name":"DATA","type":"json","json":{"n":9007199254740993,"nil":null}},{"name":"STORE","type":"kv_namespace","namespace_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},{"name":"SEND","type":"queue","queue_name":"old","delivery_delay":0},{"name":"SERVICE","type":"service","service":"api"},{"name":"OBJECT","type":"durable_object_namespace","namespace_id":"cccccccccccccccccccccccccccccccc","class_name":"Room"}]}`)
	changes, err := PrepareWorkerSnapshotChanges(before, after, WorkerSnapshotReferences{QueueIDs: map[string]string{"old": strings.Repeat("d", 32)}})
	if err != nil || len(changes.PreservedSecrets) != 1 || changes.PreservedSecrets[0] != "AUTH" || len(changes.Input.Bindings) != 3 || len(changes.Input.Resources) != 1 || len(changes.Input.Services) != 1 || len(changes.Input.DurableObjects) != 1 || len(changes.Input.Queues) != 1 {
		t.Fatal("incomplete changes", changes, err)
	}
	if err := ValidateWorkerUpdate(changes.Input); err != nil {
		t.Fatal("generated invalid update", err)
	}
	for _, binding := range changes.Input.Bindings {
		if binding.Name == "AUTH" || binding.Type == "secret_text" {
			t.Fatal("secret value replayed", binding.Name)
		}
		if binding.Name == "DATA" && !strings.Contains(binding.Value, "9007199254740993") {
			t.Fatal("JSON integer lost precision")
		}
	}
	queue := changes.Input.Queues[0]
	if queue.DeliveryDelay == nil || *queue.DeliveryDelay != 0 || queue.QueueID != strings.Repeat("d", 32) {
		t.Fatal("queue identity or explicit zero lost", queue)
	}
	raw, _ := json.Marshal(changes)
	if bytes.Contains(raw, []byte("private-current")) || bytes.Contains(raw, []byte("private-history")) {
		t.Fatal("secret copied into execution inputs")
	}
	if _, err := PrepareWorkerSnapshotChanges(before, after, WorkerSnapshotReferences{}); !errors.Is(err, ErrWorkerQueue) {
		t.Fatal("unresolved queue accepted", err)
	}
}

func TestWorkerSnapshotChangesUnknownAndSecretProtection(t *testing.T) {
	for _, test := range []struct {
		name, before, after string
		valid               bool
	}{
		{"equal-unknown", `{"bindings":[],"future":{"n":9007199254740993}}`, `{"future":{"n":9007199254740993},"bindings":[]}`, true},
		{"different-unknown", `{"bindings":[],"future":{"n":9007199254740993}}`, `{"bindings":[],"future":{"n":9007199254740992}}`, false},
		{"missing-unknown", `{"bindings":[],"future":null}`, `{"bindings":[]}`, false},
		{"equal-opaque-binding", `{"bindings":[{"name":"X","type":"future","private":"keep"}]}`, `{"bindings":[{"private":"keep","type":"future","name":"X"}]}`, true},
		{"change-opaque-binding", `{"bindings":[{"name":"X","type":"future","private":"keep"}]}`, `{"bindings":[]}`, false},
		{"secret-value", `{"bindings":[{"name":"X","type":"secret_text","text":"new"}]}`, `{"bindings":[{"name":"X","type":"secret_text","text":"old"}]}`, true},
		{"missing-secret", `{"bindings":[]}`, `{"bindings":[{"name":"X","type":"secret_text"}]}`, false},
		{"remove-secret", `{"bindings":[{"name":"X","type":"secret_key"}]}`, `{"bindings":[]}`, false},
		{"change-secret-type", `{"bindings":[{"name":"X","type":"secret_text"}]}`, `{"bindings":[{"name":"X","type":"plain_text","text":"private"}]}`, false},
		{"binding-type-conflict", `{"bindings":[{"name":"X","type":"plain_text","text":"value"}]}`, `{"bindings":[{"name":"X","type":"service","service":"api"}]}`, false},
		{"supported-variable-type", `{"bindings":[{"name":"X","type":"plain_text","text":"value"}]}`, `{"bindings":[{"name":"X","type":"json","json":null}]}`, true},
		{"unsupported-variable-type", `{"bindings":[{"name":"X","type":"json","json":1}]}`, `{"bindings":[{"name":"X","type":"plain_text","text":"value"}]}`, false},
		{"bad-binding-name", `{"bindings":[{"name":"bad/name","type":"plain_text","text":"value"}]}`, `{"bindings":[{"name":"bad/name","type":"plain_text","text":"value"}]}`, false},
		{"future-secret-changed", `{"bindings":[{"name":"X","type":"secret_future","private":"value"}]}`, `{"bindings":[{"name":"X","type":"secret_future","private":"changed"}]}`, false},
		{"unknown-observability", `{"bindings":[],"observability":{"enabled":true,"private":"keep"}}`, `{"bindings":[],"observability":{"enabled":true,"private":"changed"}}`, false},
		{"nested-observability-omission", `{"bindings":[],"observability":{"enabled":true,"traces":{"enabled":true,"persist":true}}}`, `{"bindings":[],"observability":{"enabled":true,"traces":{"enabled":true}}}`, false},
		{"invalid-null-bindings", `{"bindings":null}`, `{"bindings":[]}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			before, after := []byte(test.before), []byte(test.after)
			left, right := bytes.Clone(before), bytes.Clone(after)
			changes, err := PrepareWorkerSnapshotChanges(before, after, WorkerSnapshotReferences{})
			if (err == nil) != test.valid {
				t.Fatal("unexpected restore eligibility", err)
			}
			if !bytes.Equal(before, left) || !bytes.Equal(after, right) {
				t.Fatal("input mutated")
			}
			if err != nil && (len(changes.Input.Bindings) != 0 || changes.Input.ScriptSettings != nil) {
				t.Fatal("partial executable inputs returned on failure")
			}
		})
	}
}

func TestWorkerSnapshotChangesSettingsExactStates(t *testing.T) {
	before := json.RawMessage(`{"bindings":[],"compatibility_date":"2026-12-02","compatibility_flags":["nodejs_compat"],"logpush":true,"tags":["new"],"tail_consumers":[{"service":"new"}],"streaming_tail_consumers":[{"service":"new"}],"observability":{"enabled":true,"head_sampling_rate":1,"logs":{"enabled":true,"invocation_logs":true,"persist":true}}}`)
	after := json.RawMessage(`{"bindings":[],"compatibility_date":"2026-12-01","compatibility_flags":[],"logpush":false,"tags":[],"tail_consumers":[],"streaming_tail_consumers":[],"observability":{"enabled":false,"head_sampling_rate":0,"redact_query_string":false,"agents":null,"logs":{"enabled":false,"invocation_logs":false,"head_sampling_rate":null,"persist":false,"destinations":[]},"traces":{"enabled":false,"propagation_policy":null}}}`)
	changes, err := PrepareWorkerSnapshotChanges(before, after, WorkerSnapshotReferences{})
	if err != nil || ValidateWorkerUpdate(changes.Input) != nil {
		t.Fatal("settings conversion failed", err)
	}
	settings := changes.Input.ScriptSettings
	if changes.Input.Compatibility == nil || changes.Input.Compatibility.Date != "2026-12-01" || changes.Input.Compatibility.Flags == nil || settings == nil || settings.Logpush == nil || *settings.Logpush || settings.Tags == nil || *settings.Tags == nil || settings.TailConsumers == nil || settings.StreamingTailConsumers == nil {
		t.Fatal("explicit false or empty array lost", changes)
	}
	obs := settings.Observability
	if !obs.Present || obs.Null || !obs.Value.Enabled.Present || obs.Value.Enabled.Value || !obs.Value.HeadSamplingRate.Present || obs.Value.HeadSamplingRate.Value != 0 || !obs.Value.Agents.Null || !obs.Value.Logs.Value.HeadSamplingRate.Null || !obs.Value.Traces.Value.PropagationPolicy.Null {
		t.Fatal("nested presence, zero or null lost", obs)
	}
	if _, err := PrepareWorkerUpdate(WorkerEditState{Worker: Worker{Name: "fixture", HasModules: true, CompatibilityDate: "2026-12-02", Settings: before}, ModuleName: "worker.js", Bundle: SingleWorkerBundle("worker.js", "export default {}")}, changes.Input); err != nil {
		t.Fatal("converted changes are not executable", err)
	}
	for _, raw := range []string{`{"bindings":[],"observability":null}`, `{"bindings":[],"observability":{"enabled":true}}`} {
		input, err := PrepareWorkerSnapshotChanges([]byte(`{"bindings":[],"observability":{"enabled":false}}`), []byte(raw), WorkerSnapshotReferences{})
		if err != nil || !input.Input.ScriptSettings.Observability.Present || input.Input.ScriptSettings.Observability.Null != strings.Contains(raw, ":null") {
			t.Fatal("root null lost", err, input)
		}
	}
	if _, err := PrepareWorkerSnapshotChanges([]byte(`{"bindings":[],"observability":{"enabled":true}}`), []byte(`{"bindings":[]}`), WorkerSnapshotReferences{}); err == nil {
		t.Fatal("unrepresentable omission silently changed to null")
	}
}
