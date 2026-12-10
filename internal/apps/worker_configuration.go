package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrWorkerConfigurationChanged = errors.New("Worker 代码、配置、Cron 或路由在读取期间已变化，请重新保存快照；未提交远端修改")

type WorkerConfigurationRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
}

type workerConfigurationState struct {
	Worker  cloudflareapi.Worker
	Content cloudflareapi.WorkerEditState
	Version *cloudflareapi.WorkerVersionEditState
	Routing cloudflareapi.WorkerRoutingState
	Crons   cloudflareapi.WorkerCronState
}

func workerConfigurationStateDigest(snapshot workerConfigurationState) string {
	data, _ := json.Marshal([]any{snapshot.Worker.Fingerprint, snapshot.Content.Fingerprint, snapshot.Content.BundleSHA256, snapshot.Content.SettingsSHA256, snapshot.Routing.Fingerprint, snapshot.Crons.Fingerprint, snapshot.Crons.Editable})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (m *Manager) readWorkerConfiguration(ctx context.Context, credential Credential, accountID, name string) (workerConfigurationState, error) {
	worker, err := m.Client.ReadWorker(ctx, credential.Token, accountID, name)
	if err != nil {
		return workerConfigurationState{}, err
	}
	snapshot := workerConfigurationState{Worker: worker}
	if worker.HasModules {
		fixed, err := m.Client.ReadWorkerVersionEditState(ctx, credential.Token, accountID, name)
		if err != nil {
			return workerConfigurationState{}, err
		}
		snapshot.Version, snapshot.Content = &fixed, fixed.WorkerEditState
	} else {
		snapshot.Content, err = m.Client.ReadWorkerDeletionState(ctx, credential.Token, accountID, name)
		if err != nil {
			return workerConfigurationState{}, err
		}
		if snapshot.Content.Worker.Fingerprint != worker.Fingerprint {
			return workerConfigurationState{}, ErrWorkerConfigurationChanged
		}
	}
	snapshot.Crons, err = m.Client.ReadWorkerCronState(ctx, credential.Token, accountID, name)
	if err != nil {
		return workerConfigurationState{}, err
	}
	snapshot.Routing, err = m.Client.ReadWorkerRoutingState(ctx, credential.Token, accountID, name)
	if err != nil {
		return workerConfigurationState{}, err
	}
	latest, err := m.Client.ReadWorker(ctx, credential.Token, accountID, name)
	if err != nil {
		return workerConfigurationState{}, err
	}
	if snapshot.Routing.Tag != worker.Tag || latest.Fingerprint != worker.Fingerprint {
		return workerConfigurationState{}, ErrWorkerConfigurationChanged
	}
	return snapshot, nil
}

func (m *Manager) SaveWorkerConfiguration(ctx context.Context, id, name string, request WorkerConfigurationRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
	if !cloudflareapi.ValidWorkerName(name) || request.ConfirmName != name || request.Revision < 1 || run == nil {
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
	if rollbackPending(record) || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil || record.CronIntent != nil {
		return result, ErrWorkerPending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("reading_worker_configuration", true); err != nil {
		return result, err
	}
	first, err := m.readWorkerConfiguration(ctx, credential, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if first.Worker.Fingerprint != record.Fingerprint {
		return result, ErrWorkerDrift
	}
	if err := run.Phase("checking_worker_configuration", true); err != nil {
		return result, err
	}
	current, err := m.readWorkerConfiguration(ctx, credential, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if workerConfigurationStateDigest(first) != workerConfigurationStateDigest(current) {
		return result, ErrWorkerConfigurationChanged
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := run.Phase("saving_worker_configuration", false); err != nil {
		return result, err
	}
	entry, err := m.saveWorkerConfigurationSnapshot(record, credential, current, run.ID())
	if err != nil {
		return result, err
	}
	result["snapshotId"], result["fingerprint"] = entry.ID, entry.Fingerprint
	result["domainCount"], result["routeCount"], result["cronCount"] = entry.DomainCount, entry.RouteCount, entry.CronCount
	result["versionId"], result["verified"] = entry.VersionID, true
	return result, nil
}
