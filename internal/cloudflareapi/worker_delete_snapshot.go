package cloudflareapi

import (
	"context"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"
)

// Non-versioned operations snapshot current code without requiring a single-version deployment.
func (c *Client) ReadWorkerDeletionState(ctx context.Context, token, accountID, name string) (WorkerEditState, error) {
	worker, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	var bundle WorkerBundle
	if worker.HasModules {
		bundle, err = c.ReadWorkerBundle(ctx, token, accountID, name)
	} else {
		endpoint, _ := workerEndpoint(accountID, name)
		var response *http.Response
		response, err = c.request(ctx, token, http.MethodGet, endpoint, "", nil, http.Header{"Accept": {"application/javascript"}})
		if err == nil {
			defer response.Body.Close()
			var data []byte
			data, err = io.ReadAll(io.LimitReader(response.Body, MaxWorkerSourceSize+1))
			media, _, parseErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
			if err == nil && (response.StatusCode != http.StatusOK || parseErr != nil || media != "application/javascript" && media != "text/javascript" || len(data) > MaxWorkerSourceSize || !utf8.Valid(data)) {
				err = ErrWorkerBundle
			}
			bundle = SingleWorkerBundle("worker.js", string(data))
		}
	}
	if err != nil || ValidateWorkerBundle(bundle) != nil {
		if err == nil {
			err = ErrWorkerBundle
		}
		return WorkerEditState{}, err
	}
	latest, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	if WorkerDeletionIdentity(latest) != WorkerDeletionIdentity(worker) {
		return WorkerEditState{}, ErrWorkerUpdateChanged
	}
	digest, err := workerSettingsDigest(worker.Settings)
	return WorkerEditState{Worker: worker, Bundle: bundle, BundleSHA256: WorkerBundleHash(bundle), SettingsSHA256: digest, Fingerprint: WorkerDeletionIdentity(worker)}, err
}
