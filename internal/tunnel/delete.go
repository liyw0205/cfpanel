package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrCleanupUnavailable = errors.New("local deletion cleanup is unavailable; inspect the original task and local state")

func deletionStateHash(state State) (string, error) {
	// Runtime-only changes must not invalidate cleanup after an explicit stop.
	state.RuntimeState, state.LastError, state.RestartRequired = "", "", false
	state.UpdatedAt = time.Time{}
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func DeleteCleanupAvailable(task tasks.Task) bool {
	hash, _ := task.Result["localStateHash"].(string)
	decoded, err := hex.DecodeString(hash)
	mode, _ := task.Result["localRuntimeMode"].(string)
	scope, _ := task.Result["localSystemdScope"].(string)
	return task.Kind == "tunnel.delete" && cloudflared.ValidUUID(task.TargetID) && task.Result["id"] == task.TargetID &&
		task.Result["remoteDeleted"] == true && err == nil && len(decoded) == sha256.Size &&
		(mode == "process" || mode == "systemd" || mode == "none") &&
		(mode != "systemd" || scope == "user" || scope == "system") &&
		(task.State == "partial" && task.Result["cleanupPending"] == true ||
			task.State == "succeeded" && task.Result["localCleaned"] == true && task.Result["localCleanupRetried"] == true)
}

// A cleanup retry uses the acknowledged deletion, never a fresh remote snapshot.
func (m *Manager) CleanupDeleted(ctx context.Context, run *tasks.Run, manager *tasks.Manager, taskID, confirmName string) (map[string]any, error) {
	original, err := manager.Get(taskID)
	if err != nil {
		return nil, err
	}
	if !DeleteCleanupAvailable(original) {
		return nil, ErrCleanupUnavailable
	}
	id := original.TargetID
	unlock := m.tunnelLock(id)
	defer unlock()
	original, err = manager.Get(taskID)
	if err != nil || !DeleteCleanupAvailable(original) {
		return nil, ErrCleanupUnavailable
	}
	if confirmName != original.Result["name"] {
		return nil, ErrInvalidInput
	}
	result := map[string]any{"id": id, "name": confirmName, "deletionTaskId": taskID, "remoteDeleted": true, "localCleaned": false, "dnsPreserved": true}
	if original.Result["localCleanupRetried"] == true && original.Result["localCleaned"] == true {
		result["localCleaned"] = true
		return result, nil
	}
	if err := run.Phase("checking_local_cleanup", false); err != nil {
		return nil, err
	}
	mode, _ := original.Result["localRuntimeMode"].(string)
	state, err := readState(m.store, id)
	if errors.Is(err, os.ErrNotExist) {
		// Missing state in an existing directory is not proof that it is safe to remove.
		if _, statErr := os.Lstat(m.store.Path(filepath.Join("tunnels", id))); !errors.Is(statErr, os.ErrNotExist) {
			return nil, ErrCleanupUnavailable
		}
	} else if err != nil {
		return nil, err
	} else {
		hash, hashErr := deletionStateHash(state)
		if hashErr != nil || hash != original.Result["localStateHash"] || state.RuntimeMode != mode {
			return nil, ErrCleanupUnavailable
		}
	}
	if m.runtime.Active(id) || runtimeIsActive(m.runtimeState(id)) {
		return nil, errors.New("local tunnel is active; stop it before retrying cleanup")
	}
	if mode == "systemd" {
		cfg := m.config()
		if cfg.Runtime.Mode != mode || cfg.Runtime.SystemdScope != original.Result["localSystemdScope"] {
			return nil, ErrCleanupUnavailable
		}
	}
	if err := run.Phase("cleaning_local_tunnel", false); err != nil {
		return nil, err
	}
	if mode == "systemd" {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cancel()
		info, err := m.systemd.Inspect(cleanupCtx, id)
		if err != nil {
			return result, tasks.Partial(err, result)
		}
		if info.Present && info.State != "stopped" {
			return nil, errors.New("local systemd tunnel is not stopped; inspect it before retrying cleanup")
		}
		if err := m.systemd.Remove(cleanupCtx, id); err != nil {
			return result, tasks.Partial(err, result)
		}
	}
	if err := m.store.RemoveTree(filepath.Join("tunnels", id)); err != nil {
		return result, tasks.Partial(err, result)
	}
	result["localCleaned"] = true
	if err := manager.CompleteDeleteCleanup(taskID); err != nil {
		return result, tasks.Partial(err, result)
	}
	return result, nil
}

func (m *Manager) waitRemoteDrain(ctx context.Context, account *cloudflared.Account, id string) (*cloudflared.RemoteTunnel, error) {
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(m.drainInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		snapshot, err := account.Refresh(ctx)
		if err != nil {
			return nil, err
		}
		var remote *cloudflared.RemoteTunnel
		for _, item := range snapshot.Items {
			if item.ID == id {
				remote = &item
				break
			}
		}
		if remote == nil || remote.Connections == 0 {
			return remote, nil
		}
	}
	return nil, errors.New("active_remote_connections: remote connectors remain active after local stop")
}
