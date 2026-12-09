package cloudflareapi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

type WorkerLiveExport struct {
	Type    string                 `json:"type"`
	State   string                 `json:"state,omitempty"`
	Storage string                 `json:"storage,omitempty"`
	Cache   *WorkerEntrypointCache `json:"cache,omitempty"`
}

type WorkerEntrypointCache struct {
	Enabled bool `json:"enabled"`
}

type WorkerLiveNamespace struct {
	ClassName   string `json:"className"`
	NamespaceID string `json:"namespaceId"`
	Storage     string `json:"storage"`
}

// Only live declarations can be replayed from GET. Lifecycle targets are write-only.
func ReadWorkerLiveExports(settings json.RawMessage) (map[string]WorkerLiveExport, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(settings, &fields) != nil || fields == nil {
		return nil, ErrWorkerUpdateUnsupported
	}
	raw, exists := fields["exports"]
	if !exists {
		return nil, nil
	}
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil || len(entries) > 100 {
		return nil, ErrWorkerUpdateUnsupported
	}
	exports := make(map[string]WorkerLiveExport, len(entries))
	for name, raw := range entries {
		var fields map[string]json.RawMessage
		var entry WorkerLiveExport
		if json.Unmarshal(raw, &fields) != nil || fields == nil || json.Unmarshal(raw, &entry) != nil {
			return nil, ErrWorkerUpdateUnsupported
		}
		for field, value := range fields {
			if string(value) == "null" {
				return nil, ErrWorkerUpdateUnsupported
			}
			switch field {
			case "type":
			case "state", "storage":
				if entry.Type != "durable-object" || field == "state" && entry.State != "created" {
					return nil, ErrWorkerUpdateUnsupported
				}
			case "cache":
				var cache map[string]json.RawMessage
				var enabled bool
				if entry.Type != "worker" || json.Unmarshal(value, &cache) != nil || len(cache) != 1 || cache["enabled"] == nil || string(cache["enabled"]) == "null" || json.Unmarshal(cache["enabled"], &enabled) != nil {
					return nil, ErrWorkerUpdateUnsupported
				}
			default:
				return nil, ErrWorkerUpdateUnsupported
			}
		}
		exports[name] = entry
	}
	if !ValidWorkerLiveExports(exports) {
		return nil, ErrWorkerUpdateUnsupported
	}
	return exports, nil
}

func ValidWorkerLiveExports(exports map[string]WorkerLiveExport) bool {
	if exports == nil || len(exports) > 100 {
		return false
	}
	for name, entry := range exports {
		if !ValidWorkerDurableObjectClassName(name) {
			return false
		}
		switch entry.Type {
		case "worker":
			if entry.State != "" || entry.Storage != "" {
				return false
			}
		case "durable-object":
			if entry.State != "" && entry.State != "created" || entry.Storage != "sqlite" && entry.Storage != "legacy-kv" || entry.Cache != nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func ValidWorkerLiveNamespaces(exports map[string]WorkerLiveExport, items []WorkerLiveNamespace) bool {
	if !ValidWorkerLiveExports(exports) {
		return false
	}
	expected := map[string]string{}
	for name, entry := range exports {
		if entry.Type == "durable-object" {
			expected[name] = entry.Storage
		}
	}
	if len(items) != len(expected) {
		return false
	}
	seen := map[string]bool{}
	for _, item := range items {
		if expected[item.ClassName] != item.Storage || item.Storage == "" || !ValidAccountID(item.NamespaceID) || seen[item.NamespaceID] {
			return false
		}
		delete(expected, item.ClassName)
		seen[item.NamespaceID] = true
	}
	return len(expected) == 0
}

func (c *Client) ReadWorkerLiveNamespaces(ctx context.Context, token, accountID, name string, exports map[string]WorkerLiveExport) ([]WorkerLiveNamespace, error) {
	if !ValidWorkerLiveExports(exports) || !ValidWorkerName(name) {
		return nil, ErrWorkerUpdateUnsupported
	}
	expected := map[string]string{}
	for class, entry := range exports {
		if entry.Type == "durable-object" {
			expected[class] = entry.Storage
		}
	}
	result := []WorkerLiveNamespace{}
	if len(expected) == 0 {
		return result, nil
	}
	items, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		return nil, err
	}
	return workerLiveNamespaces(name, exports, items)
}

func workerLiveNamespaces(name string, exports map[string]WorkerLiveExport, items []WorkerNamespace) ([]WorkerLiveNamespace, error) {
	expected := map[string]string{}
	for class, entry := range exports {
		if entry.Type == "durable-object" {
			expected[class] = entry.Storage
		}
	}
	result := []WorkerLiveNamespace{}
	for _, item := range items {
		storage, exists := expected[item.Class]
		if item.Script != name || !exists {
			continue
		}
		if item.UseSQLite != (storage == "sqlite") {
			return nil, ErrWorkerUpdateChanged
		}
		result = append(result, WorkerLiveNamespace{ClassName: item.Class, NamespaceID: item.ID, Storage: storage})
	}
	if !ValidWorkerLiveNamespaces(exports, result) {
		return nil, ErrWorkerUpdateChanged
	}
	slices.SortFunc(result, func(a, b WorkerLiveNamespace) int { return strings.Compare(a.ClassName, b.ClassName) })
	return result, nil
}

func (c *Client) VerifyWorkerLiveNamespaces(ctx context.Context, token, accountID, name string, exports map[string]WorkerLiveExport, expected []WorkerLiveNamespace) error {
	if !ValidWorkerLiveNamespaces(exports, expected) {
		return ErrWorkerUpdateUnsupported
	}
	current, err := c.ReadWorkerLiveNamespaces(ctx, token, accountID, name, exports)
	if err != nil {
		return err
	}
	return compareWorkerLiveNamespaces(current, expected)
}

func compareWorkerLiveNamespaces(current, expected []WorkerLiveNamespace) error {
	if len(current) != len(expected) {
		return ErrWorkerUpdateChanged
	}
	byClass := map[string]WorkerLiveNamespace{}
	for _, item := range expected {
		byClass[item.ClassName] = item
	}
	for _, item := range current {
		if byClass[item.ClassName] != item {
			return ErrWorkerUpdateChanged
		}
	}
	return nil
}

func ValidWorkerPreservedExportsReconciliation(receipt *WorkerExportsReconciliation, exports map[string]WorkerLiveExport) bool {
	return ValidWorkerLiveExports(exports) && validWorkerExportsReconciliation(receipt, nil)
}
