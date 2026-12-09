package cloudflareapi

import (
	"encoding/json"
	"sort"
)

type PagesService struct {
	Name        string `json:"name"`
	Service     string `json:"service"`
	Entrypoint  string `json:"entrypoint,omitempty"`
	Environment string `json:"environment,omitempty"`
	Editable    bool   `json:"editable"`
}

func pagesServiceView(config map[string]json.RawMessage, wranglerManaged bool) []PagesService {
	items := []PagesService{}
	var bindings map[string]json.RawMessage
	_ = json.Unmarshal(config["services"], &bindings)
	for name, raw := range bindings {
		item := PagesService{Name: name}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		serviceOK := json.Unmarshal(fields["service"], &item.Service) == nil
		optional := func(key string, value *string) bool {
			return len(fields[key]) == 0 || string(fields[key]) == "null" || json.Unmarshal(fields[key], value) == nil
		}
		editable := serviceOK && optional("entrypoint", &item.Entrypoint) && optional("environment", &item.Environment)
		for key := range fields {
			editable = editable && (key == "service" || key == "entrypoint" || key == "environment")
		}
		item.Editable = !wranglerManaged && editable && ValidWorkerBindingName(name) && ValidWorkerService(item.Service, item.Entrypoint) && (item.Environment == "" || item.Environment == "production")
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func pagesServiceFields(item WorkerServiceChange) map[string]any {
	var entrypoint any
	if item.Entrypoint != "" {
		entrypoint = item.Entrypoint
	}
	return map[string]any{"service": item.Service, "environment": "production", "entrypoint": entrypoint}
}

func planPagesServices(config, patch map[string]any, env PagesEnvironment, changes []WorkerServiceChange, plan *PagesConfigPlan) error {
	if len(changes) == 0 {
		return nil
	}
	if env.WranglerManaged {
		return ErrPagesConfig
	}
	bindings, ok := config["services"].(map[string]any)
	if !ok {
		if config["services"] != nil {
			return ErrPagesConfig
		}
		bindings = map[string]any{}
	}
	known := map[string]PagesService{}
	for _, item := range env.Services {
		known[item.Name] = item
	}
	updated := map[string]any{}
	for _, item := range changes {
		previous, exists := known[item.Name]
		if exists && !previous.Editable || !exists && item.Action == "delete" || pagesBindingConflict(config, "services", item.Name) {
			return ErrPagesConfig
		}
		if item.Action == "delete" {
			updated[item.Name] = nil
			delete(bindings, item.Name)
		} else {
			updated[item.Name], bindings[item.Name] = pagesServiceFields(item), pagesServiceFields(item)
			plan.Services = append(plan.Services, UploadBinding{Name: item.Name, Type: "service", Service: item.Service, Entrypoint: item.Entrypoint})
		}
	}
	patch["services"], config["services"], plan.ServiceWrite = updated, bindings, true
	return nil
}

// Only new service intents normalize Cloudflare's equivalent default representations.
func normalizePagesServices(env map[string]any) {
	bindings, ok := env["services"].(map[string]any)
	if !ok {
		if env["services"] == nil {
			delete(env, "services")
		}
		return
	}
	if len(bindings) == 0 {
		delete(env, "services")
		return
	}
	for _, raw := range bindings {
		fields, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if fields["entrypoint"] == nil || fields["entrypoint"] == "" {
			delete(fields, "entrypoint")
		}
		if fields["environment"] == nil || fields["environment"] == "" || fields["environment"] == "production" {
			delete(fields, "environment")
		}
	}
}
