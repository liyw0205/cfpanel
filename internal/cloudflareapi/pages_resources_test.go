package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPagesResourcePlanIsolationAndNormalization(t *testing.T) {
	kv, db := strings.Repeat("b", 32), "445e2955-951a-43f8-a35b-a4d0c8138f63"
	preview := map[string]any{
		"env_vars":      map[string]any{"KEEP": map[string]any{"type": "plain_text", "value": "keep"}},
		"kv_namespaces": map[string]any{"KV": map[string]any{"namespace_id": kv}, "EXT": map[string]any{"namespace_id": kv, "future": true}},
		"r2_buckets":    map[string]any{"BUCKET": map[string]any{"name": "old-bucket", "jurisdiction": "eu"}},
		"custom":        map[string]any{"future": true}, "wrangler_config_hash": "",
	}
	production := map[string]any{"kv_namespaces": map[string]any{"PROD": map[string]any{"namespace_id": kv}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "project-1", "name": "fixture", "production_branch": "main", "uses_functions": true, "source": nil, "deployment_configs": map[string]any{"preview": preview, "production": production}}})
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	read := func() PagesProject {
		t.Helper()
		project, err := client.ReadPagesProject(context.Background(), "fixture", strings.Repeat("a", 32), "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	project := read()
	for _, item := range project.Environments["preview"].Resources {
		if item.ResourceEditable == (item.Name == "EXT") {
			t.Fatal("extension editability incorrect", item)
		}
	}
	value := "new-value"
	change := PagesConfigChange{Environment: "preview", Variables: []PagesVariableChange{{Name: "NEW", Action: "set", Type: "plain_text", Value: &value}}, Resources: []WorkerResourceChange{
		{Name: "KV", Action: "delete", Type: "kv_namespace"}, {Name: "DB", Action: "set", Type: "d1", Resource: db}, {Name: "BUCKET", Action: "set", Type: "r2_bucket", Resource: "new-bucket"},
	}}
	plan, err := PlanPagesConfig(project, change)
	if err != nil || !plan.ResourceWrite || len(plan.Resources) != 2 {
		t.Fatal("invalid resource plan", err, plan)
	}
	patch := plan.body["deployment_configs"].(map[string]any)
	if len(patch) != 1 || patch["production"] != nil {
		t.Fatal("environment isolation lost", patch)
	}
	fields := patch["preview"].(map[string]any)
	if fields["kv_namespaces"].(map[string]any)["KV"] != nil || len(fields["kv_namespaces"].(map[string]any)) != 1 || fields["custom"] != nil {
		t.Fatal("not a minimal resource PATCH", fields)
	}
	r2 := fields["r2_buckets"].(map[string]any)["BUCKET"].(map[string]any)
	if scope, exists := r2["jurisdiction"]; !exists || scope != nil {
		t.Fatal("old jurisdiction not explicitly cleared", r2)
	}
	for _, key := range []string{"env_vars", "kv_namespaces", "d1_databases", "r2_buckets"} {
		changes, ok := fields[key].(map[string]any)
		if !ok {
			continue
		}
		bindings, _ := preview[key].(map[string]any)
		if bindings == nil {
			bindings = map[string]any{}
			preview[key] = bindings
		}
		for name, value := range changes {
			if value == nil {
				delete(bindings, name)
			} else {
				bindings[name] = value
			}
		}
	}
	delete(preview["r2_buckets"].(map[string]any)["BUCKET"].(map[string]any), "jurisdiction")
	if PagesConfigFingerprint(read(), true) != plan.Fingerprint {
		t.Fatal("default scope normalization failed")
	}
	if !reflect.DeepEqual(production, map[string]any{"kv_namespaces": map[string]any{"PROD": map[string]any{"namespace_id": kv}}}) || preview["kv_namespaces"].(map[string]any)["EXT"] == nil {
		t.Fatal("untouched binding lost")
	}
	plan, err = PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", Resources: []WorkerResourceChange{{Name: "DB", Action: "delete", Type: "d1"}}})
	if err != nil {
		t.Fatal(err)
	}
	delete(preview, "d1_databases")
	if PagesConfigFingerprint(read(), true) != plan.Fingerprint {
		t.Fatal("last binding removal did not normalize omitted map")
	}
	// Existing record-10 intents keep their original digest, including empty maps.
	before := PagesConfigFingerprint(read())
	preview["d1_databases"] = map[string]any{}
	if before == PagesConfigFingerprint(read()) {
		t.Fatal("legacy digest changed")
	}
	preview["custom"] = map[string]any{"future": "changed"}
	if PagesConfigFingerprint(read(), true) == plan.Fingerprint {
		t.Fatal("unknown drift ignored")
	}
}

func TestPagesResourceValidationAndProtectedBindings(t *testing.T) {
	kv := strings.Repeat("b", 32)
	config := map[string]any{"env_vars": map[string]any{"VAR": map[string]any{"type": "plain_text", "value": "value"}}, "kv_namespaces": map[string]any{"KV": map[string]any{"namespace_id": kv}, "EXT": map[string]any{"namespace_id": kv, "future": true}}, "services": map[string]any{"SERVICE": map[string]any{"service": "other"}}}
	raw, _ := json.Marshal(map[string]any{"preview": config, "production": map[string]any{}})
	project := PagesProject{ID: "project-1", raw: map[string]json.RawMessage{"deployment_configs": raw}, Environments: map[string]PagesEnvironment{"preview": {Resources: []WorkerBinding{{Name: "KV", Type: "kv_namespace", Resource: kv, ResourceEditable: true}, {Name: "EXT", Type: "kv_namespace"}}}}}
	for _, resource := range []WorkerResourceChange{
		{Name: "VAR", Type: "kv_namespace", Action: "set", Resource: kv},
		{Name: "SERVICE", Type: "kv_namespace", Action: "set", Resource: kv},
		{Name: "EXT", Type: "kv_namespace", Action: "delete"},
		{Name: "KV", Type: "r2_bucket", Action: "set", Resource: "new-bucket"},
		{Name: "ABSENT", Type: "kv_namespace", Action: "delete"},
		{Name: "NEW", Type: "kv_namespace", Action: "delete", Resource: kv},
		{Name: "NEW", Type: "kv_namespace", Action: "set", Resource: "invalid"},
	} {
		if _, err := PlanPagesConfig(project, PagesConfigChange{Environment: "preview", Resources: []WorkerResourceChange{resource}}); err == nil {
			t.Fatal("invalid resource accepted", resource)
		}
	}
	value := "text"
	duplicate := PagesConfigChange{Environment: "preview", Variables: []PagesVariableChange{{Name: "NEW", Action: "set", Type: "plain_text", Value: &value}}, Resources: []WorkerResourceChange{{Name: "NEW", Type: "kv_namespace", Action: "set", Resource: kv}}}
	if ValidatePagesConfig(duplicate) == nil {
		t.Fatal("cross-kind duplicate accepted")
	}
	env := project.Environments["preview"]
	env.WranglerManaged = true
	project.Environments["preview"] = env
	if _, err := PlanPagesConfig(project, PagesConfigChange{Environment: "preview", Resources: []WorkerResourceChange{{Name: "KV", Type: "kv_namespace", Action: "delete"}}}); err == nil {
		t.Fatal("Wrangler binding editable")
	}
}
