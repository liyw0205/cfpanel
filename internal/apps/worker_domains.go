package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrDomainPending = errors.New("此 Worker 仍有待核验的域名操作，请先刷新域名或确认当前状态")
var ErrWorkerUnmanaged = errors.New("请先明确接管 Worker，且完成部署核验后再修改")

type WorkerDomainIntent struct {
	Action    string    `json:"action"`
	Hostname  string    `json:"hostname"`
	ZoneID    string    `json:"zoneId"`
	DomainID  string    `json:"domainId,omitempty"`
	TaskID    string    `json:"taskId"`
	CreatedAt time.Time `json:"createdAt"`
}

func validDomainIntent(intent *WorkerDomainIntent) bool {
	hostname, err := cloudflareapi.NormalizeWorkerHostname(intent.Hostname)
	return err == nil && hostname == intent.Hostname && cloudflareapi.ValidAccountID(intent.ZoneID) && taskIDPattern.MatchString(intent.TaskID) && !intent.CreatedAt.IsZero() && (intent.Action == "attach" && intent.DomainID == "" || intent.Action == "detach" && cloudflareapi.ValidWorkerDomainID(intent.DomainID))
}

type WorkerDomainsSnapshot struct {
	Items       []cloudflareapi.WorkerDomain `json:"items"`
	Record      *Record                      `json:"record,omitempty"`
	CheckedAt   time.Time                    `json:"checkedAt"`
	CacheMiss   bool                         `json:"cacheMiss"`
	Stale       bool                         `json:"stale"`
	fingerprint string
}

type WorkerZonesSnapshot struct {
	Items       []cloudflareapi.WorkerZone `json:"items"`
	CheckedAt   time.Time                  `json:"checkedAt"`
	CacheMiss   bool                       `json:"cacheMiss"`
	Stale       bool                       `json:"stale"`
	fingerprint string
}

func (m *Manager) CachedWorkerDomains(id, name string) (WorkerDomainsSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerDomainsSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerDomainsSnapshot{}, ErrTokenRequired
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	snapshot, ok := m.domains[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) {
		snapshot = WorkerDomainsSnapshot{Items: []cloudflareapi.WorkerDomain{}, CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) CachedWorkerZones(id string) (WorkerZonesSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerZonesSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerZonesSnapshot{}, ErrTokenRequired
	}
	snapshot, ok := m.zones[id]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) {
		snapshot = WorkerZonesSnapshot{Items: []cloudflareapi.WorkerZone{}, CacheMiss: true}
	}
	snapshot.Stale = time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) RefreshWorkerZones(ctx context.Context, id string) error {
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return err
	}
	items, err := m.Client.WorkerZones(ctx, credential.Token, profile.AccountID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) {
		return ErrRevision
	}
	if m.zones == nil {
		m.zones = map[string]WorkerZonesSnapshot{}
	}
	m.zones[id] = WorkerZonesSnapshot{Items: items, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	return nil
}

func domainMatchesWorker(domain cloudflareapi.WorkerDomain, name string) bool {
	return domain.Service == name && (domain.Environment == "" || domain.Environment == "production")
}

func domainIntentDone(intent *WorkerDomainIntent, items []cloudflareapi.WorkerDomain, name string) bool {
	if intent == nil {
		return true
	}
	for _, item := range items {
		if intent.Action == "detach" && item.ID == intent.DomainID {
			return false
		}
		if intent.Action == "attach" && item.Hostname == intent.Hostname && item.ZoneID == intent.ZoneID && domainMatchesWorker(item, name) && (item.Enabled == nil || *item.Enabled) {
			return true
		}
	}
	return intent.Action == "detach"
}

func (m *Manager) RefreshWorkerDomains(ctx context.Context, id, name string) (WorkerDomainsSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerDomainsSnapshot{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	items, err := m.Client.WorkerDomains(ctx, credential.Token, profile.AccountID)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	if record != nil && record.DomainIntent != nil && domainIntentDone(record.DomainIntent, items, name) {
		record.DomainIntent = nil
		if err := m.saveWorkerOutcome(record, credential); err != nil {
			return WorkerDomainsSnapshot{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerDomainsSnapshot{}, err
	}
	if tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerDomainsSnapshot{}, ErrRevision
	}
	filtered := []cloudflareapi.WorkerDomain{}
	for _, item := range items {
		if item.Service == name {
			filtered = append(filtered, item)
		}
	}
	snapshot := WorkerDomainsSnapshot{Items: filtered, Record: record, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	if m.domains == nil {
		m.domains = map[string]WorkerDomainsSnapshot{}
	}
	m.domains[id+":"+name] = snapshot
	return snapshot, nil
}

type WorkerDomainRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
	Hostname    string `json:"hostname"`
	ZoneID      string `json:"zoneId"`
	DomainID    string `json:"domainId"`
	Fingerprint string `json:"fingerprint"`
}

func (m *Manager) ChangeWorkerDomain(ctx context.Context, id, name, action string, request WorkerDomainRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "hostname": request.Hostname, "action": action}
	if !cloudflareapi.ValidWorkerName(name) || request.ConfirmName != name || action != "attach" && action != "detach" {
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
	if record.CronIntent != nil {
		return result, ErrCronPending
	}
	if record.DomainIntent != nil {
		return result, ErrDomainPending
	}
	if record.AccessIntent != nil {
		return result, ErrAccessPending
	}
	if record.DeleteIntent != nil {
		return result, ErrDeletePending
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	if err := run.Phase("checking_worker_domain", true); err != nil {
		return result, err
	}
	if _, err := m.Client.ReadWorker(ctx, credential.Token, profile.AccountID, name); err != nil {
		return result, err
	}
	items, err := m.Client.WorkerDomains(ctx, credential.Token, profile.AccountID)
	if err != nil {
		return result, err
	}
	intent := &WorkerDomainIntent{Action: action, Hostname: request.Hostname, ZoneID: request.ZoneID, TaskID: run.ID(), CreatedAt: time.Now().UTC()}
	if action == "attach" {
		for _, item := range items {
			if item.Hostname == request.Hostname {
				return result, cloudflareapi.ErrDomainConflict
			}
		}
		if err := m.Client.CheckWorkerDomainZone(ctx, credential.Token, profile.AccountID, request.ZoneID, request.Hostname); err != nil {
			return result, err
		}
	} else {
		found := false
		for _, item := range items {
			if item.ID != request.DomainID {
				continue
			}
			if !domainMatchesWorker(item, name) || item.Fingerprint != request.Fingerprint || item.Hostname != request.Hostname || item.ZoneID != request.ZoneID {
				return result, ErrWorkerDrift
			}
			intent.DomainID = item.ID
			found = true
		}
		if !found {
			return result, ErrWorkerDrift
		}
	}
	if !validDomainIntent(intent) {
		return result, ErrInput
	}
	if err := run.Phase("writing_worker_domain", false); err != nil {
		return result, err
	}
	record.Schema, record.DomainIntent = max(record.Schema, 2), intent
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		return result, err
	}
	if action == "attach" {
		err = m.Client.AttachWorkerDomain(ctx, credential.Token, profile.AccountID, name, request.ZoneID, request.Hostname)
	} else {
		err = m.Client.DetachWorkerDomain(ctx, credential.Token, profile.AccountID, request.DomainID)
	}
	writeErr := err
	if isDefiniteWorkerRejection(writeErr) {
		record.DomainIntent = nil
		return result, errors.Join(writeErr, m.saveWorkerOutcome(record, credential))
	}
	_ = run.Phase("verifying_worker_domain", false)
	snapshot, verifyErr := m.RefreshWorkerDomains(ctx, id, name)
	if verifyErr == nil && snapshot.Record != nil && snapshot.Record.DomainIntent == nil {
		result["verified"] = true
		if action == "detach" {
			result["certificateRetained"] = true
		}
		return result, nil
	}
	result["verifyRequired"] = true
	if writeErr == nil && verifyErr == nil {
		verifyErr = ErrDomainPending
	}
	return result, tasks.Partial(errors.Join(writeErr, verifyErr), result)
}

// Acknowledge accepts a freshly read state without replaying a domain mutation.
func (m *Manager) AcknowledgeWorkerDomain(ctx context.Context, id, name string, revision int64) error {
	_, credential, err := m.workerCredential(id)
	if err != nil {
		return err
	}
	record, err := m.record(id, name)
	if err != nil {
		return err
	}
	if record == nil || record.Revision != revision || record.DomainIntent == nil {
		return ErrRevision
	}
	if _, err := m.RefreshWorkerDomains(ctx, id, name); err != nil {
		return err
	}
	latest, err := m.record(id, name)
	if err != nil {
		return err
	}
	if latest == nil {
		return ErrRevision
	}
	if latest.DomainIntent == nil {
		return nil
	}
	if latest.Revision != revision {
		return ErrRevision
	}
	latest.DomainIntent = nil
	return m.saveWorkerOutcome(latest, credential)
}
