package cloudflareapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

func WorkerOriginalLiveExports(exports map[string]WorkerLiveExport, classes []WorkerDurableObjectClass) map[string]WorkerLiveExport {
	original := make(map[string]WorkerLiveExport, len(exports))
	for name, entry := range exports {
		original[name] = entry
	}
	for _, class := range classes {
		delete(original, class.ClassName)
	}
	return original
}

func ValidWorkerClassUpdate(exports map[string]WorkerLiveExport, classes []WorkerDurableObjectClass) bool {
	if !ValidWorkerLiveExports(exports) || ValidateWorkerDurableObjectClasses(classes, nil, "") != nil {
		return false
	}
	for _, class := range classes {
		entry, exists := exports[class.ClassName]
		if !exists || entry.Type != "durable-object" || entry.Storage != "sqlite" || entry.State != "" {
			return false
		}
	}
	return true
}

func ValidWorkerUpdateExportsReconciliation(receipt *WorkerExportsReconciliation, exports map[string]WorkerLiveExport, classes []WorkerDurableObjectClass) bool {
	return ValidWorkerClassUpdate(exports, classes) && validWorkerExportsReconciliation(receipt, classes)
}

// Only the IDs allocated for this request and documented local aliases are omitted.
// All pre-existing bindings and settings still use the shared full-settings digest.
func workerClassUpdateDigest(settings json.RawMessage, name string, classes []WorkerDurableObjectClass) (string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(settings, &fields) != nil || fields == nil {
		return "", ErrWorkerUpdateUnsupported
	}
	bindings, err := workerRawBindings(fields["bindings"])
	if err != nil {
		return "", err
	}
	exports, err := ReadWorkerLiveExports(settings)
	if err != nil {
		return "", err
	}
	for _, class := range classes {
		var binding map[string]json.RawMessage
		var kind, className, script string
		if json.Unmarshal(bindings[class.Name], &binding) != nil {
			return "", ErrWorkerDurableObjectClass
		}
		_ = json.Unmarshal(binding["type"], &kind)
		_ = json.Unmarshal(binding["class_name"], &className)
		if raw, exists := binding["script_name"]; exists && json.Unmarshal(raw, &script) != nil {
			return "", ErrWorkerDurableObjectClass
		}
		entry, exists := exports[class.ClassName]
		if kind != "durable_object_namespace" || className != class.ClassName || script != "" && script != name || !exists || entry.Type != "durable-object" || entry.Storage != "sqlite" {
			return "", ErrWorkerDurableObjectClass
		}
		delete(binding, "namespace_id")
		delete(binding, "script_name")
		bindings[class.Name], _ = json.Marshal(binding)
		entry.State = ""
		exports[class.ClassName] = entry
	}
	items := make([]json.RawMessage, 0, len(bindings))
	for _, binding := range bindings {
		items = append(items, binding)
	}
	fields["bindings"], _ = json.Marshal(items)
	fields["exports"], _ = json.Marshal(exports)
	raw, _ := json.Marshal(fields)
	return workerSettingsDigest(raw)
}

func WorkerClassUpdateMatches(state WorkerEditState, sourceSHA256, settingsSHA256 string, classes []WorkerDurableObjectClass) bool {
	if len(classes) == 0 {
		return WorkerUpdateMatches(state, sourceSHA256, settingsSHA256)
	}
	digest, err := workerClassUpdateDigest(state.Worker.Settings, state.Worker.Name, classes)
	return err == nil && digest == settingsSHA256 && fmt.Sprintf("%x", sha256.Sum256([]byte(state.Source))) == sourceSHA256
}

func (c *Client) ReadWorkerClassUpdateNamespaces(ctx context.Context, token, accountID, name string, exports map[string]WorkerLiveExport, classes []WorkerDurableObjectClass) ([]WorkerLiveNamespace, error) {
	if !ValidWorkerClassUpdate(exports, classes) || !ValidWorkerName(name) {
		return nil, ErrWorkerDurableObjectClass
	}
	items, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		for _, class := range classes {
			if item.Script == name && item.Class == class.ClassName {
				return nil, ErrWorkerDurableObjectClass
			}
		}
	}
	return workerLiveNamespaces(name, WorkerOriginalLiveExports(exports, classes), items)
}

func (c *Client) VerifyWorkerClassUpdateNamespaces(ctx context.Context, token, accountID string, worker Worker, exports map[string]WorkerLiveExport, classes []WorkerDurableObjectClass, expected []WorkerLiveNamespace, beforeUpload bool) error {
	if !ValidWorkerClassUpdate(exports, classes) || !ValidWorkerLiveNamespaces(WorkerOriginalLiveExports(exports, classes), expected) {
		return ErrWorkerDurableObjectClass
	}
	if beforeUpload {
		current, err := c.ReadWorkerClassUpdateNamespaces(ctx, token, accountID, worker.Name, exports, classes)
		if err != nil {
			return err
		}
		return compareWorkerLiveNamespaces(current, expected)
	}
	items, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		return err
	}
	current, err := workerLiveNamespaces(worker.Name, WorkerOriginalLiveExports(exports, classes), items)
	if err != nil {
		return err
	}
	if err := compareWorkerLiveNamespaces(current, expected); err != nil {
		return err
	}
	used := map[string]bool{}
	for _, item := range expected {
		used[item.NamespaceID] = true
	}
	for _, class := range classes {
		matches := []WorkerNamespace{}
		for _, item := range items {
			if item.Script == worker.Name && item.Class == class.ClassName {
				matches = append(matches, item)
			}
		}
		if len(matches) != 1 || !matches[0].UseSQLite || used[matches[0].ID] {
			return ErrWorkerDurableObjectClass
		}
		used[matches[0].ID] = true
		found := false
		for _, binding := range worker.Bindings {
			if binding.Name == class.Name {
				found = binding.Type == "durable_object_namespace" && binding.ClassName == class.ClassName && binding.NamespaceID == matches[0].ID && binding.DurableObjectEditable && (binding.ScriptName == "" || binding.ScriptName == worker.Name)
			}
		}
		if !found {
			return ErrWorkerDurableObjectClass
		}
	}
	return nil
}
