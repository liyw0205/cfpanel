package apps

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func workerHistorySettingsEqual(a, b json.RawMessage) bool {
	if !json.Valid(a) || !json.Valid(b) {
		return false
	}
	canonical := func(raw json.RawMessage) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	left, leftErr := canonical(a)
	right, rightErr := canonical(b)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}

func normalizeWorkerVersionHistory(document *WorkerHistoryDocument, entry WorkerHistoryEntry) error {
	version := document.Version
	if document.Schema != 4 || document.ScriptType != "modules" || document.Deletion != nil || document.Crons != nil || version == nil || version.Number != entry.VersionNumber || version.CreatedAt.IsZero() || len(version.SourceMaps) != entry.SourceMapCount {
		return ErrWorkerHistory
	}
	content := cloudflareapi.WorkerVersionContent{
		ID: entry.VersionID, Number: version.Number, CreatedAt: version.CreatedAt,
		Bundle: document.Bundle, SourceMaps: version.SourceMaps,
		BundleSHA256: entry.BundleSHA256, ArtifactSHA256: entry.ArtifactSHA256,
		HasAssets: entry.HasAssets, Metadata: document.VersionMetadata,
	}
	state, err := cloudflareapi.WorkerVersionSnapshotState(document.Name, entry.DeploymentID, content, document.VersionScriptSettings)
	if err != nil || state.Fingerprint != entry.Fingerprint || state.SettingsSHA256 != entry.SettingsSHA256 || state.CombinedSettingsSHA256 != entry.CombinedSettingsSHA256 || !workerHistorySettingsEqual(document.Settings, state.Worker.Settings) {
		return ErrWorkerHistory
	}
	document.Version.SourceMaps = state.SourceMaps
	document.Settings = state.Worker.Settings
	document.VersionMetadata, document.VersionScriptSettings = state.VersionContent.Metadata, state.ScriptSettings
	return nil
}

// Persist all addressed-version inputs before any upload. No cloud operation is performed.
func (m *Manager) saveWorkerVersionSnapshot(record *Record, credential Credential, state cloudflareapi.WorkerVersionEditState, taskID string) error {
	if !taskIDPattern.MatchString(taskID) || record == nil {
		return ErrWorkerHistory
	}
	safe, err := cloudflareapi.WorkerVersionSnapshotState(record.Name, state.DeploymentID, state.VersionContent, state.ScriptSettings)
	if err != nil || safe.Fingerprint != state.Fingerprint || safe.VersionID != state.VersionID || safe.VersionNumber != state.VersionNumber || safe.BundleSHA256 != state.BundleSHA256 || safe.ArtifactSHA256 != state.ArtifactSHA256 || safe.SettingsSHA256 != state.SettingsSHA256 || safe.CombinedSettingsSHA256 != state.CombinedSettingsSHA256 {
		return ErrWorkerHistory
	}
	modules := append(append([]cloudflareapi.WorkerModule{}, state.Bundle.Modules...), state.SourceMaps...)
	if state.Worker.Name != record.Name || state.ModuleName != safe.ModuleName || state.Source != safe.Source || state.SourceSHA256 != safe.SourceSHA256 || cloudflareapi.ValidateWorkerBundle(state.Bundle) != nil || cloudflareapi.WorkerBundleHash(state.Bundle) != safe.BundleSHA256 || cloudflareapi.WorkerBundleHash(cloudflareapi.WorkerBundle{MainModule: state.Bundle.MainModule, Modules: modules}) != safe.ArtifactSHA256 || !workerHistorySettingsEqual(state.Worker.Settings, safe.Worker.Settings) {
		return ErrWorkerHistory
	}
	payload := workerHistoryPayload{
		WorkerHistoryDocument: WorkerHistoryDocument{
			Schema: 4, ID: taskID, AccountID: record.AccountID, Name: record.Name,
			Bundle: safe.Bundle, Settings: safe.Worker.Settings, ScriptType: "modules",
			Version: &WorkerHistoryVersion{Number: safe.VersionNumber, CreatedAt: safe.VersionContent.CreatedAt, SourceMaps: safe.SourceMaps},
		},
		VersionMetadata: safe.VersionContent.Metadata, VersionScriptSettings: safe.ScriptSettings,
	}
	data, err := json.Marshal(payload)
	if err != nil || len(data) > maxWorkerSnapshotSize {
		return ErrWorkerHistory
	}
	entry := WorkerHistoryEntry{
		Purpose: "version", ID: taskID, AccountID: record.AccountID, Name: record.Name,
		CreatedAt: time.Now().UTC(), VersionID: safe.VersionID, DeploymentID: safe.DeploymentID,
		Fingerprint: safe.Fingerprint, BundleSHA256: safe.BundleSHA256, SettingsSHA256: safe.SettingsSHA256,
		VersionNumber: safe.VersionNumber, SourceMapCount: len(safe.SourceMaps), ArtifactSHA256: safe.ArtifactSHA256,
		CombinedSettingsSHA256: safe.CombinedSettingsSHA256, ModuleCount: len(safe.Bundle.Modules), HasAssets: safe.Worker.HasAssets,
		Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
	}
	return m.saveWorkerHistoryData(record, credential, taskID, entry, data)
}
