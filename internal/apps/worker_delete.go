package apps

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrDeletePending = errors.New("此 Worker 删除结果仍待核验，请在删除页只读刷新；不要重复删除")

type WorkerDeleteIntent struct {
	Tag         string              `json:"tag"`
	ETag        string              `json:"etag"`
	Fingerprint string              `json:"fingerprint"`
	TaskID      string              `json:"taskId"`
	CreatedAt   time.Time           `json:"createdAt"`
	Plan        *WorkerDeletionPlan `json:"plan,omitempty"`
}

func validDeleteIntent(intent *WorkerDeleteIntent) bool {
	return cloudflareapi.ValidAccountID(intent.Tag) && intent.ETag != "" && len(intent.ETag) <= 1024 && ValidFingerprint(intent.Fingerprint) && taskIDPattern.MatchString(intent.TaskID) && !intent.CreatedAt.IsZero() && (intent.Plan == nil || validWorkerDeletionPlan(intent.Plan))
}

type WorkerDeleteSnapshot struct {
	Preview    *cloudflareapi.WorkerDeletePreview `json:"preview,omitempty"`
	Record     *Record                            `json:"record,omitempty"`
	Outcome    string                             `json:"outcome,omitempty"`
	CheckedAt  time.Time                          `json:"checkedAt"`
	CacheMiss  bool                               `json:"cacheMiss"`
	Stale      bool                               `json:"stale"`
	credential string
}

func (m *Manager) CachedWorkerDelete(id, name string) (WorkerDeleteSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerDeleteSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerDeleteSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerDeleteSnapshot{}, ErrTokenRequired
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerDeleteSnapshot{}, err
	}
	snapshot, ok := m.deletions[id+":"+name]
	if !ok || snapshot.credential != tokenFingerprint(credential) {
		snapshot = WorkerDeleteSnapshot{CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

// Only an exhaustive list proves absence. A 404 from the named endpoint can be
// a permission error and must never release the durable deletion lock.
func (m *Manager) RefreshWorkerDelete(ctx context.Context, id, name string, cleanup ...bool) (WorkerDeleteSnapshot, error) {
	return m.refreshWorkerDelete(ctx, id, name, true, cleanup...)
}

func (m *Manager) refreshWorkerDelete(ctx context.Context, id, name string, verifyAssociations bool, cleanup ...bool) (WorkerDeleteSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerDeleteSnapshot{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerDeleteSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerDeleteSnapshot{}, err
	}
	snapshot := WorkerDeleteSnapshot{credential: tokenFingerprint(credential)}
	items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "workers")
	if err != nil {
		return snapshot, err
	}
	found := false
	for _, item := range items {
		if item.Name == name {
			found, snapshot.Outcome = true, "present"
			if record != nil && record.DeleteIntent != nil && item.Tag != record.DeleteIntent.Tag {
				snapshot.Outcome = "replaced"
			}
		}
	}
	if found {
		if record != nil && record.DeleteIntent != nil && record.DeleteIntent.Plan != nil {
			cleanup = []bool{record.DeleteIntent.Plan.Detach}
		}
		preview, err := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, profile.AccountID, name, cleanup...)
		if err != nil {
			return snapshot, err
		}
		snapshot.Preview = &preview
		if record != nil && record.DeleteIntent != nil && preview.Tag != record.DeleteIntent.Tag {
			snapshot.Outcome = "replaced"
		}
	} else {
		snapshot.Outcome = "absent"
	}
	if found && snapshot.Outcome != "replaced" && record != nil && record.DeleteIntent != nil && record.DeleteIntent.Plan != nil {
		if reconcileWorkerDeletion(record.DeleteIntent.Plan, *snapshot.Preview) {
			if err := m.saveWorkerOutcome(record, credential); err != nil {
				return snapshot, err
			}
		}
	}
	if verifyAssociations && !found && record != nil && record.DeleteIntent != nil && record.DeleteIntent.Plan != nil && !workerDeletionStepsDone(record.DeleteIntent.Plan) {
		changed, err := m.verifyAbsentWorkerAssociations(ctx, record, credential)
		if err != nil {
			return snapshot, err
		}
		if changed {
			if err := m.saveWorkerOutcome(record, credential); err != nil {
				return snapshot, err
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	err = m.Accounts.WithProfile(id, func() error {
		_, current, _, _, err := m.resolve(id)
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		latest, err := m.record(id, name)
		if err != nil {
			return err
		}
		if record != nil && (latest == nil || latest.Revision != record.Revision) || record == nil && latest != nil {
			return ErrRevision
		}
		if !found && latest != nil && latest.DeleteIntent != nil && (latest.DeleteIntent.Plan == nil || workerDeletionStepsDone(latest.DeleteIntent.Plan)) {
			if err := m.removeDeletedWorkerLocked(id, name); err != nil {
				return err
			}
			latest = nil
		}
		snapshot.Record, snapshot.CheckedAt = latest, time.Now().UTC()
		if m.deletions == nil {
			m.deletions = map[string]WorkerDeleteSnapshot{}
		}
		m.deletions[id+":"+name] = snapshot
		return nil
	})
	return snapshot, err
}

func (m *Manager) removeDeletedWorkerLocked(id, name string) error {
	if err := m.Store.Remove(RecordPath(id, "workers", name)); err != nil {
		return err
	}
	_ = m.Store.Remove(path.Dir(RecordPath(id, "workers", name)))
	delete(m.cache, id+":workers")
	delete(m.workers, id+":"+name)
	delete(m.domains, id+":"+name)
	delete(m.routing, id+":"+name)
	delete(m.deletions, id+":"+name)
	for key := range m.access {
		if strings.HasPrefix(key, id+":"+name+":") {
			delete(m.access, key)
		}
	}
	return nil
}

type WorkerDeleteRequest struct {
	ConfirmName        string `json:"confirmName"`
	Revision           int64  `json:"revision"`
	Fingerprint        string `json:"fingerprint"`
	DetachAssociations bool   `json:"detachAssociations"`
}

func (m *Manager) DeleteWorker(ctx context.Context, id, name string, request WorkerDeleteRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "resourcesPreserved": true}
	if !cloudflareapi.ValidWorkerName(name) || request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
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
	if record.DeleteIntent != nil {
		return result, ErrDeletePending
	}
	if record.AccessIntent != nil {
		return result, ErrAccessPending
	}
	if record.CronIntent != nil {
		return result, ErrCronPending
	}
	if record.DomainIntent != nil {
		return result, ErrDomainPending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("checking_worker_deletion", true); err != nil {
		return result, err
	}
	preview, err := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, profile.AccountID, name, request.DetachAssociations)
	if err != nil {
		return result, err
	}
	if len(preview.Blockers) != 0 {
		result["blockers"] = preview.Blockers
		return result, cloudflareapi.ErrWorkerDeleteBlocked
	}
	if preview.Fingerprint != request.Fingerprint {
		return result, ErrWorkerDrift
	}
	if err := run.Phase("saving_worker_deletion_snapshot", true); err != nil {
		return result, err
	}
	state, err := m.Client.ReadWorkerDeletionState(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if state.Fingerprint != preview.IdentityFingerprint {
		return result, ErrWorkerDrift
	}
	if err := m.saveWorkerSnapshot(record, credential, state, run.ID(), &preview); err != nil {
		return result, err
	}
	result["snapshotId"] = run.ID()
	plan := newWorkerDeletionPlan(preview, credential, run.ID())
	record.Schema = max(record.Schema, 9)
	record.DeleteIntent = &WorkerDeleteIntent{Tag: preview.Tag, ETag: preview.ETag, Fingerprint: preview.Fingerprint, TaskID: run.ID(), CreatedAt: time.Now().UTC(), Plan: plan}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	return m.executeWorkerDeletion(ctx, record, credential, run, result)
}

// AcknowledgeWorkerDelete is an explicit local-only acceptance, not a retry.
// Even a same-name replacement must be freshly previewed and confirmed.
func (m *Manager) AcknowledgeWorkerDelete(ctx context.Context, id, name string, request WorkerDeleteRequest) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
	if request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
		return result, ErrInput
	}
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Revision != request.Revision || record.DeleteIntent == nil {
		return result, ErrRevision
	}
	snapshot, err := m.refreshWorkerDelete(ctx, id, name, false)
	if err != nil {
		return result, err
	}
	if snapshot.Outcome == "absent" {
		if snapshot.Record != nil {
			m.mu.Lock()
			err := m.Accounts.WithProfile(id, func() error {
				_, current, _, _, err := m.resolve(id)
				if err != nil {
					return err
				}
				latest, err := m.record(id, name)
				if err != nil {
					return err
				}
				if tokenFingerprint(current) != tokenFingerprint(credential) || latest == nil || latest.Revision != snapshot.Record.Revision || latest.DeleteIntent == nil {
					return ErrRevision
				}
				return m.removeDeletedWorkerLocked(id, name)
			})
			m.mu.Unlock()
			if err != nil {
				return result, err
			}
			result["associationsUnverified"] = true
		}
		if record.DeleteIntent.Plan != nil {
			result["snapshotId"] = record.DeleteIntent.Plan.SnapshotID
		}
		result["deleted"] = true
		return result, nil
	}
	if snapshot.Preview == nil || snapshot.Preview.Fingerprint != request.Fingerprint {
		return result, ErrWorkerDrift
	}
	record = snapshot.Record
	if record == nil {
		return result, ErrRevision
	}
	record.DeleteIntent = nil
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	m.mu.Lock()
	delete(m.workers, id+":"+name)
	delete(m.deletions, id+":"+name)
	delete(m.routing, id+":"+name)
	m.mu.Unlock()
	result["accepted"] = true
	return result, nil
}
