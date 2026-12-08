package sourcebuild

import (
	"encoding/json"
	"fmt"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type AssetsParams struct {
	Directory string                           `json:"directory"`
	Binding   string                           `json:"binding"`
	Config    cloudflareapi.WorkerAssetsConfig `json:"config"`
}

func validAssetsParams(p *AssetsParams) bool {
	return p != nil && p.Directory != "" && validPath(p.Directory, true) && cloudflareapi.ValidWorkerAssetsSettings(p.Binding, p.Config)
}

// Bundle-only receipts keep their old digest; complete builds include all asset settings and bytes.
func WorkerArtifactHash(bundleSHA256 string, assets *cloudflareapi.WorkerAssets) string {
	if assets == nil {
		return bundleSHA256
	}
	data, _ := json.Marshal(struct {
		Bundle string                            `json:"bundleSha256"`
		Assets cloudflareapi.WorkerAssetsSummary `json:"assets"`
	}{bundleSHA256, cloudflareapi.SummarizeWorkerAssets(*assets)})
	return fmt.Sprintf("%x", sha256sum(data))
}

func resultHash(result Result) (string, error) {
	p := result.Receipt.Params
	if p.Target == "workers" {
		if result.Artifact != nil || result.Bundle == nil || cloudflareapi.ValidateWorkerBundle(*result.Bundle) != nil {
			return "", cloudflareapi.ErrWorkerBundle
		}
		if (p.Assets == nil) != (result.Assets == nil) || result.Assets != nil && (cloudflareapi.ValidateWorkerAssets(*result.Assets) != nil || p.Assets.Binding != result.Assets.Binding || p.Assets.Config != result.Assets.Config) {
			return "", cloudflareapi.ErrWorkerAssets
		}
		return WorkerArtifactHash(cloudflareapi.WorkerBundleHash(*result.Bundle), result.Assets), nil
	}
	if p.Target != "pages" || result.Bundle != nil || result.Assets != nil || result.Artifact == nil || cloudflareapi.ValidatePagesArtifact(*result.Artifact) != nil {
		return "", cloudflareapi.ErrPagesArtifact
	}
	return cloudflareapi.PagesArtifactHash(*result.Artifact), nil
}
