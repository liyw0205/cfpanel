package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const switchJournal = "updates/cloudflared/runtime-switch.json"

func (m *Manager) readSwitch() (binarySwitchRecord, error) {
	var record binarySwitchRecord
	err := m.store.ReadJSON(switchJournal, &record)
	if err != nil {
		return record, err
	}
	if record.Schema != 1 || record.DataDir != m.store.Dir || !record.Binary.Valid() || record.TaskID != record.Binary.TaskID {
		return record, errors.New("invalid binary switch journal identity")
	}
	switch record.Phase {
	case "prepared", "stopping", "switching", "restoring", "rolling_back", "failed", "completed":
		if record.RecoveryOutcome != "" {
			return record, errors.New("unexpected binary recovery outcome")
		}
	case "recovering", "recovered":
		if record.RecoveryOutcome != "committed" && record.RecoveryOutcome != "rollback" && !(record.Binary.Method == "pkg" && record.RecoveryOutcome == "package") {
			return record, errors.New("invalid binary recovery outcome")
		}
	default:
		return record, errors.New("unknown binary switch journal phase")
	}
	return record, nil
}

// An unresolved journal must not lose its backup to a second installation.
func (m *Manager) CheckUpdateRecovery() error {
	if err := m.CheckMigrationRecovery(); err != nil {
		return err
	}
	record, err := m.readSwitch()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Phase == "completed" || record.Phase == "failed" && record.Result["runtimeRestored"] == true && record.Result["recoveryRequired"] != true {
		return nil
	}
	return errors.New("previous binary installation needs recovery; backup preserved")
}

func (m *Manager) validateRecoverySnapshot(ctx context.Context, snapshot []runningTunnel) error {
	if len(snapshot) > 256 || m.config().Cloudflared.BinaryMode != "managed" {
		return errors.New("unsupported binary runtime recovery")
	}
	seen := map[string]bool{}
	for _, item := range snapshot {
		mode := snapshotMode(item)
		if !validID(item.ID) || seen[item.ID] || item.Binary != m.binary.Binary() || len(item.Configuration) == 0 || len(item.Configuration) > 64<<10 || mode != m.config().Runtime.Mode {
			return errors.New("invalid running tunnel recovery snapshot")
		}
		seen[item.ID] = true
		state, err := readState(m.store, item.ID)
		if err != nil {
			return err
		}
		if state.Ownership != "managed" || state.RuntimeMode != mode || !credentialMatchesFile(m.store, item.ID) {
			return ErrNotReady
		}
		var saved struct {
			Tunnel      string `json:"tunnel"`
			Credentials string `json:"credentials-file"`
			URL         string `json:"url"`
			Protocol    string `json:"protocol"`
		}
		if err := json.Unmarshal(item.Configuration, &saved); err != nil {
			return err
		}
		if saved.Tunnel != item.ID || saved.Credentials != m.store.Path(filepath.Join("tunnels", item.ID, "credentials.json")) || !config.ValidOrigin(saved.URL) || !validProtocol(saved.Protocol) || string(item.Configuration) != string(m.configYAML(item.ID, saved.URL, saved.Protocol)) {
			return errors.New("unsafe runtime configuration in recovery journal")
		}
		if mode == "systemd" {
			runtimeConfig := m.store.Path(filepath.Join("tunnels", item.ID, "runtime.yml"))
			if err := m.systemd.ValidateUnit(ctx, item.ID, item.Binary, runtimeConfig, m.store.Path("cloudflare/home")); err != nil {
				return fmt.Errorf("invalid systemd recovery unit: %w", err)
			}
		} else if mode != "process" {
			return errors.New("unsupported runtime in binary recovery snapshot")
		}
	}
	return nil
}

// Recover runs before HTTP and ordinary autoStart. Its boolean suppresses
// ordinary autoStart only when a binary journal restored explicit runtime intent.
func (m *Manager) Recover(ctx context.Context, tm *tasks.Manager) (bool, error) {
	m.maintenance.Lock()
	defer m.maintenance.Unlock()
	resume := m.runtime.PauseRecovery()
	defer resume()
	record, err := m.readSwitch()
	if errors.Is(err, os.ErrNotExist) {
		if err := m.runtime.Reclaim(ctx); err != nil {
			return false, err
		}
		return false, m.recoverPendingOperations(ctx, tm)
	}
	if err != nil {
		return true, err
	}
	task, err := tm.Get(record.TaskID)
	if err != nil || task.Kind != "cloudflared.install" {
		return true, errors.New("binary recovery journal does not match an installation task")
	}
	acknowledged := task.State == "succeeded" && record.Phase == "completed" ||
		(task.State == "failed" || task.State == "partial") && record.Phase == "failed" && record.Result["runtimeRestored"] == true && record.Result["recoveryRequired"] != true ||
		(task.State == "succeeded" || task.State == "failed") && record.Phase == "recovered"
	if acknowledged {
		if err := m.runtime.Reclaim(ctx); err != nil {
			return false, err
		}
		if err := m.store.Remove(switchJournal); err != nil {
			return false, err
		}
		if err := store.SyncDirectory(m.store.Path("updates/cloudflared")); err != nil {
			return false, err
		}
		return false, m.recoverPendingOperations(ctx, tm)
	}
	if task.State != "interrupted" && task.State != "partial" && task.State != "failed" {
		return true, errors.New("binary recovery task is not interrupted")
	}
	if err := m.validateRecoverySnapshot(ctx, record.Running); err != nil {
		return true, err
	}
	if err := m.runtime.Reclaim(ctx); err != nil {
		return true, err
	}
	if record.RecoveryOutcome == "" {
		record.RecoveryOutcome = "rollback"
		if record.Binary.Method == "pkg" {
			record.RecoveryOutcome = "package"
		}
		if record.Phase == "completed" {
			record.RecoveryOutcome = "committed"
		}
	}
	result := map[string]any{
		"oldVersion": record.Binary.OldVersion, "newVersion": record.Binary.NewVersion,
		"recoveredAfterInterruption": true, "rolledBack": record.RecoveryOutcome == "rollback",
		"restartRunning": record.RestartRunning, "connectorHealth": "not_verified",
		"recoveryRequired": true,
	}
	if record.Binary.Method == "pkg" {
		result["installMethod"], result["packageRollbackUnavailable"] = "pkg", true
	}
	save := func(phase string) error {
		record.Phase, record.UpdatedAt, record.Result = phase, time.Now().UTC(), result
		return m.store.WriteJSON(switchJournal, record)
	}
	if err := save("recovering"); err != nil {
		return true, err
	}
	fail := func(cause error) (bool, error) {
		persistErr := save("recovering")
		taskErr := tm.RecordInstallRecovery(record.TaskID, "partial", result, "binary recovery incomplete; inspect local recovery state")
		return true, errors.Join(cause, persistErr, taskErr)
	}
	if record.RecoveryOutcome == "committed" {
		err = m.binary.VerifySwitch(record.Binary, true)
	} else {
		err = m.binary.RollbackSwitch(record.Binary)
	}
	if err != nil {
		return fail(err)
	}
	if record.Binary.Method == "pkg" {
		m.binary.Invalidate()
		result["installedVersion"] = m.binary.Status(ctx).CurrentVersion
	}
	ids, restored := []string{}, []string{}
	for _, item := range record.Running {
		ids = append(ids, item.ID)
	}
	result["runningBefore"] = ids
	if record.RecoveryOutcome != "committed" || record.RestartRunning {
		for _, item := range record.Running {
			if err := m.startSnapshot(ctx, item); err != nil {
				result["restored"] = restored
				return fail(fmt.Errorf("restore recorded tunnel %s: %w", item.ID, err))
			}
			restored = append(restored, item.ID)
		}
	}
	result["restored"], result["recoveryRequired"], result["runtimeRestored"] = restored, false, true
	result["localHealth"] = "not_applicable"
	if len(restored) > 0 {
		result["localHealth"] = "running"
	} else if len(ids) > 0 {
		result["localHealth"] = "intentionally_stopped"
	}
	if err := save("recovered"); err != nil {
		return true, err
	}
	state, message := "succeeded", ""
	if record.RecoveryOutcome == "rollback" {
		state, message = "failed", "interrupted binary installation rolled back; recorded runtime restored"
	} else if record.RecoveryOutcome == "package" {
		state, message = "failed", "interrupted pkg installation; usable recorded package and runtime verified, no package downgrade performed"
	}
	if err := tm.RecordInstallRecovery(record.TaskID, state, result, message); err != nil {
		return true, err
	}
	if err := m.store.Remove(switchJournal); err != nil {
		return true, err
	}
	if err := store.SyncDirectory(m.store.Path("updates/cloudflared")); err != nil {
		return true, err
	}
	return true, m.recoverPendingOperations(ctx, tm)
}

func (m *Manager) recoverPendingOperations(ctx context.Context, tm *tasks.Manager) error {
	if _, err := m.RecoverMigrations(ctx, tm); err != nil {
		return err
	}
	_, err := m.RecoverCreations(ctx, tm)
	return err
}
