package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"time"
	"unicode/utf8"
)

var ErrWorkerVersionAssetsPreserve = errors.New("暂不能保证指定旧版本的静态资源完整保留；请提供完整替换资源，未提交更新")
var ErrWorkerVersionSourceMaps = errors.New("代码已修改，请明确提供对应的源码映射或移除旧映射，未提交更新")

type WorkerVersionUpdateInput struct {
	WorkerUpdateInput
	SourceMaps *[]WorkerModule `json:"sourceMaps,omitempty"`
}

// Like WorkerUpdatePlan, this holds private upload inputs, not durable state.
type WorkerVersionUpdatePlan struct {
	WorkerUpdatePlan
	ArtifactSHA256         string
	CombinedSettingsSHA256 string
	RuntimeSettingsSHA256  string
	ScriptSettingsSHA256   string
	name                   string
	baseID                 string
	baseNumber             int
	baseHasAssets          bool
	sourceMaps             []WorkerModule
	extraSettings          map[string]json.RawMessage
	scriptSettingsPatch    json.RawMessage
}

type WorkerVersionUploadReceipt struct {
	VersionID             string                       `json:"versionId"`
	Number                int                          `json:"number"`
	CreatedAt             time.Time                    `json:"createdAt"`
	Reconciliation        *WorkerExportsReconciliation `json:"exportsReconciliation,omitempty"`
	ScriptSettingsPending bool                         `json:"scriptSettingsPending"`
}

func (p WorkerVersionUpdatePlan) ScriptSettingsPatch() json.RawMessage {
	return bytes.Clone(p.scriptSettingsPatch)
}

// Script settings are non-versioned. Reading a version cannot supply their baseline.
func (c *Client) ReadWorkerScriptSettings(ctx context.Context, token, accountID, name string) (json.RawMessage, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return nil, err
	}
	var settings json.RawMessage
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/script-settings", nil, &settings); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	var view WorkerScriptSettings
	if len(settings) > 1<<20 || json.Unmarshal(settings, &fields) != nil || fields == nil || json.Unmarshal(settings, &view) != nil {
		return nil, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	return settings, nil
}

func workerVersionUpdateSettings(content WorkerVersionContent) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	if !exactWorkerVersionID.MatchString(content.ID) || content.Number < 1 || content.CreatedAt.IsZero() || ValidateWorkerBundle(content.Bundle) != nil || content.BundleSHA256 != WorkerBundleHash(content.Bundle) {
		return nil, nil, ErrWorkerVersionContent
	}
	clean, err := WorkerSnapshotSettings(content.Metadata)
	if err != nil {
		return nil, nil, err
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(clean, &fields)
	var identity struct {
		ID      string    `json:"id"`
		Number  int       `json:"number"`
		Created time.Time `json:"created_on"`
		Main    string    `json:"main_module"`
	}
	if json.Unmarshal(clean, &identity) != nil || identity.ID != content.ID || identity.Number != content.Number || !identity.Created.Equal(content.CreatedAt) || identity.Main != content.Bundle.MainModule {
		return nil, nil, ErrWorkerVersionContent
	}
	settings, extra := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	hasAssets := false
	for key, raw := range fields {
		switch key {
		case "id", "number", "created_on", "main_module", "urls", "author_id", "author_email", "source", "startup_time_ms", "migration_tag", "exports_reconciliation":
			// Read-only identity and reconciliation are not version creation inputs.
		case "bindings", "compatibility_date", "compatibility_flags", "usage_model", "limits", "placement", "annotations", "cache_options", "exports":
			settings[key] = raw
		case "containers", "package_dependencies":
			// These version fields are preserved without adding a new editor for them.
			extra[key] = raw
		case "assets":
			if !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				var assets map[string]json.RawMessage
				if json.Unmarshal(raw, &assets) != nil || assets == nil {
					return nil, nil, ErrWorkerVersionContent
				}
				hasAssets = true
			}
		default:
			// Never replay lifecycle migrations or silently discard unknown configuration.
			return nil, nil, ErrWorkerUpdateUnsupported
		}
	}
	if hasAssets != content.HasAssets {
		return nil, nil, ErrWorkerVersionContent
	}
	return settings, extra, nil
}

func validateWorkerVersionSourceMaps(bundle WorkerBundle, maps []WorkerModule) error {
	if len(bundle.Modules)+len(maps) > MaxWorkerModules {
		return ErrWorkerVersionContent
	}
	seen, size := map[string]bool{}, 0
	for _, module := range bundle.Modules {
		seen[module.Name], size = true, size+len(module.Content)
	}
	for _, module := range maps {
		var value map[string]json.RawMessage
		if !ValidWorkerModuleName(module.Name) || seen[module.Name] || module.Type != "sourcemap" || !utf8.Valid(module.Content) || json.Unmarshal(module.Content, &value) != nil || value == nil || len(module.Content) > MaxWorkerSourceSize-size {
			return ErrWorkerVersionContent
		}
		seen[module.Name], size = true, size+len(module.Content)
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return ErrWorkerVersionContent
			}
		}
	}
	return nil
}

func PrepareWorkerVersionUpdate(name string, content WorkerVersionContent, scriptSettings json.RawMessage, input WorkerVersionUpdateInput) (WorkerVersionUpdatePlan, error) {
	if !ValidWorkerName(name) || validateWorkerVersionSourceMaps(content.Bundle, content.SourceMaps) != nil {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionContent
	}
	all := append(append([]WorkerModule{}, content.Bundle.Modules...), content.SourceMaps...)
	if content.ArtifactSHA256 != WorkerBundleHash(WorkerBundle{MainModule: content.Bundle.MainModule, Modules: all}) {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionContent
	}
	settings, extra, err := workerVersionUpdateSettings(content)
	if err != nil {
		return WorkerVersionUpdatePlan{}, err
	}
	if content.HasAssets && input.Assets == nil {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionAssetsPreserve
	}
	if err := mergeWorkerVersionScriptSettings(settings, scriptSettings); err != nil {
		return WorkerVersionUpdatePlan{}, err
	}
	var date string
	var flags []string
	_ = json.Unmarshal(settings["compatibility_date"], &date)
	if raw := settings["compatibility_flags"]; len(raw) > 0 && json.Unmarshal(raw, &flags) != nil {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionContent
	}
	if validateWorkerCompatibility(date, flags) != nil {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionContent
	}
	raw, _ := json.Marshal(settings)
	state := WorkerEditState{Worker: Worker{Name: name, HasModules: true, HasAssets: content.HasAssets, CompatibilityDate: date, Settings: raw}, ModuleName: content.Bundle.MainModule, Bundle: content.Bundle}
	if input.SourceMaps != nil && input.Source == nil && input.Bundle == nil {
		input.Bundle = &content.Bundle
	}
	update, err := PrepareWorkerUpdate(state, input.WorkerUpdateInput)
	if err != nil {
		return WorkerVersionUpdatePlan{}, err
	}
	maps := content.SourceMaps
	if input.SourceMaps != nil {
		maps = *input.SourceMaps
	} else if len(maps) > 0 && update.BundleSHA256 != content.BundleSHA256 {
		return WorkerVersionUpdatePlan{}, ErrWorkerVersionSourceMaps
	}
	if err := validateWorkerVersionSourceMaps(update.bundle, maps); err != nil {
		return WorkerVersionUpdatePlan{}, err
	}
	patch := map[string]json.RawMessage{}
	if change := input.ScriptSettings; change != nil {
		if change.Logpush != nil {
			patch["logpush"] = update.metadata["logpush"]
		}
		if change.Tags != nil {
			patch["tags"] = update.metadata["tags"]
		}
		if change.TailConsumers != nil {
			patch["tail_consumers"] = update.metadata["tail_consumers"]
		}
		if change.StreamingTailConsumers != nil {
			patch["streaming_tail_consumers"] = update.metadata["streaming_tail_consumers"]
		}
		if change.Observability.Present {
			patch["observability"] = update.metadata["observability"]
		}
	}
	var scriptPatch json.RawMessage
	if len(patch) > 0 {
		scriptPatch, _ = json.Marshal(patch)
	}
	modules := append(append([]WorkerModule{}, update.bundle.Modules...), maps...)
	runtimeDigest, scriptDigest, err := workerVersionConfigurationDigests(name, update.expectedSettings, extra, update.DurableObjectClasses)
	if err != nil {
		return WorkerVersionUpdatePlan{}, err
	}
	return WorkerVersionUpdatePlan{WorkerUpdatePlan: update, ArtifactSHA256: WorkerBundleHash(WorkerBundle{MainModule: update.MainModule, Modules: modules}), CombinedSettingsSHA256: workerDigest([]string{update.SettingsSHA256, workerDigest(extra)}), RuntimeSettingsSHA256: runtimeDigest, ScriptSettingsSHA256: scriptDigest, name: name, baseID: content.ID, baseNumber: content.Number, baseHasAssets: content.HasAssets, sourceMaps: append([]WorkerModule{}, maps...), extraSettings: extra, scriptSettingsPatch: scriptPatch}, nil
}

// A receipt confirms one upload, not the active deployment or script-settings patch.
// Orchestration must persist its intent before calling this and read back the exact IDs.
func (c *Client) UploadWorkerVersionUpdate(ctx context.Context, token, accountID, name string, plan WorkerVersionUpdatePlan, assetsJWT ...string) (WorkerVersionUploadReceipt, error) {
	if !ValidAccountID(accountID) || !ValidWorkerName(name) || plan.name != name || token == "" || !exactWorkerVersionID.MatchString(plan.baseID) || plan.baseNumber < 1 || ValidateWorkerBundle(plan.bundle) != nil || plan.BundleSHA256 != WorkerBundleHash(plan.bundle) || len(plan.metadata) == 0 {
		return WorkerVersionUploadReceipt{}, ErrWorkerUpdateUnsupported
	}
	if err := validateWorkerVersionSourceMaps(plan.bundle, plan.sourceMaps); err != nil {
		return WorkerVersionUploadReceipt{}, err
	}
	if plan.baseHasAssets && plan.Assets == nil {
		return WorkerVersionUploadReceipt{}, ErrWorkerVersionAssetsPreserve
	}
	metadata := map[string]json.RawMessage{}
	for key, raw := range plan.metadata {
		switch key {
		case "keep_assets", "logpush", "tags", "tail_consumers", "streaming_tail_consumers", "observability":
			// These are either unsupported by this API or independently non-versioned.
		default:
			metadata[key] = raw
		}
	}
	for key, raw := range plan.extraSettings {
		metadata[key] = raw
	}
	var bindings []map[string]json.RawMessage
	if json.Unmarshal(metadata["bindings"], &bindings) != nil || bindings == nil {
		return WorkerVersionUploadReceipt{}, ErrWorkerUpdateUnsupported
	}
	secrets := []UploadBinding{}
	for _, binding := range bindings {
		var kind, text string
		_ = json.Unmarshal(binding["type"], &kind)
		if kind == "inherit" {
			binding["version_id"], _ = json.Marshal(plan.baseID)
		} else if kind == "secret_text" {
			_ = json.Unmarshal(binding["text"], &text)
			secrets = append(secrets, UploadBinding{Type: kind, Value: text})
		}
	}
	metadata["bindings"], _ = json.Marshal(bindings)
	jwt := ""
	if plan.Assets != nil {
		if len(assetsJWT) != 1 || !validAssetsJWT(assetsJWT[0]) {
			return WorkerVersionUploadReceipt{}, ErrWorkerAssets
		}
		jwt = assetsJWT[0]
		metadata["assets"], _ = json.Marshal(map[string]any{"jwt": jwt, "config": plan.Assets.Config})
	} else if len(assetsJWT) != 0 {
		return WorkerVersionUploadReceipt{}, ErrWorkerAssets
	}
	data, err := json.Marshal(metadata)
	if err != nil || len(data) > 1<<20 {
		return WorkerVersionUploadReceipt{}, ErrWorkerUpdateUnsupported
	}
	modules := []map[string]string{}
	for _, module := range append(append([]WorkerModule{}, plan.bundle.Modules...), plan.sourceMaps...) {
		kind := workerModuleMIME[module.Type]
		if module.Type == "sourcemap" {
			kind = "application/source-map"
		}
		modules = append(modules, map[string]string{"name": module.Name, "content_type": kind, "content_base64": base64.StdEncoding.EncodeToString(module.Content)})
	}
	metadata["modules"], _ = json.Marshal(modules)
	data, err = json.Marshal(metadata)
	if err != nil || len(data) > workerVersionResponseLimit {
		return WorkerVersionUploadReceipt{}, ErrWorkerUpdateUnsupported
	}
	var result struct {
		ID             string                       `json:"id"`
		Number         int                          `json:"number"`
		CreatedAt      time.Time                    `json:"created_on"`
		Reconciliation *WorkerExportsReconciliation `json:"exports_reconciliation"`
	}
	endpoint := "/accounts/" + accountID + "/workers/workers/" + name + "/versions?deploy=true"
	if _, err := c.doWithResponseLimit(ctx, token, http.MethodPost, endpoint, "application/json", bytes.NewReader(data), nil, &result, workerVersionResponseLimit); err != nil {
		return WorkerVersionUploadReceipt{}, err
	}
	if !exactWorkerVersionID.MatchString(result.ID) || result.ID == plan.baseID || result.Number <= plan.baseNumber || result.CreatedAt.IsZero() {
		return WorkerVersionUploadReceipt{}, &Error{Status: http.StatusOK, InvalidResponse: true}
	}
	if plan.LiveExports == nil {
		result.Reconciliation = nil
	} else {
		if !ValidWorkerUpdateExportsReconciliation(result.Reconciliation, plan.LiveExports, plan.DurableObjectClasses) {
			return WorkerVersionUploadReceipt{}, invalidWorkerExportsResponse()
		}
		redactWorkerExportsNotices(result.Reconciliation, token, jwt, secrets)
		if !ValidWorkerUpdateExportsReconciliation(result.Reconciliation, plan.LiveExports, plan.DurableObjectClasses) {
			return WorkerVersionUploadReceipt{}, invalidWorkerExportsResponse()
		}
	}
	return WorkerVersionUploadReceipt{VersionID: result.ID, Number: result.Number, CreatedAt: result.CreatedAt, Reconciliation: result.Reconciliation, ScriptSettingsPending: len(plan.scriptSettingsPatch) > 0}, nil
}
