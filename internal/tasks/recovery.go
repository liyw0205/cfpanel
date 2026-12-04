package tasks

import (
	"errors"
	"time"
)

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
