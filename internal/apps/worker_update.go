package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

// Previous versions remain on Cloudflare. This reference is not a local backup
// of source or unreadable secrets and must not be advertised as one.
type WorkerVersionSnapshot struct {
	VersionID      string `json:"versionId"`
	DeploymentID   string `json:"deploymentId"`
	SourceSHA256   string `json:"sourceSha256"`
	SettingsSHA256 string `json:"settingsSha256"`
	BundleSHA256   string `json:"bundleSha256,omitempty"`
}

type WorkerUpdateState struct {
	Before             WorkerVersionSnapshot                     `json:"before"`
	ModuleName         string                                    `json:"moduleName"`
	SourceSHA256       string                                    `json:"sourceSha256"`
	SettingsSHA256     string                                    `json:"settingsSha256"`
	BundleSHA256       string                                    `json:"bundleSha256,omitempty"`
	HadAssets          bool                                      `json:"hadAssets"`
	NeedsAcceptance    bool                                      `json:"needsAcceptance"`
	UploadAccepted     bool                                      `json:"uploadAccepted"`
	ResultVersionID    string                                    `json:"resultVersionId,omitempty"`
	ResultDeploymentID string                                    `json:"resultDeploymentId,omitempty"`
	ResolvedBy         string                                    `json:"resolvedBy,omitempty"`
	StartedAt          time.Time                                 `json:"startedAt"`
	Resources          []cloudflareapi.WorkerResourceChange      `json:"resources,omitempty"`
	Assets             *cloudflareapi.WorkerAssetsSummary        `json:"assets,omitempty"`
	DurableObjects     []cloudflareapi.WorkerDurableObjectChange `json:"durableObjects,omitempty"`
	Queues             []cloudflareapi.WorkerQueueChange         `json:"queues,omitempty"`
	LiveExports        *WorkerLiveExportsState                   `json:"liveExports,omitempty"`
	Version            *WorkerVersionUpdateState                 `json:"version,omitempty"`
}

func validWorkerAssetsSummary(summary *cloudflareapi.WorkerAssetsSummary) bool {
	return summary != nil && ValidFingerprint(summary.SHA256) && cloudflareapi.ValidWorkerAssetsSettings(summary.Binding, summary.Config)
}

func validWorkerUpdateState(update *WorkerUpdateState, status string) bool {
	if update.Version != nil && !validWorkerVersionUpdateState(update, status) {
		return false
	}
	if len(update.Queues) > 0 && cloudflareapi.ValidateWorkerUpdate(cloudflareapi.WorkerUpdateInput{Queues: update.Queues}) != nil {
		return false
	}
	if !validWorkerLiveExportsState(update.LiveExports) || update.LiveExports != nil && (update.LiveExports.Reconciliation != nil) != update.UploadAccepted {
		return false
	}
	if update.LiveExports != nil && len(update.LiveExports.AddedClasses) > 0 && cloudflareapi.ValidateWorkerUpdate(cloudflareapi.WorkerUpdateInput{DurableObjectClasses: update.LiveExports.AddedClasses, DurableObjects: update.DurableObjects, Resources: update.Resources}) != nil {
		return false
	}
	if len(update.DurableObjects) > 0 && cloudflareapi.ValidateWorkerUpdate(cloudflareapi.WorkerUpdateInput{DurableObjects: update.DurableObjects}) != nil {
		return false
	}
	if update.Assets != nil && (!validWorkerAssetsSummary(update.Assets) || !update.NeedsAcceptance) {
		return false
	}
	if len(update.Resources) > 0 && cloudflareapi.ValidateWorkerUpdate(cloudflareapi.WorkerUpdateInput{Resources: update.Resources}) != nil {
		return false
	}
	if update.BundleSHA256 != "" && (!ValidFingerprint(update.BundleSHA256) || !ValidFingerprint(update.Before.BundleSHA256)) || update.Before.BundleSHA256 != "" && update.BundleSHA256 == "" {
		return false
	}
	if !cloudflareapi.ValidWorkerVersionID(update.Before.VersionID) || !cloudflareapi.ValidWorkerVersionID(update.Before.DeploymentID) || !ValidFingerprint(update.Before.SourceSHA256) || !ValidFingerprint(update.Before.SettingsSHA256) || !ValidFingerprint(update.SourceSHA256) || !ValidFingerprint(update.SettingsSHA256) || update.StartedAt.IsZero() || !cloudflareapi.ValidWorkerModuleName(update.ModuleName) {
		return false
	}
	if status == "unknown" || status == "deploying" {
		return update.ResolvedBy == "" && update.ResultVersionID == "" && update.ResultDeploymentID == ""
	}
	if status != "ready" {
		return false
	}
	switch update.ResolvedBy {
	case "verified":
		return cloudflareapi.ValidWorkerVersionID(update.ResultVersionID) && cloudflareapi.ValidWorkerVersionID(update.ResultDeploymentID) && update.ResultVersionID != update.Before.VersionID && (!update.NeedsAcceptance || update.UploadAccepted)
	case "rejected", "acknowledged":
		return update.ResultVersionID == "" && update.ResultDeploymentID == ""
	default:
		return false
	}
}

type WorkerEditor struct {
	cloudflareapi.WorkerEditState
	Revision      int64                                     `json:"revision"`
	LiveExports   map[string]cloudflareapi.WorkerLiveExport `json:"liveExports,omitempty"`
	Versioned     bool                                      `json:"versioned,omitempty"`
	VersionNumber int                                       `json:"versionNumber,omitempty"`
	SourceMaps    []cloudflareapi.WorkerModule              `json:"sourceMaps,omitempty"`
}

func (m *Manager) ReadWorkerEditor(ctx context.Context, id, name string) (WorkerEditor, error) {
	return m.readWorkerEditor(ctx, id, name, false)
}

func (m *Manager) ReadWorkerVersionEditor(ctx context.Context, id, name string) (WorkerEditor, error) {
	return m.readWorkerEditor(ctx, id, name, true)
}

func (m *Manager) readWorkerEditor(ctx context.Context, id, name string, versioned bool) (WorkerEditor, error) {
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerEditor{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerEditor{}, err
	}
	if record == nil || record.Status != "ready" {
		return WorkerEditor{}, ErrWorkerUnmanaged
	}
	if WorkerConfigurationRestorePending(record) {
		return WorkerEditor{}, ErrWorkerConfigurationRestorePending
	}
	if rollbackPending(record) {
		return WorkerEditor{}, ErrRollbackPending
	}
	if record.CronIntent != nil {
		return WorkerEditor{}, ErrCronPending
	}
	if record.DomainIntent != nil {
		return WorkerEditor{}, ErrDomainPending
	}
	if record.AccessIntent != nil {
		return WorkerEditor{}, ErrAccessPending
	}
	if record.DeleteIntent != nil {
		return WorkerEditor{}, ErrDeletePending
	}
	var state cloudflareapi.WorkerEditState
	editor := WorkerEditor{Revision: record.Revision, Versioned: versioned}
	if versioned {
		var fixed cloudflareapi.WorkerVersionEditState
		fixed, err = m.Client.ReadWorkerVersionEditState(ctx, credential.Token, profile.AccountID, name)
		state, editor.VersionNumber, editor.SourceMaps = fixed.WorkerEditState, fixed.VersionNumber, fixed.SourceMaps
	} else {
		state, err = m.Client.ReadWorkerEditState(ctx, credential.Token, profile.AccountID, name)
	}
	if err != nil {
		return WorkerEditor{}, err
	}
	exports, err := cloudflareapi.ReadWorkerLiveExports(state.Worker.Settings)
	if err != nil {
		return WorkerEditor{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerEditor{}, err
	}
	latest, err := m.record(id, name)
	if err != nil {
		return WorkerEditor{}, err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) || latest == nil || latest.Revision != record.Revision {
		return WorkerEditor{}, ErrRevision
	}
	editor.WorkerEditState, editor.LiveExports = state, exports
	return editor, nil
}

type WorkerUpdateRequest struct {
	cloudflareapi.WorkerUpdateInput
	ConfirmName   string                        `json:"confirmName"`
	Revision      int64                         `json:"revision"`
	Fingerprint   string                        `json:"fingerprint"`
	SourceBuildID string                        `json:"sourceBuildId,omitempty"`
	BaseVersionID string                        `json:"baseVersionId,omitempty"`
	SourceMaps    *[]cloudflareapi.WorkerModule `json:"sourceMaps,omitempty"`
}

func ValidateWorkerUpdateRequest(request WorkerUpdateRequest) error {
	input := request.WorkerUpdateInput
	if request.BaseVersionID != "" && !cloudflareapi.ValidWorkerContentVersionID(request.BaseVersionID) || request.SourceMaps != nil && request.BaseVersionID == "" {
		return ErrInput
	}
	if request.SourceMaps != nil && input.Source == nil && input.Bundle == nil {
		// The complete baseline supplies the unchanged code during preparation.
		source := "export {}"
		input.Source = &source
	}
	return cloudflareapi.ValidateWorkerUpdate(input)
}

func (m *Manager) UpdateWorker(ctx context.Context, id, name string, request WorkerUpdateRequest, run *tasks.Run) (Record, error) {
	if request.ConfirmName != name || !cloudflareapi.ValidWorkerName(name) || !ValidFingerprint(request.Fingerprint) || request.Revision < 1 || ValidateWorkerUpdateRequest(request) != nil {
		return Record{}, ErrInput
	}
	if request.SourceBuildID != "" && request.Bundle == nil {
		return Record{}, ErrBuildSource
	}
	digest := ""
	if request.Bundle != nil {
		digest = cloudflareapi.WorkerBundleHash(*request.Bundle)
	}
	taskID := ""
	if run != nil {
		taskID = run.ID()
	}
	built, err := m.buildSource(request.SourceBuildID, "workers", digest, "production", "", taskID, request.Assets)
	if err != nil {
		return Record{}, err
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return Record{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return Record{}, err
	}
	if record == nil {
		return Record{}, ErrWorkerUnmanaged
	}
	if WorkerConfigurationRestorePending(record) {
		return *record, ErrWorkerConfigurationRestorePending
	}
	if record.Status != "ready" {
		return *record, ErrWorkerPending
	}
	if rollbackPending(record) {
		return *record, ErrRollbackPending
	}
	if record.CronIntent != nil {
		return *record, ErrCronPending
	}
	if record.DomainIntent != nil {
		return *record, ErrDomainPending
	}
	if record.AccessIntent != nil {
		return *record, ErrAccessPending
	}
	if record.DeleteIntent != nil {
		return *record, ErrDeletePending
	}
	if record.Revision != request.Revision {
		return *record, ErrRevision
	}
	if err := run.Phase("checking_worker_update", true); err != nil {
		return *record, err
	}
	if err := m.Client.VerifyWorkerResources(ctx, credential.Token, profile.AccountID, resourceUploads(request.Resources)); err != nil {
		return *record, err
	}
	if err := m.Client.VerifyWorkerServices(ctx, credential.Token, profile.AccountID, serviceUploads(request.Services)); err != nil {
		return *record, err
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, profile.AccountID, queueUploads(request.Queues)); err != nil {
		return *record, err
	}
	if err := m.Client.VerifyWorkerDurableObjects(ctx, credential.Token, profile.AccountID, name, durableObjectUploads(request.DurableObjects)); err != nil {
		return *record, err
	}
	if request.BaseVersionID != "" {
		return m.updateWorkerVersion(ctx, record, credential, request, built, run)
	}
	state, err := m.Client.ReadWorkerEditState(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return *record, err
	}
	if state.Fingerprint != request.Fingerprint {
		return *record, cloudflareapi.ErrWorkerUpdateChanged
	}
	plan, err := cloudflareapi.PrepareWorkerUpdate(state, request.WorkerUpdateInput)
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
	var liveExports *WorkerLiveExportsState
	if plan.LiveExports != nil {
		var namespaces []cloudflareapi.WorkerLiveNamespace
		if len(plan.DurableObjectClasses) > 0 {
			namespaces, err = m.Client.ReadWorkerClassUpdateNamespaces(ctx, credential.Token, profile.AccountID, name, plan.LiveExports, plan.DurableObjectClasses)
		} else {
			namespaces, err = m.Client.ReadWorkerLiveNamespaces(ctx, credential.Token, profile.AccountID, name, plan.LiveExports)
		}
		if err != nil {
			return *record, err
		}
		liveExports = &WorkerLiveExportsState{Exports: plan.LiveExports, Namespaces: namespaces, AddedClasses: plan.DurableObjectClasses}
	}
	if err := run.Phase("saving_worker_snapshot", true); err != nil {
		return *record, err
	}
	if err := m.saveWorkerSnapshot(record, credential, state, run.ID()); err != nil {
		return *record, err
	}
	assetsJWT := ""
	if request.Assets != nil {
		assetsJWT, err = m.Client.UploadWorkerAssets(ctx, credential.Token, profile.AccountID, name, *request.Assets, func(done, total int) error {
			return run.Phase("uploading_worker_assets", true)
		})
		if err != nil {
			return *record, err
		}
		latest, err := m.Client.ReadWorkerEditState(ctx, credential.Token, profile.AccountID, name)
		if err != nil {
			return *record, err
		}
		if latest.Fingerprint != state.Fingerprint {
			return *record, cloudflareapi.ErrWorkerUpdateChanged
		}
		if liveExports != nil {
			if err := m.verifyWorkerUpdateNamespaces(ctx, credential.Token, profile.AccountID, latest.Worker, liveExports, true); err != nil {
				return *record, err
			}
		}
	}
	if err := run.Phase("updating_worker", false); err != nil {
		return *record, err
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, profile.AccountID, queueUploads(request.Queues)); err != nil {
		return *record, err
	}
	record.Schema, record.Status, record.TaskID = max(record.Schema, 4), "deploying", run.ID()
	if plan.HasStreamingTail {
		record.Schema = max(record.Schema, 27)
	}
	if plan.HasExtendedObservability {
		record.Schema = max(record.Schema, 28)
	}
	for _, binding := range request.Bindings {
		if binding.Type == "json" {
			record.Schema = max(record.Schema, 23)
		}
	}
	if len(request.Services) > 0 {
		record.Schema = max(record.Schema, 13)
	}
	if len(request.Queues) > 0 {
		record.Schema = max(record.Schema, 19)
	}
	if len(request.DurableObjects) > 0 {
		record.Schema = max(record.Schema, 15)
	}
	if liveExports != nil {
		record.Schema = max(record.Schema, 17)
		if len(liveExports.AddedClasses) > 0 {
			record.Schema = max(record.Schema, 18)
		}
	}
	if built != nil {
		record.BuildSource, record.Schema = built, max(record.Schema, 11)
	}
	if len(request.Resources) > 0 {
		record.Schema = max(record.Schema, 5)
	}
	if request.Assets != nil {
		record.Schema = max(record.Schema, 8)
	}
	record.Update = &WorkerUpdateState{
		Before:     WorkerVersionSnapshot{VersionID: state.VersionID, DeploymentID: state.DeploymentID, SourceSHA256: state.SourceSHA256, SettingsSHA256: state.SettingsSHA256, BundleSHA256: state.BundleSHA256},
		ModuleName: plan.MainModule, SourceSHA256: plan.SourceSHA256, SettingsSHA256: plan.SettingsSHA256, BundleSHA256: plan.BundleSHA256,
		HadAssets: state.Worker.HasAssets, NeedsAcceptance: plan.NeedsAcceptance, StartedAt: time.Now().UTC(),
		Resources:      request.Resources,
		Assets:         plan.Assets,
		DurableObjects: request.DurableObjects,
		Queues:         request.Queues,
		LiveExports:    liveExports,
	}
	if recordHasQueueDelay(*record) {
		record.Schema = max(record.Schema, 21)
	}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return *record, err
	}
	receipt, err := m.Client.UploadWorkerUpdateWithExports(ctx, credential.Token, profile.AccountID, name, plan, assetsJWT)
	if err != nil {
		if isDefiniteWorkerRejection(err) {
			record.Status, record.TaskID, record.Update.ResolvedBy = "ready", "", "rejected"
			return *record, errors.Join(err, m.saveWorkerOutcome(record, credential))
		}
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	record.Update.UploadAccepted = true
	if liveExports != nil {
		liveExports.Reconciliation = receipt
	}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	if err := run.Phase("verifying_worker_update", false); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	if _, err := m.verifyWorkerUpdate(ctx, record, credential); err != nil {
		return *record, m.markWorkerOutcomeUnknown(record, credential, err)
	}
	return *record, nil
}

func (m *Manager) verifyWorkerUpdate(ctx context.Context, record *Record, credential Credential) (*cloudflareapi.WorkerEditState, error) {
	update := record.Update
	if update != nil && update.Version != nil {
		return m.verifyWorkerVersionUpdate(ctx, record, credential)
	}
	if update == nil || update.NeedsAcceptance && !update.UploadAccepted {
		return nil, ErrWorkerPending
	}
	state, err := m.Client.ReadWorkerEditState(ctx, credential.Token, record.AccountID, record.Name)
	if err != nil {
		return nil, err
	}
	var addedClasses []cloudflareapi.WorkerDurableObjectClass
	if update.LiveExports != nil {
		addedClasses = update.LiveExports.AddedClasses
	}
	if state.ModuleName != update.ModuleName || state.VersionID == update.Before.VersionID || update.HadAssets && !state.Worker.HasAssets || !cloudflareapi.WorkerClassUpdateMatches(state, update.SourceSHA256, update.SettingsSHA256, addedClasses) {
		return nil, cloudflareapi.ErrWorkerUpdateChanged
	}
	if update.Assets != nil && !state.Worker.HasAssets {
		return nil, cloudflareapi.ErrWorkerUpdateChanged
	}
	if update.BundleSHA256 != "" && state.BundleSHA256 != update.BundleSHA256 || update.BundleSHA256 == "" && len(state.Bundle.Modules) != 1 {
		return nil, cloudflareapi.ErrWorkerUpdateChanged
	}
	if update.LiveExports != nil {
		if err := m.verifyWorkerUpdateNamespaces(ctx, credential.Token, record.AccountID, state.Worker, update.LiveExports, false); err != nil {
			return nil, err
		}
	}
	if err := m.Client.VerifyWorkerQueues(ctx, credential.Token, record.AccountID, queueUploads(update.Queues)); err != nil {
		return nil, err
	}
	return m.completeWorkerUpdate(record, credential, state)
}

func (m *Manager) completeWorkerUpdate(record *Record, credential Credential, state cloudflareapi.WorkerEditState) (*cloudflareapi.WorkerEditState, error) {
	update := record.Update
	next := *record
	nextUpdate := *update
	nextUpdate.ResultVersionID, nextUpdate.ResolvedBy = state.VersionID, "verified"
	nextUpdate.ResultDeploymentID = state.DeploymentID
	next.Update = &nextUpdate
	next.Status, next.TaskID, next.Fingerprint = "ready", "", state.Worker.Fingerprint
	if err := m.saveWorkerOutcome(&next, credential); err != nil {
		return nil, err
	}
	*record = next
	m.mu.Lock()
	m.workers[record.ProfileID+":"+record.Name] = WorkerSnapshot{Worker: &state.Worker, Record: record, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	m.mu.Unlock()
	return &state, nil
}

func (m *Manager) verifyWorkerUpdateNamespaces(ctx context.Context, token, accountID string, worker cloudflareapi.Worker, state *WorkerLiveExportsState, beforeUpload bool) error {
	if len(state.AddedClasses) > 0 {
		return m.Client.VerifyWorkerClassUpdateNamespaces(ctx, token, accountID, worker, state.Exports, state.AddedClasses, state.Namespaces, beforeUpload)
	}
	return m.Client.VerifyWorkerLiveNamespaces(ctx, token, accountID, worker.Name, state.Exports, state.Namespaces)
}
