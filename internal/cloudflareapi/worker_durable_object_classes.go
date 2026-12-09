package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
)

var ErrWorkerDurableObjectClass = errors.New("Durable Object 类创建配置无效，请检查类名、绑定名称及 SQLite 配置")

type WorkerDurableObjectClass struct {
	Name      string `json:"name"`
	ClassName string `json:"className"`
}

type WorkerExportsNotice struct {
	Class              string   `json:"class"`
	Message            string   `json:"message"`
	Scenario           string   `json:"scenario"`
	NamespaceID        string   `json:"namespace_id,omitempty"`
	ReferencingScripts []string `json:"referencing_scripts,omitempty"`
}

type WorkerExportsReconciliation struct {
	Created          []string              `json:"created"`
	Updated          []string              `json:"updated"`
	Deleted          []string              `json:"deleted"`
	Renamed          []json.RawMessage     `json:"renamed"`
	Transferred      []json.RawMessage     `json:"transferred"`
	TransferPending  []json.RawMessage     `json:"transfer_pending"`
	Warnings         []WorkerExportsNotice `json:"warnings"`
	Info             []WorkerExportsNotice `json:"info"`
	RemovableEntries []string              `json:"removable_entries"`
}

func ValidateWorkerDurableObjectClasses(classes []WorkerDurableObjectClass, bindings []UploadBinding, assetsBinding string) error {
	if len(classes) > 100 || len(classes)+len(bindings) > 100 || assetsBinding != "" && len(classes)+len(bindings) >= 100 {
		return ErrWorkerDurableObjectClass
	}
	names, classNames := map[string]bool{}, map[string]bool{}
	for _, binding := range bindings {
		names[binding.Name] = true
	}
	if assetsBinding != "" {
		names[assetsBinding] = true
	}
	for _, class := range classes {
		if !ValidWorkerBindingName(class.Name) || !ValidWorkerDurableObjectClassName(class.ClassName) || names[class.Name] || classNames[class.ClassName] {
			return ErrWorkerDurableObjectClass
		}
		names[class.Name], classNames[class.ClassName] = true, true
	}
	return nil
}

// A new script declares live SQLite exports only, never tombstones or migrations.
func (c *Client) CreateWorkerBundleWithDurableObjects(ctx context.Context, token, accountID, name string, bundle WorkerBundle, date string, flags []string, bindings []UploadBinding, assets *WorkerAssets, assetsJWT string, classes []WorkerDurableObjectClass) (*WorkerExportsReconciliation, error) {
	if len(classes) == 0 {
		return nil, ErrWorkerDurableObjectClass
	}
	return c.createWorkerBundle(ctx, token, accountID, name, bundle, date, flags, bindings, assets, assetsJWT, classes)
}

func ValidWorkerExportsReconciliation(receipt *WorkerExportsReconciliation, classes []WorkerDurableObjectClass) bool {
	return len(classes) > 0 && validWorkerExportsReconciliation(receipt, classes)
}

func validWorkerExportsReconciliation(receipt *WorkerExportsReconciliation, classes []WorkerDurableObjectClass) bool {
	if receipt == nil || receipt.Created == nil || receipt.Updated == nil || receipt.Deleted == nil || receipt.Renamed == nil || receipt.Transferred == nil || receipt.TransferPending == nil || receipt.Warnings == nil || receipt.Info == nil || receipt.RemovableEntries == nil || len(receipt.Created) != len(classes) || len(receipt.Updated)+len(receipt.Deleted)+len(receipt.Renamed)+len(receipt.Transferred)+len(receipt.TransferPending)+len(receipt.RemovableEntries) != 0 || len(receipt.Warnings)+len(receipt.Info) > 100 {
		return false
	}
	expected := map[string]bool{}
	for _, class := range classes {
		expected[class.ClassName] = true
	}
	for _, name := range receipt.Created {
		if !expected[name] {
			return false
		}
		delete(expected, name)
	}
	for _, notices := range [][]WorkerExportsNotice{receipt.Warnings, receipt.Info} {
		for _, notice := range notices {
			if !ValidWorkerDurableObjectClassName(notice.Class) || len(notice.Message) > 4096 || notice.Message == "" || notice.Scenario == "" || len(notice.Scenario) > 128 || len(notice.ReferencingScripts) > 100 {
				return false
			}
			if notice.NamespaceID != "" && !ValidAccountID(strings.ReplaceAll(notice.NamespaceID, "-", "")) {
				return false
			}
			for _, name := range notice.ReferencingScripts {
				if !ValidWorkerName(name) {
					return false
				}
			}
		}
	}
	data, err := json.Marshal(receipt)
	return len(expected) == 0 && err == nil && len(data) <= 16<<10
}

func (c *Client) VerifyCreatedWorkerDurableObjects(ctx context.Context, token, accountID string, worker Worker, classes []WorkerDurableObjectClass) error {
	if len(classes) == 0 {
		return nil
	}
	items, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		return err
	}
	namespaces := map[string]WorkerNamespace{}
	for _, item := range items {
		namespaces[item.ID] = item
	}
	bindings := map[string]WorkerBinding{}
	for _, binding := range worker.Bindings {
		bindings[binding.Name] = binding
	}
	for _, class := range classes {
		binding, ok := bindings[class.Name]
		item, exists := namespaces[binding.NamespaceID]
		if !ok || !exists || binding.Type != "durable_object_namespace" || binding.ClassName != class.ClassName || !binding.DurableObjectEditable || binding.ScriptName != "" && binding.ScriptName != worker.Name || item.Class != class.ClassName || item.Script != worker.Name || !item.UseSQLite {
			return ErrWorkerDurableObjectClass
		}
	}
	return nil
}

func invalidWorkerExportsResponse() error {
	return &Error{Status: http.StatusOK, InvalidResponse: true}
}

func redactWorkerExportsNotices(receipt *WorkerExportsReconciliation, token, assetsJWT string, bindings []UploadBinding) {
	values := []string{token, assetsJWT}
	for _, binding := range bindings {
		if binding.Type == "secret_text" {
			values = append(values, binding.Value)
		}
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	pairs := []string{}
	for _, value := range values {
		if value != "" {
			pairs = append(pairs, value, "[REDACTED]")
		}
	}
	redactor := strings.NewReplacer(pairs...)
	for _, notices := range [][]WorkerExportsNotice{receipt.Warnings, receipt.Info} {
		for i := range notices {
			notices[i].Message = redactor.Replace(notices[i].Message)
			if redactor.Replace(notices[i].Class) != notices[i].Class {
				notices[i].Class = "RedactedClass"
			}
			if redactor.Replace(notices[i].Scenario) != notices[i].Scenario {
				notices[i].Scenario = "redacted_notice"
			}
			if redactor.Replace(notices[i].NamespaceID) != notices[i].NamespaceID {
				notices[i].NamespaceID = ""
			}
			for j, name := range notices[i].ReferencingScripts {
				if redactor.Replace(name) != name {
					notices[i].ReferencingScripts[j] = "redacted-worker"
				}
			}
		}
	}
}
