package cloudflareapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerCompatibilityUpdateIsExplicitAndVerified(t *testing.T) {
	state := updateFixture()
	input := WorkerUpdateInput{Compatibility: &WorkerCompatibility{Date: "2024-02-29", Flags: []string{}}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	if string(plan.metadata["compatibility_date"]) != `"2024-02-29"` || string(plan.metadata["compatibility_flags"]) != `[]` {
		t.Fatal("explicit date/empty flags were not applied")
	}
	for _, key := range []string{"logpush", "tags", "limits", "placement", "observability", "tail_consumers", "usage_model"} {
		if string(plan.metadata[key]) == "" {
			t.Fatalf("unselected configuration was lost: %s", key)
		}
	}
	mutations := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutations++
		if r.Method != http.MethodPut || r.URL.Query().Get("bindings_inherit") != "strict" {
			t.Error("compatibility update bypassed existing atomic upload")
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		part, _ := reader.NextPart()
		var metadata map[string]json.RawMessage
		if json.NewDecoder(part).Decode(&metadata) != nil || string(metadata["compatibility_date"]) != `"2024-02-29"` || string(metadata["compatibility_flags"]) != `[]` || string(metadata["keep_assets"]) != "true" {
			t.Fatal("compatibility/asset settings not uploaded")
		}
		_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	if err := client.UploadWorkerUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); err != nil || mutations != 1 {
		t.Fatalf("single upload: %v %d", err, mutations)
	}
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("old compatibility settings matched updated plan")
	}
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &settings)
	settings["compatibility_date"] = json.RawMessage(`"2024-02-29"`)
	settings["compatibility_flags"] = json.RawMessage(`[]`)
	state.Worker.Settings, _ = json.Marshal(settings)
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("updated compatibility settings did not verify")
	}
	settings["compatibility_flags"] = json.RawMessage(`["nodejs_compat"]`)
	state.Worker.Settings, _ = json.Marshal(settings)
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("compatibility flag drift was hidden")
	}
}

func TestWorkerCompatibilityValidation(t *testing.T) {
	for _, value := range []WorkerCompatibility{
		{Date: ""}, {Date: "1999-01-01"}, {Date: "2025-02-29"},
		{Date: "2024-02-29", Flags: []string{"bad flag"}},
		{Date: "2024-02-29", Flags: []string{"nodejs_compat", "nodejs_compat"}},
		{Date: "2024-02-29", Flags: make([]string, 33)},
	} {
		if ValidateWorkerUpdate(WorkerUpdateInput{Compatibility: &value}) == nil {
			t.Fatalf("invalid compatibility accepted: %+v", value)
		}
	}
	value := WorkerCompatibility{Date: "2024-02-29"}
	plan, err := PrepareWorkerUpdate(updateFixture(), WorkerUpdateInput{Compatibility: &value})
	if err != nil || string(plan.metadata["compatibility_flags"]) != "[]" {
		t.Fatalf("nil flags did not explicitly clear: %v", err)
	}
}
