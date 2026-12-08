package sourcebuild

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func assetParams() *AssetsParams {
	return &AssetsParams{Directory: "public", Binding: "ASSETS", Config: cloudflareapi.WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "none"}}
}

func TestInspectWorkerAssetsFormatsAndEnvironment(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","assets":{"directory":"./public","binding":"ASSETS"},"env":{"staging":{"assets":{"directory":"dist","binding":"STATIC","not_found_handling":"single-page-application","run_worker_first":true}}}}`
		if format == "toml" {
			config = "main = 'index.ts'\n[assets]\ndirectory = './public'\nbinding = 'ASSETS'\n[env.staging.assets]\ndirectory = 'dist'\nbinding = 'STATIC'\nnot_found_handling = 'single-page-application'\nrun_worker_first = true\n"
		}
		for _, env := range []string{"", "staging"} {
			params := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: "repo", Config: "config/wrangler." + format, Environment: env}
			result, err := inspect([]File{{Name: "repo/config/wrangler." + format, Data: []byte(config)}}, params)
			if err != nil || len(result.Blocked) != 0 || len(result.Review) != 0 || result.Params.Assets == nil || validateParams(result.Params) != nil {
				t.Fatal(format, env, result, err)
			}
			want := assetParams()
			if env != "" {
				want.Directory, want.Binding, want.Config.NotFoundHandling, want.Config.RunWorkerFirst = "dist", "STATIC", "single-page-application", true
			}
			if *result.Params.Assets != *want {
				t.Fatal("assets settings lost", result.Params.Assets, want)
			}
		}
	}
	for _, config := range []string{`"public"`, `{"directory":"../outside"}`, `{"directory":"public","binding":1}`, `{"directory":"public","run_worker_first":["/api/*"]}`, `{"directory":"public","html_handling":"invalid"}`, `{"directory":"public","experimental_serve_directly":true}`} {
		if _, blocked := inspectAssets(func() any { var value any; _ = json.Unmarshal([]byte(config), &value); return value }()); len(blocked) == 0 {
			t.Fatal("unsupported configuration accepted", config)
		}
	}
}

func TestCompleteWorkerResultDigestAndValidation(t *testing.T) {
	p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", Assets: assetParams()}
	bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {}")
	assets := cloudflareapi.WorkerAssets{Artifact: cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}, Binding: p.Assets.Binding, Config: p.Assets.Config}
	result := Result{Receipt: Receipt{BuildID: strings.Repeat("b", 24), Params: p, Image: "sha256:" + strings.Repeat("c", 64), Wrangler: WranglerVersion, CreatedAt: time.Now().UTC()}, Bundle: &bundle, Assets: &assets}
	digest, err := resultHash(result)
	if err != nil || digest == cloudflareapi.WorkerBundleHash(bundle) {
		t.Fatal("incomplete digest", digest, err)
	}
	result.Receipt.ArtifactSHA256 = digest
	if ValidateReceipt(result.Receipt) != nil {
		t.Fatal("complete receipt invalid")
	}
	for _, mode := range []string{"missing", "unexpected", "settings", "content", "binding", "pages", "special"} {
		data, _ := json.Marshal(result)
		var changed Result
		_ = json.Unmarshal(data, &changed)
		switch mode {
		case "missing":
			changed.Assets = nil
		case "unexpected":
			changed.Receipt.Params.Assets = nil
		case "settings":
			changed.Assets.Config.RunWorkerFirst = true
		case "content":
			changed.Assets.Artifact.Files[0].Content = []byte("changed")
		case "binding":
			changed.Assets.Binding = "OTHER"
		case "pages":
			changed.Receipt.Params.Target = "pages"
		case "special":
			changed.Assets.Artifact.Files[0].Name = "_headers"
		}
		if actual, err := resultHash(changed); err == nil && actual == digest {
			t.Fatal("incomplete or modified result accepted", mode)
		}
	}
	result.Receipt.Params.Assets, result.Assets = nil, nil
	if actual, err := resultHash(result); err != nil || actual != cloudflareapi.WorkerBundleHash(bundle) {
		t.Fatal("legacy bundle digest changed")
	}
}
