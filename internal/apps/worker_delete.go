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
	Tag         string    `json:"tag"`
	ETag        string    `json:"etag"`
	Fingerprint string    `json:"fingerprint"`
	TaskID      string    `json:"taskId"`
	CreatedAt   time.Time `json:"createdAt"`
}

func validDeleteIntent(intent *WorkerDeleteIntent) bool {
	return cloudflareapi.ValidAccountID(intent.Tag) && intent.ETag != "" && len(intent.ETag) <= 1024 && ValidFingerprint(intent.Fingerprint) && taskIDPattern.MatchString(intent.TaskID) && !intent.CreatedAt.IsZero()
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
func (m *Manager) RefreshWorkerDelete(ctx context.Context, id, name string) (WorkerDeleteSnapshot, error) {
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
		preview, err := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, profile.AccountID, name)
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
		if !found && latest != nil && latest.DeleteIntent != nil {
			if err := m.Store.Remove(RecordPath(id, "workers", name)); err != nil {
				return err
			}
			_ = m.Store.Remove(path.Dir(RecordPath(id, "workers", name)))
			latest = nil
			delete(m.cache, id+":workers")
			delete(m.workers, id+":"+name)
			delete(m.domains, id+":"+name)
			for key := range m.access {
				if strings.HasPrefix(key, id+":"+name+":") {
					delete(m.access, key)
				}
			}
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

type WorkerDeleteRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
	Fingerprint string `json:"fingerprint"`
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
	if record.DeleteIntent != nil {
		return result, ErrDeletePending
	}
	if record.AccessIntent != nil {
		return result, ErrAccessPending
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
	preview, err := m.Client.ReadWorkerDeletePreview(ctx, credential.Token, profile.AccountID, name)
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
	if err := run.Phase("deleting_worker", false); err != nil {
		return result, err
	}
	record.Schema = max(record.Schema, 7)
	record.DeleteIntent = &WorkerDeleteIntent{Tag: preview.Tag, ETag: preview.ETag, Fingerprint: preview.Fingerprint, TaskID: run.ID(), CreatedAt: time.Now().UTC()}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	writeErr := m.Client.DeleteWorker(ctx, credential.Token, profile.AccountID, name)
	if isDefiniteWorkerRejection(writeErr) {
		record.DeleteIntent = nil
		return result, errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
	}
	_ = run.Phase("verifying_worker_deletion", false)
	snapshot, verifyErr := m.RefreshWorkerDelete(ctx, id, name)
	if verifyErr == nil && snapshot.Outcome == "absent" && snapshot.Record == nil {
		result["deleted"], result["verified"] = true, true
		return result, nil
	}
	result["verifyRequired"] = true
	if verifyErr == nil {
		verifyErr = ErrDeletePending
	}
	return result, tasks.Partial(errors.Join(writeErr, verifyErr), result)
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
	snapshot, err := m.RefreshWorkerDelete(ctx, id, name)
	if err != nil {
		return result, err
	}
	if snapshot.Outcome == "absent" {
		result["deleted"] = true
		return result, nil
	}
	if snapshot.Preview == nil || snapshot.Preview.Fingerprint != request.Fingerprint {
		return result, ErrWorkerDrift
	}
	record.DeleteIntent = nil
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	m.mu.Lock()
	delete(m.workers, id+":"+name)
	delete(m.deletions, id+":"+name)
	m.mu.Unlock()
	result["accepted"] = true
	return result, nil
}
