package cloudflareapi

import (
	"encoding/json"
	"sort"
)

func pagesResourceKey(kind string) string {
	return map[string]string{"kv_namespace": "kv_namespaces", "d1": "d1_databases", "r2_bucket": "r2_buckets"}[kind]
}

func pagesBindingConflict(config map[string]any, own, name string) bool {
	for key, raw := range config {
		if key == own {
			continue
		}
		if bindings, ok := raw.(map[string]any); ok {
			if _, exists := bindings[name]; exists {
				return true
			}
		}
	}
	return false
}

func pagesResourceFields(item WorkerResourceChange) map[string]any {
	switch item.Type {
	case "kv_namespace":
		return map[string]any{"namespace_id": item.Resource}
	case "d1":
		return map[string]any{"id": item.Resource}
	default:
		var jurisdiction any
		if item.Jurisdiction != "" {
			jurisdiction = item.Jurisdiction
		}
		// Clear the old R2 scope explicitly when moving back to the default region.
		return map[string]any{"name": item.Resource, "jurisdiction": jurisdiction}
	}
}

func pagesResourceView(config map[string]json.RawMessage, wranglerManaged bool) []WorkerBinding {
	items := []WorkerBinding{}
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		var bindings map[string]json.RawMessage
		_ = json.Unmarshal(config[pagesResourceKey(kind)], &bindings)
		for name, raw := range bindings {
			item := WorkerBinding{Name: name, Type: kind}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(raw, &fields)
			field := map[string]string{"kv_namespace": "namespace_id", "d1": "id", "r2_bucket": "name"}[kind]
			_ = json.Unmarshal(fields[field], &item.Resource)
			editable := len(fields) == 1 && fields[field] != nil
			if kind == "r2_bucket" {
				scope := fields["jurisdiction"]
				validScope := len(scope) == 0 || string(scope) == "null" || json.Unmarshal(scope, &item.Jurisdiction) == nil
				if item.Jurisdiction == "default" {
					item.Jurisdiction = ""
				}
				editable = validScope && (editable || len(fields) == 2 && fields[field] != nil && scope != nil)
			}
			item.ResourceEditable = !wranglerManaged && editable && ValidWorkerBindingName(name) && ValidResourceReference(kind, item.Resource, item.Jurisdiction)
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].Type < items[j].Type
		}
		return items[i].Name < items[j].Name
	})
	return items
}
