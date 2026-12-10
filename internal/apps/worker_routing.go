package apps

import (
	"context"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type WorkerRoutingSnapshot struct {
	State      *cloudflareapi.WorkerRoutingState `json:"state,omitempty"`
	Record     *Record                           `json:"record,omitempty"`
	CheckedAt  time.Time                         `json:"checkedAt"`
	CacheMiss  bool                              `json:"cacheMiss"`
	Stale      bool                              `json:"stale"`
	credential string
}

func (m *Manager) CachedWorkerRouting(id, name string) (WorkerRoutingSnapshot, error) {
	if !cloudflareapi.ValidWorkerName(name) {
		return WorkerRoutingSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	if credential.Token == "" {
		return WorkerRoutingSnapshot{}, ErrTokenRequired
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	snapshot, ok := m.routing[id+":"+name]
	if !ok || snapshot.credential != profile.AccountID+":"+tokenFingerprint(credential) {
		snapshot = WorkerRoutingSnapshot{CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, snapshot.CacheMiss || time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) RefreshWorkerRouting(ctx context.Context, id, name string, automatic bool) (WorkerRoutingSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	cached, err := m.CachedWorkerRouting(id, name)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	if automatic && !cached.CacheMiss && !cached.Stale {
		return cached, nil
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	state, err := m.Client.ReadWorkerRoutingState(ctx, credential.Token, profile.AccountID, name)
	if ctx.Err() != nil {
		return WorkerRoutingSnapshot{}, ctx.Err()
	}
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	currentProfile, current, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return WorkerRoutingSnapshot{}, ErrRevision
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerRoutingSnapshot{}, err
	}
	snapshot := WorkerRoutingSnapshot{State: &state, Record: record, CheckedAt: time.Now().UTC(), credential: profile.AccountID + ":" + tokenFingerprint(credential)}
	if m.routing == nil {
		m.routing = map[string]WorkerRoutingSnapshot{}
	}
	m.routing[id+":"+name] = snapshot
	return snapshot, nil
}
