package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
	"unicode/utf8"
)

var ErrPagesConfig = errors.New("Pages 环境配置无效，请检查变量、兼容设置和 Wrangler 管理状态")

type PagesVariableChange struct {
	Name   string  `json:"name"`
	Action string  `json:"action"`
	Type   string  `json:"type,omitempty"`
	Value  *string `json:"value,omitempty"`
}

type PagesConfigChange struct {
	Environment        string                 `json:"environment"`
	Variables          []PagesVariableChange  `json:"variables"`
	Resources          []WorkerResourceChange `json:"resources,omitempty"`
	Services           []WorkerServiceChange  `json:"services,omitempty"`
	CompatibilityDate  *string                `json:"compatibilityDate,omitempty"`
	CompatibilityFlags *[]string              `json:"compatibilityFlags,omitempty"`
	AlwaysUseLatest    *bool                  `json:"alwaysUseLatest,omitempty"`
	Build              *PagesBuildChange      `json:"build,omitempty"`
}

func ValidatePagesConfig(change PagesConfigChange) error {
	if change.Build != nil {
		if change.Environment != "production" || len(change.Variables) > 0 || len(change.Resources) > 0 || len(change.Services) > 0 || change.CompatibilityDate != nil || change.CompatibilityFlags != nil || change.AlwaysUseLatest != nil {
			return ErrPagesConfig
		}
		return ValidatePagesBuild(*change.Build)
	}
	if change.Environment != "production" && change.Environment != "preview" || len(change.Variables)+len(change.Resources)+len(change.Services) > 100 || len(change.Variables) == 0 && len(change.Resources) == 0 && len(change.Services) == 0 && change.CompatibilityDate == nil && change.CompatibilityFlags == nil && change.AlwaysUseLatest == nil {
		return ErrPagesConfig
	}
	seen, size := map[string]bool{}, 0
	for _, item := range change.Variables {
		if !ValidWorkerBindingName(item.Name) || seen[item.Name] || item.Action != "set" && item.Action != "delete" {
			return ErrPagesConfig
		}
		seen[item.Name] = true
		if item.Action == "set" {
			if item.Type != "plain_text" && item.Type != "secret_text" || item.Value == nil || !utf8.ValidString(*item.Value) || len(*item.Value) > 16<<10 {
				return ErrPagesConfig
			}
			size += len(*item.Value)
		} else if item.Value != nil || item.Type != "" {
			return ErrPagesConfig
		}
	}
	for _, item := range change.Resources {
		if !ValidWorkerBindingName(item.Name) || seen[item.Name] || !IsWorkerResource(item.Type) || item.Action != "set" && item.Action != "delete" || item.Action == "set" && !ValidResourceReference(item.Type, item.Resource, item.Jurisdiction) || item.Action == "delete" && (item.Resource != "" || item.Jurisdiction != "") {
			return ErrPagesConfig
		}
		seen[item.Name] = true
	}
	for _, item := range change.Services {
		if !ValidWorkerBindingName(item.Name) || seen[item.Name] || item.Action != "set" && item.Action != "delete" || item.Action == "set" && !ValidWorkerService(item.Service, item.Entrypoint) || item.Action == "delete" && (item.Service != "" || item.Entrypoint != "") {
			return ErrPagesConfig
		}
		seen[item.Name] = true
	}
	if size > 128<<10 {
		return ErrPagesConfig
	}
	if change.CompatibilityDate != nil {
		if !workerCompatibilityDatePattern.MatchString(*change.CompatibilityDate) {
			return ErrPagesConfig
		}
		if _, err := time.Parse("2006-01-02", *change.CompatibilityDate); err != nil {
			return ErrPagesConfig
		}
	}
	if change.CompatibilityFlags != nil {
		if *change.CompatibilityFlags == nil || len(*change.CompatibilityFlags) > 32 {
			return ErrPagesConfig
		}
		seen := map[string]bool{}
		for _, flag := range *change.CompatibilityFlags {
			if !workerCompatibilityFlagPattern.MatchString(flag) || seen[flag] {
				return ErrPagesConfig
			}
			seen[flag] = true
		}
	}
	return nil
}

func pagesConfigDocument(project PagesProject) (map[string]any, error) {
	var configs map[string]any
	decoder := json.NewDecoder(bytes.NewReader(project.raw["deployment_configs"]))
	decoder.UseNumber()
	if decoder.Decode(&configs) != nil {
		return nil, ErrPagesConfig
	}
	var source any
	decoder = json.NewDecoder(bytes.NewReader(project.raw["source"]))
	decoder.UseNumber()
	_ = decoder.Decode(&source)
	return map[string]any{"id": project.ID, "name": project.Name, "branch": project.ProductionBranch, "source": source, "configs": configs}, nil
}

// Secret ciphertext/masks are not evidence of a submitted plaintext value.
func pagesConfigDigest(document map[string]any, resources bool, services ...bool) string {
	if build, ok := document["build"].(map[string]any); ok {
		for _, key := range []string{"build_command", "root_dir", "destination_dir", "web_analytics_tag", "web_analytics_token", "build_caching"} {
			if build[key] == nil || build[key] == "" {
				delete(build, key)
			}
		}
	}
	for _, config := range document["configs"].(map[string]any) {
		env, ok := config.(map[string]any)
		if !ok {
			continue
		}
		if len(services) > 0 && services[0] {
			normalizePagesServices(env)
		}
		if resources {
			for _, key := range []string{"kv_namespaces", "d1_databases", "r2_buckets"} {
				bindings, ok := env[key].(map[string]any)
				if ok && len(bindings) == 0 {
					delete(env, key)
				}
				if key == "r2_buckets" {
					for _, raw := range bindings {
						if fields, ok := raw.(map[string]any); ok && (fields["jurisdiction"] == nil || fields["jurisdiction"] == "" || fields["jurisdiction"] == "default") {
							delete(fields, "jurisdiction")
						}
					}
				}
			}
		}
		vars, _ := env["env_vars"].(map[string]any)
		if env["always_use_latest_compatibility_date"] == true {
			delete(env, "compatibility_date")
		}
		if len(vars) == 0 {
			delete(env, "env_vars")
		}
		for _, raw := range vars {
			if item, ok := raw.(map[string]any); ok && item["type"] == "secret_text" {
				delete(item, "value")
			}
		}
	}
	return workerDigest(document)
}

func PagesConfigFingerprint(project PagesProject, resources ...bool) string {
	document, err := pagesConfigDocument(project)
	if err != nil {
		return ""
	}
	if len(resources) > 1 && resources[1] {
		build, ok := pagesBuildDocument(project)
		if !ok {
			return ""
		}
		document["build"] = build
	}
	return pagesConfigDigest(document, len(resources) > 0 && resources[0], len(resources) > 2 && resources[2])
}

func PagesConfigView(project PagesProject) PagesProject {
	document, err := pagesConfigDocument(project)
	if err != nil {
		return project
	}
	environments := project.Environments
	project.Environments = map[string]PagesEnvironment{}
	for key, env := range environments {
		config, _ := document["configs"].(map[string]any)[key].(map[string]any)
		vars, _ := config["env_vars"].(map[string]any)
		env.Variables = append([]PagesVariable{}, env.Variables...)
		for index := range env.Variables {
			item := &env.Variables[index]
			if item.Type != "plain_text" {
				continue
			}
			fields, _ := vars[item.Name].(map[string]any)
			if value, ok := fields["value"].(string); ok {
				item.Value = &value
			}
		}
		project.Environments[key] = env
	}
	return project
}

type PagesConfigPlan struct {
	Fingerprint   string
	SecretWrite   bool
	ResourceWrite bool
	ServiceWrite  bool
	BuildWrite    bool
	Resources     []UploadBinding
	Services      []UploadBinding
	body          map[string]any
}

func PlanPagesConfig(project PagesProject, change PagesConfigChange) (PagesConfigPlan, error) {
	if err := ValidatePagesConfig(change); err != nil {
		return PagesConfigPlan{}, err
	}
	if change.Build != nil {
		return planPagesBuild(project, *change.Build)
	}
	document, err := pagesConfigDocument(project)
	if err != nil {
		return PagesConfigPlan{}, err
	}
	config, ok := document["configs"].(map[string]any)[change.Environment].(map[string]any)
	if !ok {
		return PagesConfigPlan{}, ErrPagesConfig
	}
	env := project.Environments[change.Environment]
	if hash, exists := config["wrangler_config_hash"]; exists && hash != nil {
		if _, ok := hash.(string); !ok {
			return PagesConfigPlan{}, ErrPagesConfig
		}
	}
	if env.WranglerManaged && (len(change.Resources) > 0 || change.CompatibilityDate != nil || change.CompatibilityFlags != nil || change.AlwaysUseLatest != nil) {
		return PagesConfigPlan{}, ErrPagesConfig
	}
	patch, variables := map[string]any{}, map[string]any{}
	vars, _ := config["env_vars"].(map[string]any)
	if vars == nil {
		vars = map[string]any{}
	}
	known := map[string]PagesVariable{}
	for _, item := range env.Variables {
		known[item.Name] = item
	}
	plan := PagesConfigPlan{}
	for _, item := range change.Variables {
		previous, exists := known[item.Name]
		if exists && !previous.Editable || !exists && item.Action == "delete" || env.WranglerManaged && item.Action == "set" && item.Type != "secret_text" {
			return PagesConfigPlan{}, ErrPagesConfig
		}
		if pagesBindingConflict(config, "env_vars", item.Name) {
			return PagesConfigPlan{}, ErrPagesConfig
		}
		if item.Action == "delete" {
			variables[item.Name] = nil
			delete(vars, item.Name)
		} else {
			variables[item.Name] = map[string]any{"type": item.Type, "value": *item.Value}
			vars[item.Name] = map[string]any{"type": item.Type, "value": *item.Value}
			plan.SecretWrite = plan.SecretWrite || item.Type == "secret_text"
		}
	}
	if len(variables) > 0 {
		patch["env_vars"], config["env_vars"] = variables, vars
	}
	resources := map[string]WorkerBinding{}
	for _, item := range env.Resources {
		resources[item.Name] = item
	}
	for _, item := range change.Resources {
		key := pagesResourceKey(item.Type)
		previous, exists := resources[item.Name]
		if exists && (!previous.ResourceEditable || previous.Type != item.Type) || !exists && item.Action == "delete" || pagesBindingConflict(config, key, item.Name) {
			return PagesConfigPlan{}, ErrPagesConfig
		}
		bindings, ok := config[key].(map[string]any)
		if !ok {
			if config[key] != nil {
				return PagesConfigPlan{}, ErrPagesConfig
			}
			bindings = map[string]any{}
		}
		changes, _ := patch[key].(map[string]any)
		if changes == nil {
			changes = map[string]any{}
		}
		if item.Action == "delete" {
			changes[item.Name] = nil
			delete(bindings, item.Name)
		} else {
			fields := pagesResourceFields(item)
			changes[item.Name], bindings[item.Name] = fields, pagesResourceFields(item)
			plan.Resources = append(plan.Resources, UploadBinding{Name: item.Name, Type: item.Type, Resource: item.Resource, Jurisdiction: item.Jurisdiction})
		}
		patch[key], config[key] = changes, bindings
	}
	plan.ResourceWrite = len(change.Resources) > 0
	if err := planPagesServices(config, patch, env, change.Services, &plan); err != nil {
		return PagesConfigPlan{}, err
	}
	if change.CompatibilityDate != nil {
		patch["compatibility_date"], config["compatibility_date"] = *change.CompatibilityDate, *change.CompatibilityDate
	}
	if change.CompatibilityFlags != nil {
		patch["compatibility_flags"], config["compatibility_flags"] = *change.CompatibilityFlags, *change.CompatibilityFlags
	}
	if change.AlwaysUseLatest != nil {
		patch["always_use_latest_compatibility_date"], config["always_use_latest_compatibility_date"] = *change.AlwaysUseLatest, *change.AlwaysUseLatest
	}
	if value, ok := config["wrangler_config_hash"]; ok {
		patch["wrangler_config_hash"] = value
	}
	plan.body = map[string]any{"deployment_configs": map[string]any{change.Environment: patch}}
	plan.Fingerprint = pagesConfigDigest(document, plan.ResourceWrite, plan.ServiceWrite)
	return plan, nil
}

func (c *Client) ChangePagesConfig(ctx context.Context, token, accountID, name, projectID string, plan PagesConfigPlan) error {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || plan.body == nil {
		return ErrPagesConfig
	}
	var result struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_, err = c.JSON(ctx, token, http.MethodPatch, endpoint, plan.body, &result)
	if err != nil {
		return err
	}
	if result.ID != projectID || result.Name != name {
		return &Error{Status: 200}
	}
	return nil
}
