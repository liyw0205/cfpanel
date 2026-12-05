package tunnel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func snapshotMode(item runningTunnel) string {
	if item.Mode == "" {
		return "process"
	}
	return item.Mode
}

func (m *Manager) runningSnapshot(ctx context.Context, binary string) ([]runningTunnel, error) {
	snapshot := m.runtime.running(binary)
	mode := m.config().Runtime.Mode
	if mode == "process" {
		for _, item := range m.List() {
			if item.Ownership == "managed" && item.RuntimeMode != "process" {
				return nil, errors.New("managed tunnel runtime does not match the configured process mode")
			}
		}
		return snapshot, nil
	}
	if mode != "systemd" {
		return nil, errors.New("unsupported tunnel runtime mode")
	}
	if len(snapshot) != 0 {
		return nil, errors.New("process tunnels are active while systemd mode is configured")
	}
	for _, view := range m.List() {
		if view.Ownership != "managed" {
			continue
		}
		if view.RuntimeMode != "systemd" {
			return nil, errors.New("managed tunnel runtime does not match the configured systemd mode")
		}
		if view.RuntimeState == "unknown" {
			return nil, errors.New("cannot verify systemd tunnel state before binary update")
		}
		if !runtimeIsActive(view.RuntimeState) {
			continue
		}
		if !credentialMatchesFile(m.store, view.ID) || m.localConfigState(view.State) != "valid" {
			return nil, ErrNotReady
		}
		configuration, err := m.store.Read(filepath.Join("tunnels", view.ID, "runtime.yml"), 64<<10)
		if err != nil || len(configuration) == 0 {
			return nil, errors.New("running systemd tunnel has no valid runtime configuration snapshot")
		}
		home := m.store.Path("cloudflare/home")
		if err := m.systemd.ValidateUnit(ctx, view.ID, binary, m.store.Path(filepath.Join("tunnels", view.ID, "runtime.yml")), home); err != nil {
			return nil, err
		}
		snapshot = append(snapshot, runningTunnel{Mode: "systemd", ID: view.ID, Binary: binary, Configuration: configuration})
	}
	slices.SortFunc(snapshot, func(a, b runningTunnel) int { return strings.Compare(a.ID, b.ID) })
	return snapshot, nil
}

func (m *Manager) stopSnapshot(ctx context.Context, item runningTunnel) error {
	switch snapshotMode(item) {
	case "process":
		return m.runtime.Stop(item.ID)
	case "systemd":
		return m.systemd.Stop(ctx, item.ID)
	default:
		return errors.New("unsupported runtime in binary recovery snapshot")
	}
}

func (m *Manager) startSnapshot(ctx context.Context, item runningTunnel) error {
	switch snapshotMode(item) {
	case "process":
		return m.runtime.start(ctx, item)
	case "systemd":
		if len(item.Configuration) == 0 || len(item.Configuration) > 64<<10 {
			return errors.New("invalid systemd runtime configuration snapshot")
		}
		if err := m.store.Write(filepath.Join("tunnels", item.ID, "runtime.yml"), item.Configuration); err != nil {
			return err
		}
		home, err := m.store.Mkdir("cloudflare/home")
		if err != nil {
			return err
		}
		return m.systemd.Restart(ctx, item.ID, item.Binary, m.store.Path(filepath.Join("tunnels", item.ID, "runtime.yml")), home)
	default:
		return errors.New("unsupported runtime in binary recovery snapshot")
	}
}

type binarySwitchRecord struct {
	Schema          int                          `json:"schema"`
	DataDir         string                       `json:"dataDir"`
	Binary          cloudflared.BinarySwitchPlan `json:"binary"`
	TaskID          string                       `json:"taskId"`
	Phase           string                       `json:"phase"`
	Running         []runningTunnel              `json:"running"`
	RestartRunning  bool                         `json:"restartRunning"`
	UpdatedAt       time.Time                    `json:"updatedAt"`
	Result          map[string]any               `json:"result,omitempty"`
	RecoveryOutcome string                       `json:"recoveryOutcome,omitempty"`
}

func (m *Manager) SwitchBinary(ctx context.Context, run *tasks.Run, restartRunning bool, plan cloudflared.BinarySwitchPlan, apply, rollback func() error) (map[string]any, error) {
	m.maintenance.Lock()
	defer m.maintenance.Unlock()
	resume := m.runtime.PauseRecovery()
	defer resume()
	if !plan.Valid() || plan.TaskID != run.ID() {
		return nil, errors.New("invalid binary switch identity")
	}
	snapshot, err := m.runningSnapshot(ctx, m.binary.Binary())
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(snapshot))
	for _, item := range snapshot {
		state, err := readState(m.store, item.ID)
		if err != nil {
			return nil, err
		}
		if state.Ownership != "managed" || state.RuntimeMode != snapshotMode(item) {
			return nil, ErrNotManaged
		}
		ids = append(ids, item.ID)
	}
	result := map[string]any{"runningBefore": ids, "restartRunning": restartRunning, "localHealth": "not_applicable", "connectorHealth": "not_verified", "oldVersion": plan.OldVersion, "newVersion": plan.NewVersion, "rolledBack": false}
	if plan.Method == "pkg" {
		result["installMethod"], result["packageRollbackUnavailable"] = "pkg", true
	}
	record := binarySwitchRecord{Schema: 1, DataDir: m.store.Dir, Binary: plan, TaskID: run.ID(), Running: snapshot, RestartRunning: restartRunning}
	save := func(phase string) error {
		record.Phase, record.UpdatedAt, record.Result = phase, time.Now().UTC(), result
		return m.store.WriteJSON("updates/cloudflared/runtime-switch.json", record)
	}
	if err := save("prepared"); err != nil {
		return nil, err
	}
	stop := func() error {
		var failures []error
		for _, item := range snapshot {
			if err := m.stopSnapshot(context.WithoutCancel(ctx), item); err != nil {
				failures = append(failures, fmt.Errorf("stop %s: %w", item.ID, err))
			}
		}
		return errors.Join(failures...)
	}
	restore := func() []string {
		failed := []string{}
		for _, item := range snapshot {
			if err := m.startSnapshot(ctx, item); err != nil {
				failed = append(failed, item.ID)
			}
		}
		return failed
	}
	recover := func(cause error, changed bool) (map[string]any, error) {
		_ = run.Phase("rolling_back", false)
		journalErr := save("rolling_back")
		if changed {
			if err := stop(); err != nil {
				result["recoveryRequired"] = true
				return result, tasks.Partial(errors.Join(cause, err, journalErr), result)
			}
			if err := rollback(); err != nil {
				result["recoveryRequired"] = true
				return result, tasks.Partial(errors.Join(cause, err, journalErr), result)
			}
			result["rolledBack"] = plan.Method != "pkg"
			if plan.Method == "pkg" {
				result["installedVersion"] = m.binary.Status(ctx).CurrentVersion
			}
		}
		failed := restore()
		result["failedToRestore"] = failed
		result["runtimeRestored"] = len(failed) == 0
		result["recoveryRequired"] = len(failed) > 0 || journalErr != nil
		persistErr := save("failed")
		if len(failed) > 0 || persistErr != nil || journalErr != nil {
			result["recoveryRequired"] = true
			return result, tasks.Partial(errors.Join(cause, journalErr, persistErr), result)
		}
		return result, cause
	}
	if err := run.Phase("stopping_running_tunnels", false); err != nil {
		return result, err
	}
	if err := save("stopping"); err != nil {
		return result, err
	}
	if err := stop(); err != nil {
		return recover(err, false)
	}
	if err := run.Phase("switching_binary", false); err != nil {
		return recover(err, false)
	}
	if err := save("switching"); err != nil {
		return recover(err, false)
	}
	if err := apply(); err != nil {
		return recover(err, true)
	}
	if restartRunning && len(snapshot) > 0 {
		if err := run.Phase("restoring_running_tunnels", false); err != nil {
			return recover(err, true)
		}
		if err := save("restoring"); err != nil {
			return recover(err, true)
		}
		if failed := restore(); len(failed) > 0 {
			result["failedNewVersion"] = failed
			return recover(errors.New("new binary could not restart all previously running tunnels"), true)
		}
		// This proves local runtime survival only; remote connector health is separate.
		time.Sleep(time.Second)
		failed := []string{}
		for _, item := range snapshot {
			if state := m.runtimeState(item.ID); state != "running" {
				failed = append(failed, item.ID)
			}
		}
		if len(failed) > 0 {
			result["failedNewVersion"] = failed
			return recover(errors.New("new connector exited during local health check"), true)
		}
		result["localHealth"] = "running"
	} else if len(snapshot) > 0 {
		result["localHealth"] = "intentionally_stopped"
	}
	result["runtimeRestored"] = restartRunning || len(snapshot) == 0
	if err := save("completed"); err != nil {
		return recover(err, true)
	}
	return result, nil
}
