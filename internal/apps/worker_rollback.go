package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrRollbackPending = errors.New("此 Worker 回滚结果仍待核验，请在云端部署中只读刷新，不要重复提交")

type WorkerRollbackState struct {
	Status                string                        `json:"status"`
	TaskID                string                        `json:"taskId"`
	WorkerTag             string                        `json:"workerTag"`
	BeforeDeploymentID    string                        `json:"beforeDeploymentId"`
	BeforeVersions        []cloudflareapi.WorkerTraffic `json:"beforeVersions"`
	TargetVersionID       string                        `json:"targetVersionId"`
	Force                 bool                          `json:"force"`
	RequiresSecrets       bool                          `json:"requiresSecrets"`
	SubmittedDeploymentID string                        `json:"submittedDeploymentId,omitempty"`
	ResultDeploymentID    string                        `json:"resultDeploymentId,omitempty"`
	StartedAt             time.Time                     `json:"startedAt"`
}

func rollbackPending(record *Record) bool {
	return record != nil && record.Rollback != nil && record.Rollback.Status == "unknown"
}

func validWorkerRollback(state *WorkerRollbackState) bool {
	if !taskIDPattern.MatchString(state.TaskID) || !cloudflareapi.ValidAccountID(state.WorkerTag) || !cloudflareapi.ValidWorkerVersionID(state.BeforeDeploymentID) || !cloudflareapi.ValidWorkerTraffic(state.BeforeVersions) || !cloudflareapi.ValidWorkerVersionID(state.TargetVersionID) || state.StartedAt.IsZero() || state.SubmittedDeploymentID != "" && (!cloudflareapi.ValidWorkerVersionID(state.SubmittedDeploymentID) || state.SubmittedDeploymentID == state.BeforeDeploymentID) {
		return false
	}
	if state.RequiresSecrets && state.Status != "rejected" {
		return false
	}
	switch state.Status {
	case "unknown", "rejected", "acknowledged":
		return state.ResultDeploymentID == "" && (state.Status != "rejected" || state.SubmittedDeploymentID == "")
	case "verified":
		return cloudflareapi.ValidWorkerVersionID(state.ResultDeploymentID) && state.ResultDeploymentID != state.BeforeDeploymentID && (state.SubmittedDeploymentID == "" || state.SubmittedDeploymentID == state.ResultDeploymentID)
	default:
		return false
	}
}

type WorkerDeploymentsSnapshot struct {
	Items           []cloudflareapi.WorkerDeployment `json:"items"`
	Record          *Record                          `json:"record,omitempty"`
	WorkerTag       string                           `json:"workerTag"`
	Fingerprint     string                           `json:"fingerprint"`
	LatestVersionID string                           `json:"latestVersionId"`
	CheckedAt       time.Time                        `json:"checkedAt"`
	worker          cloudflareapi.Worker
}

func deploymentFingerprint(worker cloudflareapi.Worker, current cloudflareapi.WorkerDeployment) string {
	data, _ := json.Marshal(struct {
		Tag         string
		Fingerprint string
		Deployment  cloudflareapi.WorkerDeployment
	}{worker.Tag, worker.Fingerprint, current})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (m *Manager) readWorkerDeployments(ctx context.Context, accountID, name string, credential Credential) (WorkerDeploymentsSnapshot, error) {
	worker, err := m.Client.ReadWorker(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	if !cloudflareapi.ValidAccountID(worker.Tag) {
		return WorkerDeploymentsSnapshot{}, cloudflareapi.ErrWorkerDeploymentChanged
	}
	items, err := m.Client.WorkerDeployments(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	latestVersion, err := m.Client.LatestWorkerVersion(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	latest, err := m.Client.ReadWorker(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	if latest.Tag != worker.Tag || latest.Fingerprint != worker.Fingerprint {
		return WorkerDeploymentsSnapshot{}, cloudflareapi.ErrWorkerDeploymentChanged
	}
	confirmed, err := m.Client.WorkerDeployments(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	if len(items) == 0 && len(confirmed) != 0 || len(items) > 0 && (len(confirmed) == 0 || deploymentFingerprint(worker, items[0]) != deploymentFingerprint(latest, confirmed[0])) {
		return WorkerDeploymentsSnapshot{}, cloudflareapi.ErrWorkerDeploymentChanged
	}
	fingerprint := ""
	if len(items) > 0 {
		fingerprint = deploymentFingerprint(worker, items[0])
	}
	return WorkerDeploymentsSnapshot{Items: items, WorkerTag: worker.Tag, Fingerprint: fingerprint, LatestVersionID: latestVersion, CheckedAt: time.Now().UTC(), worker: worker}, nil
}

func (m *Manager) ReadWorkerDeployments(ctx context.Context, id, name string) (WorkerDeploymentsSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerDeploymentsSnapshot{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerDeploymentsSnapshot{}, err
	}
	snapshot, err := m.readWorkerDeployments(ctx, profile.AccountID, name, credential)
	if err != nil {
		return snapshot, err
	}
	if rollbackPending(record) && rollbackMatches(record.Rollback, snapshot) {
		record.Rollback.Status, record.Rollback.ResultDeploymentID = "verified", snapshot.Items[0].ID
		record.Fingerprint = snapshot.worker.Fingerprint
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return snapshot, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return snapshot, err
	}
	latest, err := m.record(id, name)
	if err != nil {
		return snapshot, err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) || record != nil && (latest == nil || latest.Revision != record.Revision) || record == nil && latest != nil {
		return snapshot, ErrRevision
	}
	snapshot.Record = latest
	m.workers[id+":"+name] = WorkerSnapshot{Worker: &snapshot.worker, Record: latest, CheckedAt: snapshot.CheckedAt, fingerprint: tokenFingerprint(credential)}
	return snapshot, nil
}

func rollbackMatches(state *WorkerRollbackState, snapshot WorkerDeploymentsSnapshot) bool {
	if len(snapshot.Items) == 0 || snapshot.WorkerTag != state.WorkerTag {
		return false
	}
	current := snapshot.Items[0]
	return current.ID != state.BeforeDeploymentID && (state.SubmittedDeploymentID == "" || state.SubmittedDeploymentID == current.ID) && len(current.Versions) == 1 && current.Versions[0].VersionID == state.TargetVersionID && current.Versions[0].Percentage == 100
}

type WorkerRollbackRequest struct {
	ConfirmName     string `json:"confirmName"`
	Revision        int64  `json:"revision"`
	Fingerprint     string `json:"fingerprint"`
	TargetVersionID string `json:"targetVersionId"`
	ConfirmSecrets  bool   `json:"confirmSecrets"`
}

func (m *Manager) RollbackWorker(ctx context.Context, id, name string, request WorkerRollbackRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "versionId": request.TargetVersionID, "resourcesPreserved": true, "routesPreserved": true}
	if request.ConfirmName != name || !cloudflareapi.ValidWorkerName(name) || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) || !cloudflareapi.ValidWorkerVersionID(request.TargetVersionID) {
		return result, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Status != "ready" {
		return result, ErrWorkerUnmanaged
	}
	if WorkerConfigurationRestorePending(record) {
		return result, ErrWorkerConfigurationRestorePending
	}
	if rollbackPending(record) {
		return result, ErrRollbackPending
	}
	if record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil {
		return result, ErrWorkerPending
	}
	if record.CronIntent != nil {
		return result, ErrCronPending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("checking_worker_rollback", true); err != nil {
		return result, err
	}
	snapshot, err := m.readWorkerDeployments(ctx, profile.AccountID, name, credential)
	if err != nil {
		return result, err
	}
	if len(snapshot.Items) == 0 || snapshot.Fingerprint != request.Fingerprint {
		return result, cloudflareapi.ErrWorkerDeploymentChanged
	}
	current, found := snapshot.Items[0], false
	for _, deployment := range snapshot.Items {
		for _, version := range deployment.Versions {
			found = found || version.VersionID == request.TargetVersionID
		}
	}
	if !found || len(current.Versions) == 1 && current.Versions[0].VersionID == request.TargetVersionID && current.Versions[0].Percentage == 100 {
		return result, cloudflareapi.ErrWorkerDeploymentChanged
	}
	if request.ConfirmSecrets && (record.Rollback == nil || record.Rollback.Status != "rejected" || !record.Rollback.RequiresSecrets || record.Rollback.TargetVersionID != request.TargetVersionID || record.Rollback.BeforeDeploymentID != current.ID || record.Rollback.WorkerTag != snapshot.WorkerTag) {
		return result, ErrInput
	}
	if _, err := m.Client.WorkerVersion(ctx, credential.Token, profile.AccountID, name, request.TargetVersionID); err != nil {
		return result, err
	}
	// Recheck immediately before the durable intent; no code upload or secret read is needed.
	latest, err := m.readWorkerDeployments(ctx, profile.AccountID, name, credential)
	if err != nil {
		return result, err
	}
	if latest.Fingerprint != snapshot.Fingerprint {
		return result, cloudflareapi.ErrWorkerDeploymentChanged
	}
	if err := run.Phase("deploying_worker_version", false); err != nil {
		return result, err
	}
	record.Schema = max(record.Schema, 10)
	record.Rollback = &WorkerRollbackState{Status: "unknown", TaskID: run.ID(), WorkerTag: snapshot.WorkerTag, BeforeDeploymentID: current.ID, BeforeVersions: current.Versions, TargetVersionID: request.TargetVersionID, Force: request.ConfirmSecrets, StartedAt: time.Now().UTC()}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	deploymentID, err := m.Client.DeployWorkerVersion(ctx, credential.Token, profile.AccountID, name, request.TargetVersionID, request.ConfirmSecrets)
	if err != nil {
		var apiErr *cloudflareapi.Error
		if errors.Is(err, cloudflareapi.ErrWorkerRollbackSecrets) || errors.As(err, &apiErr) && !apiErr.InvalidResponse && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Status != http.StatusRequestTimeout {
			record.Rollback.Status, record.Rollback.RequiresSecrets = "rejected", errors.Is(err, cloudflareapi.ErrWorkerRollbackSecrets)
			result["requiresSecretsConfirmation"] = record.Rollback.RequiresSecrets
			return result, errors.Join(err, m.saveWorkerOutcome(record, credential))
		}
		result["verifyRequired"] = true
		return result, tasks.Partial(err, result)
	}
	record.Rollback.SubmittedDeploymentID = deploymentID
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		// Another reader may have verified this exact submission before its response arrived.
		if errors.Is(err, ErrRevision) {
			_, current, credentialErr := m.workerCredential(id)
			if credentialErr == nil && tokenFingerprint(current) == tokenFingerprint(credential) {
				observed, readErr := m.ReadWorkerDeployments(ctx, id, name)
				if readErr == nil && observed.Record != nil && observed.Record.Rollback != nil && observed.Record.Rollback.TaskID == run.ID() && observed.Record.Rollback.Status == "verified" && observed.Record.Rollback.ResultDeploymentID == deploymentID {
					result["deploymentId"], result["revision"], result["deploymentVerified"] = deploymentID, observed.Record.Revision, true
					return result, nil
				}
			}
		}
		result["verifyRequired"] = true
		return result, tasks.Partial(err, result)
	}
	if err := run.Phase("verifying_worker_rollback", false); err != nil {
		result["verifyRequired"] = true
		return result, tasks.Partial(err, result)
	}
	verified, err := m.ReadWorkerDeployments(ctx, id, name)
	if err != nil || verified.Record == nil || verified.Record.Rollback == nil || verified.Record.Rollback.Status != "verified" {
		if err == nil {
			err = ErrRollbackPending
		}
		result["verifyRequired"] = true
		return result, tasks.Partial(err, result)
	}
	result["deploymentId"], result["revision"], result["deploymentVerified"] = verified.Record.Rollback.ResultDeploymentID, verified.Record.Revision, true
	return result, nil
}

// Accepting observed state releases only the local lock. It never resubmits a deployment.
func (m *Manager) AcknowledgeWorkerRollback(ctx context.Context, id, name string, request WorkerRollbackRequest) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
	if request.ConfirmName != name || !cloudflareapi.ValidWorkerName(name) || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) || request.TargetVersionID != "" || request.ConfirmSecrets {
		return result, ErrInput
	}
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return result, err
	}
	snapshot, err := m.ReadWorkerDeployments(ctx, id, name)
	if err != nil {
		return result, err
	}
	if snapshot.Record == nil || snapshot.Record.Revision != request.Revision || snapshot.Fingerprint != request.Fingerprint || !rollbackPending(snapshot.Record) {
		return result, ErrRevision
	}
	if snapshot.WorkerTag != snapshot.Record.Rollback.WorkerTag {
		return result, cloudflareapi.ErrWorkerDeploymentChanged
	}
	snapshot.Record.Rollback.Status, snapshot.Record.Fingerprint = "acknowledged", snapshot.worker.Fingerprint
	return result, m.saveWorkerOutcome(snapshot.Record, credential)
}
