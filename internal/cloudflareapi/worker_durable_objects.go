package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
)

var ErrWorkerDurableObject = errors.New("Durable Object 绑定无效或命名空间已变化，请重新选择当前账号的已有命名空间")
var workerDurableObjectClassPattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]{0,127}$`)

func ValidWorkerDurableObjectClassName(name string) bool {
	return workerDurableObjectClassPattern.MatchString(name)
}

type WorkerDurableObjectChange struct {
	Name        string `json:"name"`
	Action      string `json:"action"`
	NamespaceID string `json:"namespaceId,omitempty"`
	ClassName   string `json:"className,omitempty"`
	ScriptName  string `json:"scriptName,omitempty"`
}

func ValidWorkerDurableObject(namespaceID, className, scriptName string) bool {
	return ValidAccountID(namespaceID) && ValidWorkerDurableObjectClassName(className) && (scriptName == "" || ValidWorkerName(scriptName))
}

func EditableWorkerDurableObject(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	var binding struct {
		Name, Type  string
		NamespaceID string `json:"namespace_id"`
		ClassName   string `json:"class_name"`
		ScriptName  string `json:"script_name"`
		Environment string `json:"environment"`
	}
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &binding) != nil || binding.Type != "durable_object_namespace" || !ValidWorkerBindingName(binding.Name) || !ValidWorkerDurableObject(binding.NamespaceID, binding.ClassName, binding.ScriptName) || binding.Environment != "" {
		return false
	}
	for key := range fields {
		if key != "name" && key != "type" && key != "namespace_id" && key != "class_name" && key != "script_name" && key != "environment" {
			return false
		}
	}
	return true
}

// Binding an existing namespace is not a class migration and never creates or deletes data.
func (c *Client) VerifyWorkerDurableObjects(ctx context.Context, token, accountID, workerName string, bindings []UploadBinding) error {
	targets := map[string]UploadBinding{}
	for _, binding := range bindings {
		if binding.Type == "durable_object_namespace" {
			if !validUploadBinding(binding) {
				return ErrWorkerDurableObject
			}
			if binding.ScriptName == "" {
				binding.ScriptName = workerName
			}
			if previous, ok := targets[binding.NamespaceID]; ok && (previous.ClassName != binding.ClassName || previous.ScriptName != binding.ScriptName) {
				return ErrWorkerDurableObject
			}
			targets[binding.NamespaceID] = binding
		}
	}
	if len(targets) == 0 {
		return nil
	}
	items, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if target, ok := targets[item.ID]; ok {
			script := target.ScriptName
			if script == "" {
				script = workerName
			}
			if item.Script != script || item.Class != target.ClassName {
				return ErrWorkerDurableObject
			}
			delete(targets, item.ID)
		}
	}
	if len(targets) != 0 {
		return ErrWorkerDurableObject
	}
	return nil
}

func durableObjectUpload(change WorkerDurableObjectChange) UploadBinding {
	return UploadBinding{Name: change.Name, Type: "durable_object_namespace", NamespaceID: change.NamespaceID, ClassName: change.ClassName, ScriptName: change.ScriptName}
}
