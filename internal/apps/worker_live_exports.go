package apps

import "github.com/liyw0205/cfpanel/internal/cloudflareapi"

type WorkerLiveExportsState struct {
	Exports        map[string]cloudflareapi.WorkerLiveExport  `json:"exports"`
	Namespaces     []cloudflareapi.WorkerLiveNamespace        `json:"namespaces"`
	Reconciliation *cloudflareapi.WorkerExportsReconciliation `json:"reconciliation,omitempty"`
}

func validWorkerLiveExportsState(state *WorkerLiveExportsState) bool {
	return state == nil || cloudflareapi.ValidWorkerLiveNamespaces(state.Exports, state.Namespaces) && (state.Reconciliation == nil || cloudflareapi.ValidWorkerPreservedExportsReconciliation(state.Reconciliation, state.Exports))
}
