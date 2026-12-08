package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
)

var ErrWorkerService = errors.New("服务绑定无效或目标 Worker 不在当前账号；旧式环境及扩展配置保持原样")

type WorkerServiceChange struct {
	Name       string `json:"name"`
	Action     string `json:"action"`
	Service    string `json:"service,omitempty"`
	Entrypoint string `json:"entrypoint,omitempty"`
}

func ValidWorkerService(service, entrypoint string) bool {
	return ValidWorkerName(service) && (entrypoint == "" || ValidWorkerBindingName(entrypoint))
}

func EditableWorkerService(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	var binding struct {
		Name, Type, Service, Entrypoint, Environment string
	}
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &binding) != nil || binding.Type != "service" || !ValidWorkerBindingName(binding.Name) || !ValidWorkerService(binding.Service, binding.Entrypoint) || binding.Environment != "" {
		return false
	}
	for key := range fields {
		if key != "name" && key != "type" && key != "service" && key != "entrypoint" && key != "environment" {
			return false
		}
	}
	return true
}

// Verify only account-scoped metadata, never invoke the target Worker.
func (c *Client) VerifyWorkerServices(ctx context.Context, token, accountID string, bindings []UploadBinding) error {
	targets := map[string]bool{}
	for _, binding := range bindings {
		if binding.Type == "service" {
			if !validUploadBinding(binding) {
				return ErrWorkerService
			}
			targets[binding.Service] = true
		}
	}
	if len(targets) == 0 {
		return nil
	}
	items, err := c.ListApplications(ctx, token, accountID, "workers")
	if err != nil {
		return err
	}
	for _, item := range items {
		delete(targets, item.Name)
	}
	if len(targets) != 0 {
		return ErrWorkerService
	}
	return nil
}
