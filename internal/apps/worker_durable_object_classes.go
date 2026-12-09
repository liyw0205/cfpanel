package apps

import (
	"context"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (m *Manager) CreateWorkerBundleWithDurableObjects(ctx context.Context, id, name string, bundle cloudflareapi.WorkerBundle, date string, flags []string, bindings []cloudflareapi.UploadBinding, assets *cloudflareapi.WorkerAssets, classes []cloudflareapi.WorkerDurableObjectClass, taskID string, run *tasks.Run, buildIDs ...string) (Record, error) {
	assetsBinding := ""
	if assets != nil {
		if cloudflareapi.ValidateWorkerAssets(*assets) != nil {
			return Record{}, cloudflareapi.ErrWorkerAssets
		}
		assetsBinding = assets.Binding
	}
	if len(classes) == 0 || cloudflareapi.ValidateWorkerBundle(bundle) != nil || cloudflareapi.ValidateWorkerDurableObjectClasses(classes, bindings, assetsBinding) != nil {
		return Record{}, cloudflareapi.ErrWorkerDurableObjectClass
	}
	return m.createWorker(ctx, id, name, cloudflareapi.WorkerBundleEntry(bundle), date, flags, bindings, &bundle, assets, classes, taskID, run, buildIDs...)
}

func validWorkerClassIntent(intent *WorkerIntent, schema int) bool {
	if len(intent.DurableObjectClasses) == 0 {
		return intent.ExportsReconciliation == nil
	}
	if schema < 16 || intent.BundleSHA256 == "" {
		return false
	}
	bindings := make([]cloudflareapi.UploadBinding, len(intent.Bindings))
	for i, binding := range intent.Bindings {
		bindings[i].Name = binding.Name
	}
	return cloudflareapi.ValidateWorkerDurableObjectClasses(intent.DurableObjectClasses, bindings, "") == nil && (intent.ExportsReconciliation == nil || cloudflareapi.ValidWorkerExportsReconciliation(intent.ExportsReconciliation, intent.DurableObjectClasses))
}
