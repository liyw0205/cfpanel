package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPagesConfigPlanPreservesUnknownSettingsAndSecretValues(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	configs := map[string]any{"production": map[string]any{"env_vars": map[string]any{"PROD": map[string]string{"type": "plain_text", "value": "production"}}}, "preview": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text"}, "EMPTY": map[string]string{"type": "plain_text", "value": ""}}, "custom": true, "wrangler_config_hash": ""}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "project-1", "name": "fixture", "production_branch": "main", "uses_functions": false, "source": nil, "deployment_configs": configs}})
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	read := func() PagesProject {
		t.Helper()
		project, err := client.ReadPagesProject(context.Background(), "fixture", accountID, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	project := read()
	value := "new-secret"
	plan, err := PlanPagesConfig(project, PagesConfigChange{Environment: "preview", Variables: []PagesVariableChange{{Name: "SECRET", Type: "secret_text", Action: "set", Value: &value}}})
	if err != nil || !plan.SecretWrite {
		t.Fatal("missing-value Secret is not editable", err)
	}
	data, _ := json.Marshal(plan.body)
	if !strings.Contains(string(data), value) || strings.Contains(string(data), "production") || strings.Contains(string(data), "custom") || strings.Contains(string(data), "EMPTY") {
		t.Fatal("not a minimal PATCH", string(data))
	}
	preview := configs["preview"].(map[string]any)
	preview["env_vars"].(map[string]any)["SECRET"] = map[string]string{"type": "secret_text", "value": "opaque-ciphertext"}
	if PagesConfigFingerprint(read()) != plan.Fingerprint {
		t.Fatal("ciphertext treated as plaintext evidence")
	}
	configs["production"].(map[string]any)["custom"] = true
	if PagesConfigFingerprint(read()) == plan.Fingerprint {
		t.Fatal("other environment drift ignored")
	}
	delete(configs["production"].(map[string]any), "custom")
	preview["wrangler_config_hash"] = "hash"
	date := "2026-12-08"
	if _, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "preview", CompatibilityDate: &date}); err == nil {
		t.Fatal("Wrangler date editable")
	}
	preview["wrangler_config_hash"] = ""
	preview["always_use_latest_compatibility_date"], preview["compatibility_date"] = true, "2026-12-07"
	before := PagesConfigFingerprint(read())
	preview["compatibility_date"] = "2026-12-08"
	if before != PagesConfigFingerprint(read()) {
		t.Fatal("automatically advancing date prevents recovery")
	}
	view := PagesConfigView(project)
	for _, item := range view.Environments["preview"].Variables {
		if item.Type == "secret_text" && item.Value != nil {
			t.Fatal("Secret exposed in editor")
		}
		if item.Name == "EMPTY" && (item.Value == nil || *item.Value != "") {
			t.Fatal("empty plaintext missing from editor")
		}
	}
	for _, item := range project.Environments["preview"].Variables {
		if item.Value != nil {
			t.Fatal("editor mutated cached summary")
		}
	}
}

func TestPagesConfigValidation(t *testing.T) {
	empty, value, date, flags := "", "text", "2026-02-30", []string{"nodejs_compat", "nodejs_compat"}
	for _, change := range []PagesConfigChange{
		{Environment: "other", Variables: []PagesVariableChange{{Name: "A", Action: "delete"}}},
		{Environment: "preview"},
		{Environment: "preview", CompatibilityDate: &date},
		{Environment: "preview", CompatibilityFlags: &flags},
		{Environment: "preview", Variables: []PagesVariableChange{{Name: "A", Action: "set", Type: "plain_text"}}},
		{Environment: "preview", Variables: []PagesVariableChange{{Name: "A", Action: "delete", Value: &value}}},
		{Environment: "preview", Variables: []PagesVariableChange{{Name: "A", Action: "delete"}, {Name: "A", Action: "set", Type: "secret_text", Value: &value}}},
	} {
		if ValidatePagesConfig(change) == nil {
			t.Fatal("invalid configuration accepted", change)
		}
	}
	if err := ValidatePagesConfig(PagesConfigChange{Environment: "preview", Variables: []PagesVariableChange{{Name: "A", Action: "set", Type: "plain_text", Value: &empty}}}); err != nil {
		t.Fatal("explicit empty value rejected", err)
	}
}
