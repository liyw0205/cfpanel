package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPagesBuildPlanPreservesProjectAndOldConfigEvidence(t *testing.T) {
	build := map[string]any{"build_command": "npm run build", "root_dir": "/", "destination_dir": "dist", "build_caching": true, "web_analytics_tag": "analytics-tag", "web_analytics_token": "private-analytics"}
	source := map[string]any{"type": "github", "config": map[string]any{"owner": "fixture", "repo_name": "project", "production_deployments_enabled": false, "preview_deployment_setting": "custom"}}
	configs := map[string]any{"production": map[string]any{"custom": true}, "preview": map[string]any{"kv_namespaces": map[string]any{}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": "project-1", "name": "fixture", "production_branch": "main", "uses_functions": true, "source": source, "build_config": build, "deployment_configs": configs}})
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
	data, _ := json.Marshal(project)
	if project.Build == nil || !project.Build.Editable || project.Build.Repository != "fixture/project" || strings.Contains(string(data), "private-analytics") {
		t.Fatal("build view missing or exposed analytics", string(data))
	}
	command, output, caching := "npm run generate", "out", false
	change := PagesConfigChange{Environment: "production", Build: &PagesBuildChange{Command: &command, Output: &output, Caching: &caching}}
	plan, err := PlanPagesConfig(project, change)
	if err != nil || !plan.BuildWrite || plan.ResourceWrite || plan.SecretWrite {
		t.Fatal("build plan invalid", err)
	}
	patch, ok := plan.body["build_config"].(map[string]any)
	if !ok || len(plan.body) != 1 || patch["web_analytics_token"] != "private-analytics" || patch["root_dir"] != "/" || patch["build_caching"] != false {
		t.Fatal("build settings not preserved", plan.body)
	}
	oldConfig := PagesConfigFingerprint(project, true)
	build = patch
	updated := read()
	if updated.Fingerprint == project.Fingerprint || PagesConfigFingerprint(updated, false, true) != plan.Fingerprint || PagesConfigFingerprint(updated, true) != oldConfig {
		t.Fatal("build/legacy evidence incorrect")
	}
	build["root_dir"], build["build_caching"] = nil, nil
	empty := ""
	clear, err := PlanPagesConfig(read(), PagesConfigChange{Environment: "production", Build: &PagesBuildChange{Command: &empty}})
	if err != nil {
		t.Fatal(err)
	}
	cleared := clear.body["build_config"].(map[string]any)
	if value, exists := cleared["build_command"]; !exists || value != "" {
		t.Fatal("fingerprint normalization removed explicit empty command")
	}
	if value, exists := cleared["root_dir"]; !exists || value != "" || cleared["build_caching"] != nil {
		t.Fatal("nullable response generated invalid build PATCH")
	}
	build["custom_extension"] = true
	if read().Build.Editable {
		t.Fatal("unknown build extension editable")
	}
	if _, err := PlanPagesConfig(read(), change); err == nil {
		t.Fatal("unknown build extension overwritten")
	}
	delete(build, "custom_extension")
	source["type"] = "gitlab"
	if _, err := PlanPagesConfig(read(), change); err != nil {
		t.Fatal("GitLab rejected", err)
	}
	source["type"] = "direct_upload"
	if _, err := PlanPagesConfig(read(), change); err == nil {
		t.Fatal("direct upload build edited")
	}
}

func TestPagesBuildValidation(t *testing.T) {
	badPath, badCommand, empty := "../outside", "echo\x00bad", ""
	for _, change := range []PagesConfigChange{
		{Environment: "production", Build: &PagesBuildChange{}},
		{Environment: "preview", Build: &PagesBuildChange{Command: &empty}},
		{Environment: "production", Build: &PagesBuildChange{Root: &badPath}},
		{Environment: "production", Build: &PagesBuildChange{Command: &badCommand}},
		{Environment: "production", Build: &PagesBuildChange{Command: &empty}, Variables: []PagesVariableChange{{Name: "A", Action: "delete"}}},
	} {
		if ValidatePagesConfig(change) == nil {
			t.Fatal("invalid build accepted", change)
		}
	}
	if err := ValidatePagesConfig(PagesConfigChange{Environment: "production", Build: &PagesBuildChange{Command: &empty, Output: &empty}}); err != nil {
		t.Fatal("explicit empty build rejected", err)
	}
}
