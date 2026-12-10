package apps

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type WorkerHistoryConfiguration struct {
	WorkerFingerprint  string                  `json:"workerFingerprint"`
	ContentFingerprint string                  `json:"contentFingerprint"`
	Routing            WorkerRoutingProjection `json:"routing"`
	Crons              WorkerHistoryCrons      `json:"crons"`
}

type WorkerHistoryCrons struct {
	Items             []cloudflareapi.WorkerCron `json:"items"`
	SourceFingerprint string                     `json:"sourceFingerprint"`
	Editable          bool                       `json:"editable"`
	Digest            string                     `json:"digest"`
}

func workerHistoryCronsDigest(accountID, name string, crons WorkerHistoryCrons) string {
	crons.Digest = ""
	data, _ := json.Marshal([]any{accountID, name, crons})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func validWorkerHistoryCrons(accountID, name string, crons WorkerHistoryCrons) bool {
	if crons.Items == nil || !ValidFingerprint(crons.SourceFingerprint) || !ValidFingerprint(crons.Digest) || crons.Digest != workerHistoryCronsDigest(accountID, name, crons) {
		return false
	}
	values := cronValues(crons.Items)
	normalized, err := cloudflareapi.NormalizeWorkerCrons(values)
	return err == nil && slices.Equal(values, normalized) && (!crons.Editable || !slices.ContainsFunc(crons.Items, func(item cloudflareapi.WorkerCron) bool { return !item.Editable }))
}

func workerConfigurationFingerprint(document WorkerHistoryDocument, entry WorkerHistoryEntry) string {
	data, _ := json.Marshal([]any{document.AccountID, document.Name, document.ScriptType, document.Configuration,
		entry.BundleSHA256, entry.SettingsSHA256, entry.VersionID, entry.DeploymentID,
		entry.VersionNumber, entry.SourceMapCount, entry.ArtifactSHA256, entry.CombinedSettingsSHA256, entry.HasAssets})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func normalizeWorkerConfigurationHistory(document *WorkerHistoryDocument, entry WorkerHistoryEntry) error {
	configuration := document.Configuration
	if document.Schema != 5 || entry.Purpose != "configuration" || configuration == nil || document.Deletion != nil || document.Crons != nil || !ValidFingerprint(configuration.WorkerFingerprint) || !ValidFingerprint(configuration.ContentFingerprint) || configuration.Routing.AccountID != document.AccountID || configuration.Routing.Name != document.Name || ValidateWorkerRoutingProjection(configuration.Routing) != nil || !validWorkerHistoryCrons(document.AccountID, document.Name, configuration.Crons) || len(configuration.Routing.Domains) != entry.DomainCount || len(configuration.Routing.Routes) != entry.RouteCount || len(configuration.Crons.Items) != entry.CronCount {
		return ErrWorkerHistory
	}
	if document.Version != nil {
		versionDocument, versionEntry := *document, entry
		versionDocument.Schema, versionDocument.Configuration = 4, nil
		versionEntry.Purpose, versionEntry.Fingerprint = "version", configuration.ContentFingerprint
		versionEntry.DomainCount, versionEntry.RouteCount, versionEntry.CronCount = 0, 0, 0
		if !validWorkerHistoryPurpose(versionEntry, 4) || normalizeWorkerVersionHistory(&versionDocument, versionEntry) != nil {
			return ErrWorkerHistory
		}
		document.Version, document.Settings = versionDocument.Version, versionDocument.Settings
		document.VersionMetadata, document.VersionScriptSettings = versionDocument.VersionMetadata, versionDocument.VersionScriptSettings
	} else if document.ScriptType != "service_worker" || entry.VersionID != "" || entry.DeploymentID != "" || len(document.VersionMetadata) != 0 || len(document.VersionScriptSettings) != 0 || entry.VersionNumber != 0 || entry.SourceMapCount != 0 || entry.ArtifactSHA256 != "" || entry.CombinedSettingsSHA256 != "" {
		return ErrWorkerHistory
	}
	if workerConfigurationFingerprint(*document, entry) != entry.Fingerprint {
		return ErrWorkerHistory
	}
	return nil
}

// Uses the same immutable payloads, retention and account/revision write guards.
func (m *Manager) saveWorkerConfigurationSnapshot(record *Record, credential Credential, snapshot workerConfigurationState, taskID string, preserveSnapshot ...string) (WorkerHistoryEntry, error) {
	if record == nil || !taskIDPattern.MatchString(taskID) || snapshot.Worker.Name != record.Name || snapshot.Worker.Fingerprint != record.Fingerprint || snapshot.Routing.Name != record.Name || snapshot.Routing.Tag != snapshot.Worker.Tag {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	routing, err := ProjectWorkerRouting(record.AccountID, snapshot.Routing)
	if err != nil {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	crons := WorkerHistoryCrons{Items: append([]cloudflareapi.WorkerCron{}, snapshot.Crons.Items...), SourceFingerprint: snapshot.Crons.Fingerprint, Editable: snapshot.Crons.Editable}
	crons.Digest = workerHistoryCronsDigest(record.AccountID, record.Name, crons)
	state := snapshot.Content
	settings, err := cloudflareapi.WorkerSnapshotSettings(state.Worker.Settings)
	if err != nil || cloudflareapi.ValidateWorkerBundle(state.Bundle) != nil || state.BundleSHA256 != cloudflareapi.WorkerBundleHash(state.Bundle) || !ValidFingerprint(state.SettingsSHA256) || !ValidFingerprint(state.Fingerprint) {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	payload := workerHistoryPayload{WorkerHistoryDocument: WorkerHistoryDocument{
		Schema: 5, ID: taskID, AccountID: record.AccountID, Name: record.Name, ScriptType: "service_worker", Bundle: state.Bundle, Settings: settings,
		Configuration: &WorkerHistoryConfiguration{WorkerFingerprint: snapshot.Worker.Fingerprint, ContentFingerprint: state.Fingerprint, Routing: routing, Crons: crons},
	}}
	entry := WorkerHistoryEntry{Purpose: "configuration", ID: taskID, AccountID: record.AccountID, Name: record.Name, CreatedAt: time.Now().UTC(), BundleSHA256: state.BundleSHA256, SettingsSHA256: state.SettingsSHA256, ModuleCount: len(state.Bundle.Modules), HasAssets: state.Worker.HasAssets, DomainCount: len(routing.Domains), RouteCount: len(routing.Routes), CronCount: len(crons.Items)}
	if snapshot.Version != nil {
		fixed := snapshot.Version
		if !snapshot.Worker.HasModules || state.Fingerprint != fixed.Fingerprint {
			return WorkerHistoryEntry{}, ErrWorkerHistory
		}
		payload.ScriptType = "modules"
		payload.Version = &WorkerHistoryVersion{Number: fixed.VersionNumber, CreatedAt: fixed.VersionContent.CreatedAt, SourceMaps: fixed.SourceMaps}
		payload.VersionMetadata, payload.VersionScriptSettings = fixed.VersionContent.Metadata, fixed.ScriptSettings
		entry.VersionID, entry.DeploymentID, entry.VersionNumber = fixed.VersionID, fixed.DeploymentID, fixed.VersionNumber
		entry.SourceMapCount, entry.ArtifactSHA256, entry.CombinedSettingsSHA256 = len(fixed.SourceMaps), fixed.ArtifactSHA256, fixed.CombinedSettingsSHA256
	} else if snapshot.Worker.HasModules || state.Worker.HasModules || state.Worker.Name != record.Name || state.Fingerprint != cloudflareapi.WorkerDeletionIdentity(state.Worker) {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	entry.Fingerprint = workerConfigurationFingerprint(payload.WorkerHistoryDocument, entry)
	data, err := json.Marshal(payload)
	if err != nil || len(data) > maxWorkerSnapshotSize {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	entry.Size, entry.SHA256 = len(data), fmt.Sprintf("%x", sha256.Sum256(data))
	document := payload.WorkerHistoryDocument
	document.VersionMetadata, document.VersionScriptSettings = payload.VersionMetadata, payload.VersionScriptSettings
	if normalizeWorkerConfigurationHistory(&document, entry) != nil {
		return WorkerHistoryEntry{}, ErrWorkerHistory
	}
	if err := m.saveWorkerHistoryData(record, credential, taskID, entry, data, preserveSnapshot...); err != nil {
		return WorkerHistoryEntry{}, err
	}
	return entry, nil
}

func validWorkerConfigurationEntry(item WorkerHistoryEntry) bool {
	if item.HasCronSnapshot || item.DomainCount < 0 || item.DomainCount > 10000 || item.RouteCount < 0 || item.RouteCount > 10000 || item.CronCount < 0 || item.CronCount > cloudflareapi.MaxWorkerCrons {
		return false
	}
	if item.VersionID == "" {
		return item.DeploymentID == "" && item.VersionNumber == 0 && item.SourceMapCount == 0 && item.ArtifactSHA256 == "" && item.CombinedSettingsSHA256 == ""
	}
	version := item
	version.Purpose, version.DomainCount, version.RouteCount, version.CronCount = "version", 0, 0, 0
	return validWorkerHistoryPurpose(version, 4)
}
