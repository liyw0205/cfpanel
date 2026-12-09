package sourcebuild

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type ResourceParams struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Resource     string `json:"resource"`
	Jurisdiction string `json:"jurisdiction,omitempty"`
}

func (r *ResourceParams) UnmarshalJSON(data []byte) error {
	type plain ResourceParams
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return ErrInput
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrInput
		}
	}
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil {
		return ErrInput
	}
	*r = ResourceParams(value)
	return nil
}

func validResources(resources []ResourceParams, services []ServiceParams, queues []QueueParams, assets *AssetsParams) bool {
	seen := map[string]bool{}
	for _, item := range services {
		seen[item.Name] = true
	}
	for _, item := range queues {
		seen[item.Name] = true
	}
	if assets != nil && assets.Binding != "" {
		seen[assets.Binding] = true
	}
	count := len(resources) + len(services) + len(queues)
	if assets != nil && assets.Binding != "" {
		count++
	}
	if count > 100 {
		return false
	}
	for _, item := range resources {
		if seen[item.Name] || !cloudflareapi.ValidWorkerBindingName(item.Name) || !cloudflareapi.ValidResourceReference(item.Type, item.Resource, item.Jurisdiction) {
			return false
		}
		seen[item.Name] = true
	}
	return true
}

func inspectResources(config map[string]any) ([]ResourceParams, []string, []string) {
	resources, review := []ResourceParams{}, []string{}
	for _, field := range []struct{ key, kind, id, preview string }{
		{"kv_namespaces", "kv_namespace", "id", "preview_id"},
		{"d1_databases", "d1", "database_id", "preview_database_id"},
		{"r2_buckets", "r2_bucket", "bucket_name", "preview_bucket_name"},
	} {
		value, exists := config[field.key]
		if !exists {
			continue
		}
		items, ok := value.([]any)
		if !ok {
			return nil, review, []string{field.key + " 必须为数组"}
		}
		for _, value := range items {
			item := object(value)
			if item == nil {
				return nil, review, []string{field.key + " 每项必须为对象"}
			}
			for key, value := range item {
				if key == "remote" {
					if _, ok := value.(bool); !ok {
						return nil, review, []string{field.key + ".remote 必须为布尔值"}
					}
					review = append(review, field.key+".remote：只影响本地开发，云端部署仍使用明确的资源标识")
					continue
				}
				allowed := key == "binding" || key == field.id || key == field.preview || (field.kind == "r2_bucket" || field.kind == "d1") && key == "jurisdiction" || field.kind == "d1" && (key == "database_name" || key == "migrations_dir" || key == "migrations_table" || key == "migrations_pattern")
				if !allowed {
					return nil, review, []string{field.key + "." + key + " 暂不支持载入，请单独核对"}
				}
				if _, ok := value.(string); !ok {
					return nil, review, []string{field.key + "." + key + " 必须为字符串"}
				}
				if key == field.preview || strings.HasPrefix(key, "migrations_") || key == "jurisdiction" && field.kind == "d1" {
					review = append(review, field.key+"."+key+"：仅保留源码配置，不用于云端资源选择或自动数据迁移")
				}
			}
			resource := ResourceParams{Name: stringValue(item["binding"]), Type: field.kind, Resource: stringValue(item[field.id])}
			if field.kind == "r2_bucket" {
				resource.Jurisdiction = stringValue(item["jurisdiction"])
			}
			resources = append(resources, resource)
		}
	}
	if !validResources(resources, nil, nil, nil) {
		return nil, review, []string{"源码资源名称、标识或区域无效，名称不能重复，最多 100 项"}
	}
	if len(resources) == 0 {
		resources = nil
	}
	return resources, review, nil
}
