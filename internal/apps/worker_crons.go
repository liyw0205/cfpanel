package apps

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrCronPending = errors.New("此 Worker 的 Cron 修改结果待核验，请刷新 Cron 或明确接受当前状态，不要重复提交")

type WorkerCronIntent struct {
	Fingerprint string    `json:"fingerprint"`
	TaskID      string    `json:"taskId"`
	CreatedAt   time.Time `json:"createdAt"`
}

func validCronIntent(intent *WorkerCronIntent) bool {
	return intent != nil && ValidFingerprint(intent.Fingerprint) && taskIDPattern.MatchString(intent.TaskID) && !intent.CreatedAt.IsZero()
}

type WorkerCronsSnapshot struct {
	Items       []cloudflareapi.WorkerCron `json:"items"`
	Fingerprint string                     `json:"fingerprint"`
	Record      *Record                    `json:"record,omitempty"`
	CheckedAt   time.Time                  `json:"checkedAt"`
	CacheMiss   bool                       `json:"cacheMiss"`
	Stale       bool                       `json:"stale"`
	Editable    bool                       `json:"editable"`
	credential  string
}

func cronValues(items []cloudflareapi.WorkerCron) []string {
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.Cron)
	}
	return values
}

func (m *Manager) CachedWorkerCrons(id, name string) (WorkerCronsSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerCronsSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerCronsSnapshot{}, ErrTokenRequired
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	snapshot, ok := m.crons[id+":"+name]
	if !ok || snapshot.credential != profile.AccountID+":"+tokenFingerprint(credential) {
		snapshot = WorkerCronsSnapshot{Items: []cloudflareapi.WorkerCron{}, CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, snapshot.CacheMiss || time.Since(snapshot.CheckedAt) > 5*time.Minute
	return snapshot, nil
}

func (m *Manager) readWorkerCrons(ctx context.Context, credential Credential, accountID, name string) (WorkerCronsSnapshot, error) {
	state, err := m.Client.ReadWorkerCronState(ctx, credential.Token, accountID, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	return WorkerCronsSnapshot{Items: state.Items, Fingerprint: cloudflareapi.WorkerCronsFingerprint(accountID, name, cronValues(state.Items)), CheckedAt: time.Now().UTC(), Editable: state.Editable, credential: accountID + ":" + tokenFingerprint(credential)}, nil
}

// Recovery never resubmits the original PUT. Failed reads leave the cache intact.
func (m *Manager) RefreshWorkerCrons(ctx context.Context, id, name string, automatic bool) (WorkerCronsSnapshot, error) {
	cached, err := m.CachedWorkerCrons(id, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	if !cached.CacheMiss && (cached.Record == nil || cached.Record.CronIntent == nil) && (automatic && !cached.Stale || !automatic && time.Since(cached.CheckedAt) < 15*time.Second) {
		return cached, nil
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	snapshot, err := m.readWorkerCrons(ctx, credential, profile.AccountID, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	if record != nil && record.CronIntent != nil && snapshot.Editable && record.CronIntent.Fingerprint == snapshot.Fingerprint {
		record.CronIntent = nil
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return WorkerCronsSnapshot{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerCronsSnapshot{}, ErrRevision
	}
	snapshot.Record, err = m.record(id, name)
	if err != nil {
		return WorkerCronsSnapshot{}, err
	}
	if m.crons == nil {
		m.crons = map[string]WorkerCronsSnapshot{}
	}
	m.crons[id+":"+name] = snapshot
	return snapshot, nil
}

type WorkerCronsRequest struct {
	ConfirmName string   `json:"confirmName"`
	Revision    int64    `json:"revision"`
	Fingerprint string   `json:"fingerprint"`
	Crons       []string `json:"crons"`
}

func (m *Manager) ChangeWorkerCrons(ctx context.Context, id, name string, request WorkerCronsRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
	values, err := cloudflareapi.NormalizeWorkerCrons(request.Crons)
	if err != nil || request.ConfirmName != name || !cloudflareapi.ValidWorkerName(name) || !ValidFingerprint(request.Fingerprint) || request.Revision < 1 || run == nil {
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
	if record.CronIntent != nil {
		return result, ErrCronPending
	}
	if rollbackPending(record) || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil {
		return result, ErrWorkerPending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("checking_worker_crons", true); err != nil {
		return result, err
	}
	state, err := m.Client.ReadWorkerDeletionState(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if state.Worker.Fingerprint != record.Fingerprint {
		return result, ErrWorkerDrift
	}
	snapshot, err := m.readWorkerCrons(ctx, credential, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if snapshot.Fingerprint != request.Fingerprint {
		return result, ErrWorkerDrift
	}
	if !snapshot.Editable {
		return result, cloudflareapi.ErrWorkerCronReadOnly
	}
	if slices.Equal(values, cronValues(snapshot.Items)) {
		result["verified"], result["unchanged"] = true, true
		return result, nil
	}
	if err := m.saveWorkerCronSnapshot(record, credential, state, run.ID(), cronValues(snapshot.Items)); err != nil {
		return result, err
	}
	if err := run.Phase("writing_worker_crons", false); err != nil {
		return result, err
	}
	record.Schema = max(record.Schema, 25)
	record.CronIntent = &WorkerCronIntent{Fingerprint: cloudflareapi.WorkerCronsFingerprint(profile.AccountID, name, values), TaskID: run.ID(), CreatedAt: time.Now().UTC()}
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	writeErr := m.Client.WriteWorkerCrons(ctx, credential.Token, profile.AccountID, name, values)
	if isDefiniteWorkerRejection(writeErr) {
		record.CronIntent = nil
		return result, errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
	}
	_ = run.Phase("verifying_worker_crons", false)
	snapshot, verifyErr := m.RefreshWorkerCrons(ctx, id, name, false)
	if verifyErr == nil && snapshot.Record != nil && snapshot.Record.CronIntent == nil {
		result["verified"], result["remoteChanged"], result["snapshotId"] = true, true, run.ID()
		return result, nil
	}
	result["verifyRequired"] = true
	if writeErr == nil && verifyErr == nil {
		verifyErr = ErrCronPending
	}
	return result, tasks.Partial(errors.Join(writeErr, verifyErr), result)
}

func (m *Manager) AcknowledgeWorkerCrons(ctx context.Context, id, name string, request WorkerCronsRequest) error {
	if request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
		return ErrInput
	}
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return err
	}
	snapshot, err := m.RefreshWorkerCrons(ctx, id, name, false)
	if err != nil {
		return err
	}
	if snapshot.Fingerprint != request.Fingerprint {
		return ErrWorkerDrift
	}
	if snapshot.Record == nil {
		return ErrRevision
	}
	if snapshot.Record.CronIntent == nil {
		return nil
	}
	if snapshot.Record.Revision != request.Revision {
		return ErrRevision
	}
	snapshot.Record.CronIntent = nil
	return m.saveWorkerOutcome(snapshot.Record, credential)
}
