package cloudflareapi

import (
	"encoding/json"
	"testing"
)

func TestWorkerConfigurationPreviewSupportedShapes(t *testing.T) {
	for _, item := range []struct {
		key, raw string
		editable bool
	}{
		{"compatibility_date", `"2026-12-10"`, true}, {"compatibility_date", `null`, false},
		{"compatibility_flags", `["nodejs_compat"]`, true}, {"compatibility_flags", `["bad flag"]`, false},
		{"logpush", `true`, true}, {"logpush", `null`, false}, {"tags", `["tag"]`, true}, {"tags", `[1]`, false},
		{"tail_consumers", `[{"service":"logger","future":true}]`, false},
		{"streaming_tail_consumers", `[{"service":"logger"}]`, true}, {"streaming_tail_consumers", `[{"service":"logger","environment":"prod"}]`, false},
		{"observability", `{"enabled":true,"logs":{"enabled":true,"invocation_logs":true}}`, true},
		{"observability", `{"enabled":true,"logs":{"enabled":true,"invocation_logs":true,"future":true}}`, false},
		{"future", `{}`, false},
	} {
		if got := WorkerSnapshotSettingEditable(item.key, json.RawMessage(item.raw)); got != item.editable {
			t.Errorf("%s %s: %t", item.key, item.raw, got)
		}
	}
	for _, item := range []struct {
		raw      string
		editable bool
	}{
		{`{"name":"A","type":"plain_text","text":""}`, true}, {`{"name":"A","type":"plain_text","text":null}`, false},
		{`{"name":"A","type":"plain_text","text":"value","future":true}`, false},
		{`{"name":"A","type":"json","json":{"n":9007199254740993}}`, true},
		{`{"name":"A","type":"secret_text"}`, false}, {`{"name":"A","type":"future"}`, false},
		{`{"name":"A","type":"service","service":"logger","future":true}`, false},
	} {
		if got := WorkerSnapshotBindingEditable(json.RawMessage(item.raw)); got != item.editable {
			t.Errorf("%s: %t", item.raw, got)
		}
	}
}
