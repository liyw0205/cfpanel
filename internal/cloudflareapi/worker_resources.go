package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var ErrWorkerResource = errors.New("资源绑定无效或资源已变化，请重新选择当前账号的 KV、D1 或 R2")
var ErrResourceListIncomplete = errors.New("资源列表未完整读取，请稍后重试")
var databaseIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
var databaseNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func ValidResourceName(kind, name string) bool {
	if name != strings.TrimSpace(name) || !utf8.ValidString(name) {
		return false
	}
	switch kind {
	case "kv_namespace":
		return len(name) > 0 && len(name) <= 256 && !strings.ContainsAny(name, "\x00\r\n\t")
	case "d1":
		return databaseNamePattern.MatchString(name)
	case "r2_bucket":
		return bucketNamePattern.MatchString(name)
	}
	return false
}

// Creation is one POST only; callers persist intent before entering this method.
func (c *Client) CreateWorkerResource(ctx context.Context, token, accountID, kind, name, jurisdiction string) (WorkerResource, error) {
	endpoint, err := resourceEndpoint(accountID, kind)
	if err != nil || !ValidResourceScope(kind, jurisdiction) || !ValidResourceName(kind, name) {
		return WorkerResource{}, ErrWorkerResource
	}
	field := "name"
	if kind == "kv_namespace" {
		field = "title"
	}
	body, _ := json.Marshal(map[string]string{field: name})
	var raw resourceItem
	if _, err := c.do(ctx, token, http.MethodPost, endpoint, "application/json", bytes.NewReader(body), resourceHeaders(kind, jurisdiction), &raw); err != nil {
		return WorkerResource{}, err
	}
	item, err := raw.view(kind, jurisdiction)
	if err != nil || item.Name != name {
		return WorkerResource{}, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	return item, nil
}

func (c *Client) ReadWorkerResource(ctx context.Context, token, accountID, kind, resource, jurisdiction string) (WorkerResource, error) {
	endpoint, err := resourceEndpoint(accountID, kind)
	if err != nil || !ValidResourceReference(kind, resource, jurisdiction) {
		return WorkerResource{}, ErrWorkerResource
	}
	var raw resourceItem
	if _, err := c.do(ctx, token, http.MethodGet, endpoint+"/"+url.PathEscape(resource), "", nil, resourceHeaders(kind, jurisdiction), &raw); err != nil {
		return WorkerResource{}, err
	}
	item, err := raw.view(kind, jurisdiction)
	if err != nil || item.ID != resource {
		return WorkerResource{}, ErrWorkerResource
	}
	return item, nil
}

type WorkerResource struct {
	Type         string `json:"type"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Jurisdiction string `json:"jurisdiction,omitempty"`
	CreatedAt    string `json:"createdAt,omitempty"`
}

type WorkerResourceChange struct {
	Name         string `json:"name"`
	Action       string `json:"action"`
	Type         string `json:"type"`
	Resource     string `json:"resource,omitempty"`
	Jurisdiction string `json:"jurisdiction,omitempty"`
}

func IsWorkerResource(kind string) bool {
	return kind == "kv_namespace" || kind == "d1" || kind == "r2_bucket"
}

func ValidResourceScope(kind, jurisdiction string) bool {
	if !IsWorkerResource(kind) {
		return false
	}
	if kind != "r2_bucket" {
		return jurisdiction == ""
	}
	return jurisdiction == "" || jurisdiction == "eu" || jurisdiction == "fedramp" || jurisdiction == "fedramp-high" || jurisdiction == "us"
}

func ValidResourceReference(kind, resource, jurisdiction string) bool {
	if !ValidResourceScope(kind, jurisdiction) {
		return false
	}
	switch kind {
	case "kv_namespace":
		return idPattern.MatchString(resource)
	case "d1":
		return databaseIDPattern.MatchString(resource)
	case "r2_bucket":
		return bucketNamePattern.MatchString(resource)
	}
	return false
}

func resourceEndpoint(accountID, kind string) (string, error) {
	if !ValidAccountID(accountID) {
		return "", ErrWorkerResource
	}
	suffix := map[string]string{"kv_namespace": "/storage/kv/namespaces", "d1": "/d1/database", "r2_bucket": "/r2/buckets"}[kind]
	if suffix == "" {
		return "", ErrWorkerResource
	}
	return "/accounts/" + accountID + suffix, nil
}

func resourceHeaders(kind, jurisdiction string) http.Header {
	if kind == "r2_bucket" && jurisdiction != "" {
		return http.Header{"Cf-R2-Jurisdiction": {jurisdiction}}
	}
	return nil
}

type resourceItem struct {
	ID           string `json:"id"`
	UUID         string `json:"uuid"`
	Title        string `json:"title"`
	Name         string `json:"name"`
	Jurisdiction string `json:"jurisdiction"`
	CreatedOn    string `json:"created_at"`
	CreationDate string `json:"creation_date"`
}

func (item resourceItem) view(kind, jurisdiction string) (WorkerResource, error) {
	result := WorkerResource{Type: kind, ID: item.ID, Name: item.Title}
	switch kind {
	case "d1":
		result.ID, result.Name = item.UUID, item.Name
		result.CreatedAt = item.CreatedOn
	case "r2_bucket":
		result.ID, result.Name, result.Jurisdiction = item.Name, item.Name, jurisdiction
		result.CreatedAt = item.CreationDate
		actual := item.Jurisdiction
		if actual == "default" {
			actual = ""
		}
		if item.Jurisdiction != "" && actual != jurisdiction {
			return WorkerResource{}, ErrWorkerResource
		}
	}
	if result.Name == "" || !ValidResourceReference(kind, result.ID, jurisdiction) {
		return WorkerResource{}, ErrWorkerResource
	}
	return result, nil
}

func (c *Client) ListWorkerResources(ctx context.Context, token, accountID, kind, jurisdiction string) ([]WorkerResource, error) {
	endpoint, err := resourceEndpoint(accountID, kind)
	if err != nil || !ValidResourceScope(kind, jurisdiction) {
		return nil, ErrWorkerResource
	}
	items, seen, cursors := []WorkerResource{}, map[string]bool{}, map[string]bool{}
	cursor := ""
	for page := 1; page <= 100; page++ {
		query := url.Values{"per_page": {"100"}}
		var batch []resourceItem
		var info PageInfo
		if kind == "r2_bucket" {
			if cursor != "" {
				query.Set("cursor", cursor)
			}
			var result struct {
				Buckets []resourceItem `json:"buckets"`
			}
			info, err = c.do(ctx, token, http.MethodGet, endpoint+"?"+query.Encode(), "", nil, resourceHeaders(kind, jurisdiction), &result)
			batch = result.Buckets
			if err == nil && batch == nil {
				return nil, ErrResourceListIncomplete
			}
		} else {
			query.Set("page", fmt.Sprint(page))
			info, err = c.JSON(ctx, token, http.MethodGet, endpoint+"?"+query.Encode(), nil, &batch)
		}
		if err != nil {
			return nil, err
		}
		if batch == nil || info.Page != 0 && info.Page != page || info.TotalCount < 0 || info.TotalPages < 0 || kind != "r2_bucket" && info.Cursor != "" {
			return nil, ErrResourceListIncomplete
		}
		for _, raw := range batch {
			item, err := raw.view(kind, jurisdiction)
			if err != nil || seen[item.ID] || len(items) >= 10000 {
				return nil, ErrResourceListIncomplete
			}
			seen[item.ID] = true
			items = append(items, item)
		}
		more := false
		if kind == "r2_bucket" {
			cursor = info.Cursor
			more = cursor != ""
			if more && cursors[cursor] || !more && info.TotalCount > len(items) {
				return nil, ErrResourceListIncomplete
			}
			cursors[cursor] = true
		} else {
			more = info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && info.TotalCount == 0 && len(batch) >= 100
		}
		if more {
			if len(batch) == 0 {
				return nil, ErrResourceListIncomplete
			}
			continue
		}
		slices.SortFunc(items, func(a, b WorkerResource) int {
			if n := strings.Compare(a.Name, b.Name); n != 0 {
				return n
			}
			return strings.Compare(a.ID, b.ID)
		})
		return items, nil
	}
	return nil, ErrResourceListIncomplete
}

// Account-scoped metadata reads prove selected references exist without inspecting their contents.
func (c *Client) VerifyWorkerResources(ctx context.Context, token, accountID string, bindings []UploadBinding) error {
	seen := map[string]bool{}
	for _, binding := range bindings {
		if !IsWorkerResource(binding.Type) {
			continue
		}
		if !ValidResourceReference(binding.Type, binding.Resource, binding.Jurisdiction) {
			return ErrWorkerResource
		}
		key := binding.Type + ":" + binding.Jurisdiction + ":" + binding.Resource
		if seen[key] {
			continue
		}
		seen[key] = true
		endpoint, err := resourceEndpoint(accountID, binding.Type)
		if err != nil {
			return err
		}
		var raw resourceItem
		if _, err := c.do(ctx, token, http.MethodGet, endpoint+"/"+url.PathEscape(binding.Resource), "", nil, resourceHeaders(binding.Type, binding.Jurisdiction), &raw); err != nil {
			return err
		}
		item, err := raw.view(binding.Type, binding.Jurisdiction)
		if err != nil || item.ID != binding.Resource {
			return ErrWorkerResource
		}
	}
	return nil
}

func uploadBindingMetadata(binding UploadBinding) map[string]any {
	value := map[string]any{"name": binding.Name, "type": binding.Type}
	switch binding.Type {
	case "durable_object_namespace":
		value["class_name"] = binding.ClassName
		if binding.ScriptName != "" {
			value["script_name"] = binding.ScriptName
		}
	case "queue":
		value["queue_name"] = binding.QueueName
		if binding.DeliveryDelay != nil {
			value["delivery_delay"] = *binding.DeliveryDelay
		}
	case "service":
		value["service"] = binding.Service
		if binding.Entrypoint != "" {
			value["entrypoint"] = binding.Entrypoint
		}
	case "kv_namespace":
		value["namespace_id"] = binding.Resource
	case "d1":
		value["database_id"] = binding.Resource
	case "r2_bucket":
		value["bucket_name"] = binding.Resource
		if binding.Jurisdiction != "" {
			value["jurisdiction"] = binding.Jurisdiction
		}
	default:
		value["text"] = binding.Value
	}
	return value
}

func validUploadBinding(binding UploadBinding) bool {
	if binding.Type == "queue" {
		return binding.Value == "" && binding.Resource == "" && binding.Jurisdiction == "" && binding.Service == "" && binding.Entrypoint == "" && binding.NamespaceID == "" && binding.ClassName == "" && binding.ScriptName == "" && ValidWorkerQueueName(binding.QueueName) && ValidAccountID(binding.QueueID) && ValidWorkerQueueDelay(binding.DeliveryDelay)
	}
	if binding.QueueName != "" || binding.QueueID != "" || binding.DeliveryDelay != nil {
		return false
	}
	if binding.Type == "durable_object_namespace" {
		return binding.Value == "" && binding.Resource == "" && binding.Jurisdiction == "" && binding.Service == "" && binding.Entrypoint == "" && ValidWorkerDurableObject(binding.NamespaceID, binding.ClassName, binding.ScriptName)
	}
	if binding.NamespaceID != "" || binding.ClassName != "" || binding.ScriptName != "" {
		return false
	}
	if binding.Type == "service" {
		return binding.Value == "" && binding.Resource == "" && binding.Jurisdiction == "" && ValidWorkerService(binding.Service, binding.Entrypoint)
	}
	if binding.Service != "" || binding.Entrypoint != "" {
		return false
	}
	if IsWorkerResource(binding.Type) {
		return binding.Value == "" && ValidResourceReference(binding.Type, binding.Resource, binding.Jurisdiction)
	}
	return (binding.Type == "plain_text" || binding.Type == "secret_text") && binding.Resource == "" && binding.Jurisdiction == "" && len(binding.Value) <= 16<<10 && utf8.ValidString(binding.Value)
}

func editableResourceBinding(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || normalizeResourceBinding(fields) != nil {
		return false
	}
	var kind, resource, jurisdiction string
	_ = json.Unmarshal(fields["type"], &kind)
	key := map[string]string{"kv_namespace": "namespace_id", "d1": "database_id", "r2_bucket": "bucket_name"}[kind]
	if key == "" {
		return false
	}
	_ = json.Unmarshal(fields[key], &resource)
	_ = json.Unmarshal(fields["jurisdiction"], &jurisdiction)
	for name := range fields {
		if name != "name" && name != "type" && name != key && !(name == "jurisdiction" && kind == "r2_bucket") {
			return false
		}
	}
	return ValidResourceReference(kind, resource, jurisdiction)
}

// Normalize documented aliases only; preserve all other fields for drift detection.
func normalizeResourceBinding(binding map[string]json.RawMessage) error {
	var kind string
	_ = json.Unmarshal(binding["type"], &kind)
	if kind == "d1" {
		var oldID, id string
		if raw := binding["id"]; raw != nil && json.Unmarshal(raw, &oldID) != nil {
			return ErrWorkerResource
		}
		if raw := binding["database_id"]; raw != nil && json.Unmarshal(raw, &id) != nil {
			return ErrWorkerResource
		}
		if id != "" && oldID != "" && oldID != id {
			return ErrWorkerResource
		}
		if id == "" {
			id = oldID
		}
		delete(binding, "id")
		binding["database_id"], _ = json.Marshal(id)
	}
	if kind == "r2_bucket" {
		var jurisdiction string
		if raw := binding["jurisdiction"]; raw != nil && json.Unmarshal(raw, &jurisdiction) != nil {
			return ErrWorkerResource
		}
		if jurisdiction == "" || jurisdiction == "default" {
			delete(binding, "jurisdiction")
		}
	}
	return nil
}
