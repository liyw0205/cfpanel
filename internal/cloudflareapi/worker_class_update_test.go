package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerUpdateAddsSQLiteClassToExistingWorker(t *testing.T) {
	var input WorkerUpdateInput
	if err := json.Unmarshal([]byte(`{"durableObjectClasses":[{"name":"ROOM","className":"Room"}]}`), &input); err != nil {
		t.Fatal(err)
	}
	state := updateFixture()
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatalf("existing Worker cannot add a SQLite class: %v", err)
	}
	var exports map[string]WorkerLiveExport
	if json.Unmarshal(plan.metadata["exports"], &exports) != nil || exports["Room"].Storage != "sqlite" {
		t.Fatal("new class declaration missing")
	}
	bindings, err := workerRawBindings(plan.metadata["bindings"])
	if err != nil || !strings.Contains(string(bindings["ROOM"]), `"class_name":"Room"`) || strings.Contains(string(bindings["ROOM"]), "namespace_id") {
		t.Fatal("new class local binding missing", err)
	}
}

func TestWorkerClassUpdateRejectsConflictsAndLimits(t *testing.T) {
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "Room"}}
	for _, input := range []WorkerUpdateInput{
		{DurableObjectClasses: classes, Bindings: []WorkerBindingChange{{Name: "ROOM", Action: "set", Type: "plain_text"}}},
		{DurableObjectClasses: classes, Resources: []WorkerResourceChange{{Name: "ROOM", Action: "set", Type: "kv_namespace", Resource: "fixture"}}},
		{DurableObjectClasses: classes, Services: []WorkerServiceChange{{Name: "ROOM", Action: "set", Service: "other"}}},
		{DurableObjectClasses: classes, DurableObjects: []WorkerDurableObjectChange{{Name: "ROOM", Action: "delete"}}},
		{DurableObjectClasses: append(classes, classes...)},
	} {
		if ValidateWorkerUpdate(input) == nil {
			t.Fatal("conflicting class addition accepted", input)
		}
	}
	for _, state := range []WorkerEditState{
		withWorkerExports(t, updateFixture(), `{"Room":{"type":"worker"}}`),
		withWorkerExports(t, updateFixture(), `{"Room":{"type":"durable-object","storage":"legacy-kv"}}`),
	} {
		if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjectClasses: classes}); err == nil {
			t.Fatal("existing export overwritten")
		}
	}
	if _, err := PrepareWorkerUpdate(updateFixture(), WorkerUpdateInput{DurableObjectClasses: []WorkerDurableObjectClass{{Name: "MODE", ClassName: "Room"}}, Bindings: []WorkerBindingChange{{Name: "MODE", Action: "delete"}}}); err == nil {
		t.Fatal("deleted original binding was silently replaced")
	}
	exports := map[string]WorkerLiveExport{}
	for i := range 100 {
		exports[fmt.Sprintf("Entry%d", i)] = WorkerLiveExport{Type: "worker"}
	}
	raw, _ := json.Marshal(exports)
	if _, err := PrepareWorkerUpdate(withWorkerExports(t, updateFixture(), string(raw)), WorkerUpdateInput{DurableObjectClasses: classes}); err == nil {
		t.Fatal("merged export count over 100 accepted")
	}
	state := updateFixture()
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &fields)
	bindings := []map[string]string{}
	for i := range 100 {
		bindings = append(bindings, map[string]string{"name": fmt.Sprintf("B%d", i), "type": "plain_text", "text": "keep"})
	}
	fields["bindings"], _ = json.Marshal(bindings)
	state.Worker.Settings, _ = json.Marshal(fields)
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjectClasses: classes}); err == nil {
		t.Fatal("full binding count over 100 accepted")
	}
	bindings[0] = map[string]string{"name": "EXISTING", "type": "durable_object_namespace", "class_name": "Room", "namespace_id": strings.Repeat("a", 32)}
	fields["bindings"], _ = json.Marshal(bindings[:1])
	state.Worker.Settings, _ = json.Marshal(fields)
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjectClasses: classes}); err == nil {
		t.Fatal("existing local class without exports was taken over")
	}
}

func TestWorkerClassUpdateDigestIsLocalToAddedBindings(t *testing.T) {
	state := withWorkerExports(t, updateFixture(), `{"OldRoom":{"type":"durable-object","storage":"legacy-kv"},"default":{"type":"worker","cache":{"enabled":false}}}`)
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "Room"}}
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{DurableObjectClasses: classes})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &fields)
	bindings, _ := workerRawBindings(fields["bindings"])
	bindings["ROOM"] = json.RawMessage(`{"name":"ROOM","type":"durable_object_namespace","class_name":"Room","script_name":"fixture","namespace_id":"` + strings.Repeat("a", 32) + `"}`)
	items := []json.RawMessage{}
	for _, raw := range bindings {
		items = append(items, raw)
	}
	fields["bindings"], _ = json.Marshal(items)
	fields["exports"] = json.RawMessage(`{"Room":{"type":"durable-object","state":"created","storage":"sqlite"},"OldRoom":{"type":"durable-object","storage":"legacy-kv"},"default":{"type":"worker","cache":{"enabled":false}}}`)
	state.Worker.Settings, _ = json.Marshal(fields)
	if !WorkerClassUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256, classes) {
		t.Fatal("resolved new ID and local script alias did not verify")
	}
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("shared settings digest was loosened")
	}
	original := string(state.Worker.Settings)
	for _, change := range [][2]string{
		{`"script_name":"fixture"`, `"script_name":"other"`},
		{`"class_name":"Room"`, `"class_name":"Other"`},
		{`"storage":"sqlite"`, `"storage":"legacy-kv"`},
		{`"enabled":false`, `"enabled":true`},
		{`"type":"durable_object_namespace"`, `"type":"durable_object_namespace","future":true`},
		{`"namespace_id":"kv-fixture"`, `"namespace_id":"changed"`},
	} {
		state.Worker.Settings = json.RawMessage(strings.Replace(original, change[0], change[1], 1))
		if WorkerClassUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256, classes) {
			t.Fatal("unrelated/full-settings drift hidden", change)
		}
	}
}

func TestWorkerClassUpdatePreflightRejectsUndeclaredNamespaceAndAssetWindowDrift(t *testing.T) {
	exports := map[string]WorkerLiveExport{"Room": {Type: "durable-object", Storage: "sqlite"}}
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "Room"}}
	items := []WorkerNamespace{{ID: strings.Repeat("a", 32), Script: "other", Class: "Room", UseSQLite: true}}
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/durable_objects/namespaces") {
			t.Error("class preflight mutated remote resources")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	ctx := context.Background()
	expected, err := client.ReadWorkerClassUpdateNamespaces(ctx, "fixture", strings.Repeat("c", 32), "fixture", exports, classes)
	if err != nil || len(expected) != 0 || reads != 1 {
		t.Fatal("empty original exports skipped complete preflight or unrelated class was rejected", err)
	}
	items = append(items, WorkerNamespace{ID: strings.Repeat("b", 32), Script: "fixture", Class: "Room", UseSQLite: true})
	if err := client.VerifyWorkerClassUpdateNamespaces(ctx, "fixture", strings.Repeat("c", 32), Worker{Name: "fixture"}, exports, classes, expected, true); err == nil || reads != 2 {
		t.Fatal("namespace created during asset upload was taken over", err)
	}
}
