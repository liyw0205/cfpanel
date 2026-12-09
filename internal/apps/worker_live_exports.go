package apps

import "github.com/liyw0205/cfpanel/internal/cloudflareapi"

type WorkerLiveExportsState struct {
	Exports        map[string]cloudflareapi.WorkerLiveExport  `json:"exports"`
	Namespaces     []cloudflareapi.WorkerLiveNamespace        `json:"namespaces"`
	AddedClasses   []cloudflareapi.WorkerDurableObjectClass   `json:"addedClasses,omitempty"`
	Reconciliation *cloudflareapi.WorkerExportsReconciliation `json:"reconciliation,omitempty"`
}

func validWorkerLiveExportsState(state *WorkerLiveExportsState) bool {
	return state == nil || cloudflareapi.ValidWorkerClassUpdate(state.Exports, state.AddedClasses) && cloudflareapi.ValidWorkerLiveNamespaces(cloudflareapi.WorkerOriginalLiveExports(state.Exports, state.AddedClasses), state.Namespaces) && (state.Reconciliation == nil || cloudflareapi.ValidWorkerUpdateExportsReconciliation(state.Reconciliation, state.Exports, state.AddedClasses))
}
