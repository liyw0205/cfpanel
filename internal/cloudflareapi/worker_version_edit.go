package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

// This is an explicit editor response, not a durable intent or task result.
// Private baselines are needed for a version-addressed upload, never scripts inherit.
type WorkerVersionEditState struct {
	WorkerEditState
	VersionNumber          int                  `json:"versionNumber"`
	SourceMaps             []WorkerModule       `json:"sourceMaps"`
	ArtifactSHA256         string               `json:"artifactSha256"`
	CombinedSettingsSHA256 string               `json:"combinedSettingsSha256"`
	VersionContent         WorkerVersionContent `json:"-"`
	ScriptSettings         json.RawMessage      `json:"-"`
}

func mergeWorkerVersionScriptSettings(settings map[string]json.RawMessage, raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	var view WorkerScriptSettings
	if len(raw) > 1<<20 || json.Unmarshal(raw, &fields) != nil || fields == nil || json.Unmarshal(raw, &view) != nil {
		return ErrWorkerUpdateUnsupported
	}
	for key, value := range fields {
		switch key {
		case "logpush", "tags", "tail_consumers", "streaming_tail_consumers", "observability":
			settings[key] = value
		default:
			return ErrWorkerUpdateUnsupported
		}
	}
	return nil
}

func deployedWorkerVersion(items []WorkerDeployment) (version, deployment string, err error) {
	if len(items) == 0 || len(items[0].Versions) != 1 || items[0].Versions[0].Percentage != 100 || !exactWorkerVersionID.MatchString(items[0].Versions[0].VersionID) || !ValidWorkerVersionID(items[0].ID) {
		return "", "", ErrWorkerVersionConflict
	}
	return items[0].Versions[0].VersionID, items[0].ID, nil
}

func workerVersionEditState(name, deployment string, content WorkerVersionContent, script json.RawMessage) (WorkerVersionEditState, error) {
	settings, extra, err := workerVersionUpdateSettings(content)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	if err := validateWorkerVersionSourceMaps(content.Bundle, content.SourceMaps); err != nil {
		return WorkerVersionEditState{}, err
	}
	modules := append(append([]WorkerModule{}, content.Bundle.Modules...), content.SourceMaps...)
	if content.ArtifactSHA256 != WorkerBundleHash(WorkerBundle{MainModule: content.Bundle.MainModule, Modules: modules}) {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	if err := mergeWorkerVersionScriptSettings(settings, script); err != nil {
		return WorkerVersionEditState{}, err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	worker, err := readWorkerSettings(Worker{Name: name, ModifiedAt: content.CreatedAt.UTC().Format(time.RFC3339Nano), HasModules: true, HasAssets: content.HasAssets, Settings: raw})
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	digest, err := workerSettingsDigest(raw)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(content.Metadata, &metadata)
	// List ETags and settings describe latest, not this version. Hash the pinned baseline.
	worker.Fingerprint = workerDigest([]any{name, digest, workerDigest(extra), workerDigest(metadata["assets"]), content.ID, content.Number, worker.ModifiedAt})
	source := WorkerBundleEntry(content.Bundle)
	state := WorkerVersionEditState{
		WorkerEditState: WorkerEditState{Worker: worker, Source: source, ModuleName: content.Bundle.MainModule, VersionID: content.ID, DeploymentID: deployment, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), SettingsSHA256: digest, Bundle: content.Bundle, BundleSHA256: content.BundleSHA256},
		VersionNumber:   content.Number, SourceMaps: content.SourceMaps, ArtifactSHA256: content.ArtifactSHA256,
		CombinedSettingsSHA256: workerDigest([]string{digest, workerDigest(extra)}),
		VersionContent:         content, ScriptSettings: bytes.Clone(script),
	}
	state.Fingerprint = workerDigest([]any{worker.Fingerprint, state.CombinedSettingsSHA256, state.ArtifactSHA256, workerDigest(metadata["assets"]), content.ID, content.Number, deployment})
	return state, nil
}

// Read only the single deployed version, even after rollback or a newer draft.
// Rechecking the version, independent settings and deployment rejects mixed baselines.
func (c *Client) ReadWorkerVersionEditState(ctx context.Context, token, accountID, name string) (WorkerVersionEditState, error) {
	return c.readWorkerVersionEditState(ctx, token, accountID, name, "")
}

// A known upload must be read by its full ID, not inferred from a newer deployment.
func (c *Client) ReadWorkerVersionUpdateState(ctx context.Context, token, accountID, name, versionID string) (WorkerVersionEditState, error) {
	if !exactWorkerVersionID.MatchString(versionID) {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	return c.readWorkerVersionEditState(ctx, token, accountID, name, versionID)
}

func (c *Client) readWorkerVersionEditState(ctx context.Context, token, accountID, name, expectedVersion string) (WorkerVersionEditState, error) {
	if token == "" || !ValidAccountID(accountID) || !ValidWorkerName(name) {
		return WorkerVersionEditState{}, ErrWorkerVersionContent
	}
	items, err := c.WorkerDeployments(ctx, token, accountID, name)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	version, deployment, err := deployedWorkerVersion(items)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	if expectedVersion != "" && version != expectedVersion {
		return WorkerVersionEditState{}, ErrWorkerUpdateChanged
	}
	content, err := c.ReadWorkerVersionContent(ctx, token, accountID, name, version)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	script, err := c.ReadWorkerScriptSettings(ctx, token, accountID, name)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	state, err := workerVersionEditState(name, deployment, content, script)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	content, err = c.ReadWorkerVersionContent(ctx, token, accountID, name, version)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	script, err = c.ReadWorkerScriptSettings(ctx, token, accountID, name)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	latest, err := workerVersionEditState(name, deployment, content, script)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	if latest.Fingerprint != state.Fingerprint {
		return WorkerVersionEditState{}, ErrWorkerUpdateChanged
	}
	items, err = c.WorkerDeployments(ctx, token, accountID, name)
	if err != nil {
		return WorkerVersionEditState{}, err
	}
	nextVersion, nextDeployment, err := deployedWorkerVersion(items)
	if err != nil || nextVersion != version || nextDeployment != deployment {
		return WorkerVersionEditState{}, ErrWorkerUpdateChanged
	}
	return state, nil
}
