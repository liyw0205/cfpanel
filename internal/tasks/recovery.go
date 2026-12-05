package tasks

import (
	"errors"
	"time"
)

func (m *Manager) CompleteDeleteCleanup(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return ErrNotFound
	}
	if t.Kind == "tunnel.delete" && t.State == "succeeded" && t.Result["localCleaned"] == true && t.Result["localCleanupRetried"] == true {
		return nil
	}
	if t.Kind != "tunnel.delete" || t.State != "partial" || m.cancel[id] != nil || t.Result["remoteDeleted"] != true || t.Result["cleanupPending"] != true {
		return errors.New("task cannot accept local deletion cleanup")
	}
	result := make(map[string]any, len(t.Result)+1)
	for key, value := range t.Result {
		result[key] = value
	}
	delete(result, "cleanupPending")
	result["localCleaned"], result["localCleanupRetried"] = true, true
	now := time.Now().UTC()
	t.State, t.Phase, t.Error, t.CanCancel = "succeeded", "local_cleanup_completed", "", false
	t.ChangedAt, t.FinishedAt, t.Result = now, &now, result
	if err := m.save(t); err != nil {
		return err
	}
	m.items[id] = t
	return nil
}

// Keep the original request/key hashes so retrying a recovered installation is
// still idempotent. Never rewrite a live task or an unrelated operation.
func (m *Manager) RecordInstallRecovery(id, state string, result map[string]any, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return ErrNotFound
	}
	if t.Kind != "cloudflared.install" || active(t.State) || m.cancel[id] != nil || t.State != "interrupted" && t.State != "partial" && t.State != "failed" {
		return errors.New("task cannot accept binary recovery result")
	}
	if state != "succeeded" && state != "failed" && state != "partial" {
		return errors.New("invalid binary recovery task state")
	}
	now := time.Now().UTC()
	t.State, t.Phase, t.Error, t.CanCancel = state, "startup_recovery", message, false
	t.ChangedAt, t.FinishedAt, t.Result, t.URL = now, &now, result, ""
	if err := m.save(t); err != nil {
		return err
	}
	m.items[id] = t
	return nil
}

func (m *Manager) RecordCreateRecovery(id, state string, result map[string]any, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return ErrNotFound
	}
	if t.Kind != "tunnel.create" || m.cancel[id] != nil || t.State != "interrupted" && t.State != "partial" {
		return errors.New("task cannot accept tunnel creation recovery result")
	}
	if state != "succeeded" && state != "failed" && state != "partial" {
		return errors.New("invalid tunnel creation recovery task state")
	}
	now := time.Now().UTC()
	t.State, t.Phase, t.Error, t.CanCancel = state, "startup_recovery", message, false
	t.ChangedAt, t.FinishedAt, t.Result, t.URL = now, &now, result, ""
	if err := m.save(t); err != nil {
		return err
	}
	m.items[id] = t
	return nil
}

func (m *Manager) RecordMigrationRecovery(id, state string, result map[string]any, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return ErrNotFound
	}
	if t.Kind != "tunnel.migrate" || active(t.State) || m.cancel[id] != nil || t.State != "interrupted" && t.State != "partial" && t.State != "failed" && t.State != "cancelled" {
		return errors.New("task cannot accept tunnel migration recovery result")
	}
	if state != "succeeded" && state != "failed" && state != "partial" {
		return errors.New("invalid tunnel migration recovery task state")
	}
	now := time.Now().UTC()
	t.State, t.Phase, t.Error, t.CanCancel = state, "startup_recovery", message, false
	t.ChangedAt, t.FinishedAt, t.Result, t.URL = now, &now, result, ""
	if err := m.save(t); err != nil {
		return err
	}
	m.items[id] = t
	return nil
}
