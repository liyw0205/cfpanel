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

func TestPagesServicePlanProjectionMinimalPatchAndLegacyDigest(t *testing.T) {
	services := map[string]any{
		"API":    map[string]any{"service": "api", "environment": "production", "entrypoint": "Api"},
		"OLD":    map[string]any{"service": "old", "environment": "staging"},
		"EXT":    map[string]any{"service": "extended", "future": true},
		"BROKEN": map[string]any{"service": 42},
	}
	preview := map[string]any{"services": services, "env_vars": map[string]any{"SECRET": map[string]any{"type": "secret_text", "value": "secret-must-not-leak"}}, "kv_namespaces": map[string]any{"KV": map[string]any{"namespace_id": strings.Repeat("b", 32)}}, "durable_object_namespaces": map[string]any{"DO": map[string]any{"namespace_id": "opaque"}}}
	production := map[string]any{"services": map[string]any{"PROD": map[string]any{"service": "production-api"}}}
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
	for _, item := range project.Environments["preview"].Services {
		if item.Editable != (item.Name == "API") {
			t.Fatal("unsafe service projection", item)
		}
	}
	plan, err := PlanPagesConfig(project, PagesConfigChange{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "api-next"}}})
	if err != nil || !plan.ServiceWrite || plan.ResourceWrite || plan.SecretWrite || len(plan.Services) != 1 {
		t.Fatal(plan, err)
	}
	patch := plan.body["deployment_configs"].(map[string]any)["preview"].(map[string]any)
	want := map[string]any{"services": map[string]any{"API": map[string]any{"service": "api-next", "environment": "production", "entrypoint": nil}}}
	if !reflect.DeepEqual(patch, want) {
		t.Fatal("not a minimal service PATCH", patch)
	}
	data, _ := json.Marshal(plan.body)
	for _, value := range []string{"secret-must-not-leak", "OLD", "EXT", "BROKEN", "PROD", "KV", "DO"} {
		if strings.Contains(string(data), value) {
			t.Fatal("unchanged fields resubmitted", string(data))
		}
	}
	services["API"] = map[string]any{"service": "api-next"}
	if PagesConfigFingerprint(read(), false, false, true) != plan.Fingerprint {
		t.Fatal("default environment or cleared entrypoint did not reconcile")
	}
	legacy := PagesConfigFingerprint(read(), true, false)
	services["API"] = map[string]any{"service": "api-next", "environment": "production", "entrypoint": nil}
	if legacy == PagesConfigFingerprint(read(), true, false) || PagesConfigFingerprint(read(), false, false, true) != plan.Fingerprint {
		t.Fatal("legacy digest changed or new service normalization missing")
	}
	services["OLD"].(map[string]any)["environment"] = "other"
	if PagesConfigFingerprint(read(), false, false, true) == plan.Fingerprint {
		t.Fatal("legacy environment drift ignored")
	}
	for _, name := range []string{"OLD", "EXT", "BROKEN", "SECRET", "KV", "DO", "ABSENT"} {
		if _, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", Services: []WorkerServiceChange{{Name: name, Action: "delete"}}}); err == nil {
			t.Fatal("unsafe removal accepted", name)
		}
		if name != "ABSENT" {
			if _, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", Services: []WorkerServiceChange{{Name: name, Action: "set", Service: "api"}}}); err == nil {
				t.Fatal("cross-type or extension overwritten", name)
			}
		}
	}
	preview["wrangler_config_hash"] = "hash"
	if _, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", Services: []WorkerServiceChange{{Name: "NEW", Action: "set", Service: "api"}}}); err == nil {
		t.Fatal("Wrangler-managed service overwritten")
	}
	delete(preview, "wrangler_config_hash")
	preview["services"] = "invalid"
	if _, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", Services: []WorkerServiceChange{{Name: "NEW", Action: "set", Service: "api"}}}); err == nil {
		t.Fatal("malformed service map overwritten")
	}
}

func TestPagesServiceValidationRejectsMixedNamespacesAndDeleteTargets(t *testing.T) {
	value := "value"
	for _, change := range []PagesConfigChange{
		{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "../api"}}},
		{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "delete", Service: "api"}}},
		{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "delete", Entrypoint: "Api"}}},
		{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "api", Entrypoint: "invalid-entry"}}},
		{Environment: "preview", Services: []WorkerServiceChange{{Name: "API", Action: "set", Service: "api"}, {Name: "API", Action: "delete"}}},
		{Environment: "preview", Variables: []PagesVariableChange{{Name: "API", Action: "set", Type: "plain_text", Value: &value}}, Services: []WorkerServiceChange{{Name: "API", Action: "delete"}}},
		{Environment: "preview", Resources: []WorkerResourceChange{{Name: "API", Action: "delete", Type: "kv_namespace"}}, Services: []WorkerServiceChange{{Name: "API", Action: "delete"}}},
		{Environment: "production", Build: &PagesBuildChange{}, Services: []WorkerServiceChange{{Name: "API", Action: "delete"}}},
	} {
		if ValidatePagesConfig(change) == nil {
			t.Fatal("invalid service request accepted", change)
		}
	}
}
