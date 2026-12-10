package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

// The upload ID and phase evidence are durable; upload inputs and settings patches are not.
type WorkerVersionUpdateState struct {
	BaseNumber                 int       `json:"baseNumber"`
	BeforeArtifactSHA256       string    `json:"beforeArtifactSha256"`
	ArtifactSHA256             string    `json:"artifactSha256"`
	RuntimeSettingsSHA256      string    `json:"runtimeSettingsSha256"`
	BeforeScriptSettingsSHA256 string    `json:"beforeScriptSettingsSha256"`
	ScriptSettingsSHA256       string    `json:"scriptSettingsSha256"`
	UploadedVersionID          string    `json:"uploadedVersionId,omitempty"`
	UploadedNumber             int       `json:"uploadedNumber,omitempty"`
	UploadedAt                 time.Time `json:"uploadedAt"`
	ScriptSettingsRequired     bool      `json:"scriptSettingsRequired"`
	ScriptSettingsSubmitted    bool      `json:"scriptSettingsSubmitted"`
	ScriptSettingsAccepted     bool      `json:"scriptSettingsAccepted"`
}

func validWorkerVersionUpdateState(update *WorkerUpdateState, status string) bool {
	v := update.Version
	if !cloudflareapi.ValidWorkerContentVersionID(update.Before.VersionID) || v.BaseNumber < 1 || !ValidFingerprint(v.BeforeArtifactSHA256) || !ValidFingerprint(v.ArtifactSHA256) || !ValidFingerprint(v.RuntimeSettingsSHA256) || !ValidFingerprint(v.BeforeScriptSettingsSHA256) || !ValidFingerprint(v.ScriptSettingsSHA256) || update.BundleSHA256 == "" {
		return false
	}
	if v.ScriptSettingsAccepted && !v.ScriptSettingsSubmitted || !v.ScriptSettingsRequired && (v.ScriptSettingsSubmitted || v.ScriptSettingsAccepted) {
		return false
	}
	if !update.UploadAccepted {
		return v.UploadedVersionID == "" && v.UploadedNumber == 0 && v.UploadedAt.IsZero() && !v.ScriptSettingsSubmitted && (status != "ready" || update.ResolvedBy == "rejected" || update.ResolvedBy == "acknowledged")
	}
	if !cloudflareapi.ValidWorkerContentVersionID(v.UploadedVersionID) || v.UploadedVersionID == update.Before.VersionID || v.UploadedNumber <= v.BaseNumber || v.UploadedAt.IsZero() {
		return false
	}
	if status == "ready" && update.ResolvedBy == "verified" {
		return update.ResultVersionID == v.UploadedVersionID && (!v.ScriptSettingsRequired || v.ScriptSettingsSubmitted)
	}
	return update.ResolvedBy != "rejected"
}

func (m *Manager) updateWorkerVersion(ctx context.Context, record *Record, credential Credential, request WorkerUpdateRequest, built *BuildSource, run *tasks.Run) (Record, error) {
	state, err := m.Client.ReadWorkerVersionEditState(ctx, credential.Token, record.AccountID, record.Name)
	if err != nil {
		return *record, err
	}
	if state.VersionID != request.BaseVersionID || state.Fingerprint != request.Fingerprint {
		return *record, cloudflareapi.ErrWorkerUpdateChanged
	}
	plan, err := cloudflareapi.PrepareWorkerVersionUpdate(record.Name, state.VersionContent, state.ScriptSettings, cloudflareapi.WorkerVersionUpdateInput{WorkerUpdateInput: request.WorkerUpdateInput, SourceMaps: request.SourceMaps})
	if err != nil {
		return *record, err
	}
	if plan.HasStreamingTail && m.BeforeWorkerStreamingTail != nil {
		if err := m.BeforeWorkerStreamingTail(); err != nil {
			return *record, err
		}
	}
	if plan.HasExtendedObservability && m.BeforeWorkerObservability != nil {
		if err := m.BeforeWorkerObservability(); err != nil {
			return *record, err
		}
	}
	_, beforeScript, err := cloudflareapi.WorkerVersionStateDigests(state, nil)
	if err != nil {
		return *record, err
	}
	var live *WorkerLiveExportsState
	if plan.LiveExports != nil {
		var namespaces []cloudflareapi.WorkerLiveNamespace
		if len(plan.DurableObjectClasses) > 0 {
			namespaces, err = m.Client.ReadWorkerClassUpdateNamespaces(ctx, credential.Token, record.AccountID, record.Name, plan.LiveExports, plan.DurableObjectClasses)
		} else {
			namespaces, err = m.Client.ReadWorkerLiveNamespaces(ctx, credential.Token, record.AccountID, record.Name, plan.LiveExports)
		}
		if err != nil {
			return *record, err
		}
		live = &WorkerLiveExportsState{Exports: plan.LiveExports, Namespaces: namespaces, AddedClasses: plan.DurableObjectClasses}
	}
	if err := run.Phase("saving_worker_snapshot", true); err != nil {
		return *record, err
	}
	if err := m.saveWorkerVersionSnapshot(record, credential, state, run.ID()); err != nil {
		return *record, err
	}
	jwt := ""
	if request.Assets != nil {
		jwt, err = m.Client.UploadWorkerAssets(ctx, credential.Token, record.AccountID, record.Name, *request.Assets, func(done, total int) error {
			return run.Phase("uploading_worker_assets", true)
		})
		if err != nil {
			return *record, err
		}
	}
	latest, err := m.Client.ReadWorkerVersionEditState(ctx, credential.Token, record.AccountID, record.Name)
	if err != nil {
		return *record, err
	}
	if latest.Fingerprint != state.Fingerprint {
		return *record, cloudflareapi.ErrWorkerUpdateChanged
	}
	if live != nil {
		if err := m.verifyWorkerUpdateNamespaces(ctx, credential.Token, record.AccountID, latest.Worker, live, true); err != nil {
			return *record, err
		}
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, record.AccountID, queueUploads(request.Queues)); err != nil {
		return *record, err
	}
	if err := run.Phase("updating_worker", false); err != nil {
		return *record, err
	}
	record.Schema, record.Status, record.TaskID = max(record.Schema, 26), "deploying", run.ID()
	if plan.HasStreamingTail {
		record.Schema = max(record.Schema, 27)
	}
	if plan.HasExtendedObservability {
		record.Schema = max(record.Schema, 28)
	}
	if built != nil {
		record.BuildSource = built
	}
	record.Update = &WorkerUpdateState{
		Before:     WorkerVersionSnapshot{VersionID: state.VersionID, DeploymentID: state.DeploymentID, SourceSHA256: state.SourceSHA256, SettingsSHA256: state.SettingsSHA256, BundleSHA256: state.BundleSHA256},
		ModuleName: plan.MainModule, SourceSHA256: plan.SourceSHA256, SettingsSHA256: plan.SettingsSHA256, BundleSHA256: plan.BundleSHA256,
		HadAssets: state.Worker.HasAssets, NeedsAcceptance: plan.NeedsAcceptance, StartedAt: time.Now().UTC(),
		Resources: request.Resources, Assets: plan.Assets, DurableObjects: request.DurableObjects, Queues: request.Queues, LiveExports: live,
		Version: &WorkerVersionUpdateState{BaseNumber: state.VersionNumber, BeforeArtifactSHA256: state.ArtifactSHA256, ArtifactSHA256: plan.ArtifactSHA256, RuntimeSettingsSHA256: plan.RuntimeSettingsSHA256, BeforeScriptSettingsSHA256: beforeScript, ScriptSettingsSHA256: plan.ScriptSettingsSHA256, ScriptSettingsRequired: len(plan.ScriptSettingsPatch()) > 0},
	}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return *record, err
	}
	var receipt cloudflareapi.WorkerVersionUploadReceipt
	if request.Assets != nil {
		receipt, err = m.Client.UploadWorkerVersionUpdate(ctx, credential.Token, record.AccountID, record.Name, plan, jwt)
	} else {
		receipt, err = m.Client.UploadWorkerVersionUpdate(ctx, credential.Token, record.AccountID, record.Name, plan)
	}
	if err != nil {
		if isDefiniteWorkerRejection(err) {
			record.Status, record.TaskID, record.Update.ResolvedBy = "ready", "", "rejected"
			return *record, errors.Join(err, m.saveWorkerOutcome(record, credential))
		}
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	v := record.Update.Version
	record.Update.UploadAccepted = true
	v.UploadedVersionID, v.UploadedNumber, v.UploadedAt = receipt.VersionID, receipt.Number, receipt.CreatedAt
	if live != nil {
		live.Reconciliation = receipt.Reconciliation
	}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	if v.ScriptSettingsRequired {
		_, actualScript, err := m.readWorkerVersionUpdate(ctx, record, credential)
		if err != nil {
			return *record, m.markWorkerOutcomeUnknown(record, credential, err)
		}
		if actualScript != v.BeforeScriptSettingsSHA256 {
			return *record, m.markWorkerOutcomeUnknown(record, credential, cloudflareapi.ErrWorkerUpdateChanged)
		}
		if err := run.Phase("applying_worker_script_settings", false); err != nil {
			return *record, m.markWorkerOutcomeUnknown(record, credential, err)
		}
		v.ScriptSettingsSubmitted = true
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return *record, m.markWorkerOutcomeUnknown(record, credential, err)
		}
		if err := m.Client.ApplyWorkerVersionScriptSettings(ctx, credential.Token, record.AccountID, record.Name, plan); err != nil {
			return *record, m.markWorkerOutcomeUnknown(record, credential, err)
		}
		v.ScriptSettingsAccepted = true
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return *record, m.markWorkerOutcomeUnknown(record, credential, err)
		}
	}
	if err := run.Phase("verifying_worker_update", false); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	if _, err := m.verifyWorkerVersionUpdate(ctx, record, credential); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	return *record, nil
}

func (m *Manager) readWorkerVersionUpdate(ctx context.Context, record *Record, credential Credential) (cloudflareapi.WorkerVersionEditState, string, error) {
	update, v := record.Update, record.Update.Version
	if !update.UploadAccepted || v.UploadedVersionID == "" {
		return cloudflareapi.WorkerVersionEditState{}, "", ErrWorkerPending
	}
	state, err := m.Client.ReadWorkerVersionUpdateState(ctx, credential.Token, record.AccountID, record.Name, v.UploadedVersionID)
	if err != nil {
		return state, "", err
	}
	var classes []cloudflareapi.WorkerDurableObjectClass
	if update.LiveExports != nil {
		classes = update.LiveExports.AddedClasses
	}
	runtimeDigest, scriptDigest, err := cloudflareapi.WorkerVersionStateDigests(state, classes)
	if err != nil {
		return state, "", err
	}
	if state.VersionNumber != v.UploadedNumber || !state.VersionContent.CreatedAt.Equal(v.UploadedAt) || state.ModuleName != update.ModuleName || state.SourceSHA256 != update.SourceSHA256 || state.BundleSHA256 != update.BundleSHA256 || state.ArtifactSHA256 != v.ArtifactSHA256 || runtimeDigest != v.RuntimeSettingsSHA256 || state.Worker.HasAssets != (update.HadAssets || update.Assets != nil) {
		return state, "", cloudflareapi.ErrWorkerUpdateChanged
	}
	if update.Assets != nil {
		var metadata struct {
			Assets struct {
				Config json.RawMessage `json:"config"`
			} `json:"assets"`
		}
		if json.Unmarshal(state.VersionContent.Metadata, &metadata) != nil {
			return state, "", cloudflareapi.ErrWorkerUpdateChanged
		}
		var config struct {
			cloudflareapi.WorkerAssetsConfig
			BasePath *string `json:"base_path"`
		}
		// Do not silently discard asset routing fields during final verification.
		decoder := json.NewDecoder(bytes.NewReader(metadata.Assets.Config))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&config) != nil || config.WorkerAssetsConfig != update.Assets.Config || config.BasePath != nil && *config.BasePath != "/" {
			return state, "", cloudflareapi.ErrWorkerUpdateChanged
		}
	}
	if update.LiveExports != nil {
		if err := m.verifyWorkerUpdateNamespaces(ctx, credential.Token, record.AccountID, state.Worker, update.LiveExports, false); err != nil {
			return state, "", err
		}
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, record.AccountID, queueUploads(update.Queues)); err != nil {
		return state, "", err
	}
	return state, scriptDigest, nil
}

func (m *Manager) verifyWorkerVersionUpdate(ctx context.Context, record *Record, credential Credential) (*cloudflareapi.WorkerEditState, error) {
	v := record.Update.Version
	if v.ScriptSettingsRequired && !v.ScriptSettingsSubmitted {
		return nil, ErrWorkerPending
	}
	state, scriptDigest, err := m.readWorkerVersionUpdate(ctx, record, credential)
	if err != nil {
		return nil, err
	}
	if scriptDigest != v.ScriptSettingsSHA256 {
		return nil, cloudflareapi.ErrWorkerUpdateChanged
	}
	return m.completeWorkerUpdate(record, credential, state.WorkerEditState)
}
