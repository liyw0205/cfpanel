package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const migrationStagePrefix = "tunnel-migration-"

type migrationFile struct {
	Path   string      `json:"path"`
	Exists bool        `json:"exists"`
	Mode   os.FileMode `json:"mode,omitempty"`
	Backup string      `json:"backup,omitempty"`
	SHA256 string      `json:"sha256,omitempty"`
}

type migrationRecord struct {
	Schema    int               `json:"schema"`
	DataDir   string            `json:"dataDir"`
	TaskID    string            `json:"taskId"`
	TunnelID  string            `json:"tunnelId"`
	Phase     string            `json:"phase"`
	StartedAt time.Time         `json:"startedAt"`
	Files     []migrationFile   `json:"files"`
	Committed map[string]string `json:"committed,omitempty"`
}

func migrationStage(taskID string) string {
	return filepath.Join("tmp", migrationStagePrefix+taskID)
}

func (m *Manager) CheckMigrationRecovery() error {
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), migrationStagePrefix) {
			return errors.New("previous tunnel migration needs local recovery; restart CFPanel before migrating again")
		}
	}
	return nil
}

func migrationPaths(id string) []string {
	return append(migrationPathsV1(id), "cloudflare/accounts/registry.json")
}

func migrationPathsV1(id string) []string {
	base := filepath.Join("tunnels", id)
	return []string{
		"cloudflare/cert.pem",
		"cloudflare/cert.previous.pem",
		"cloudflare/remote.json",
		filepath.Join(base, "credentials.json"),
		filepath.Join(base, "config.yml"),
		filepath.Join(base, "state.json"),
	}
}

func migrationFileLimit(path string) int64 {
	if path == "cloudflare/remote.json" {
		return 1 << 20
	}
	if strings.HasSuffix(path, ".pem") || strings.HasSuffix(path, "credentials.json") {
		return cloudflared.CredentialLimit
	}
	return 64 << 10
}

func (m *Manager) backupLegacySources(taskID, dir, name string, certificate, credentials []byte, fingerprint string) error {
	if !validTaskID(taskID) {
		return errors.New("invalid migration backup identity")
	}
	data, err := readLegacyRegular(filepath.Join(dir, name), legacyConfigLimit)
	if err != nil || legacyFingerprint(data, credentials) != fingerprint {
		return errors.New("legacy configuration changed before backup")
	}
	base := filepath.Join("backups", "migrations", taskID)
	root, err := m.store.Mkdir("backups/migrations")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	if len(entries) >= createStageLimit {
		return errors.New("migration source backup storage is full; archive old backups locally before migrating")
	}
	for name, contents := range map[string][]byte{"config.yml": data, "cert.pem": certificate, "credentials.json": credentials} {
		if err := m.store.Write(filepath.Join(base, name), contents); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) beginMigration(taskID, tunnelID string) (string, migrationRecord, error) {
	if !validTaskID(taskID) || !cloudflared.ValidUUID(tunnelID) {
		return "", migrationRecord{}, errors.New("invalid migration recovery identity")
	}
	if err := m.ensureMigrationStageCapacity(); err != nil {
		return "", migrationRecord{}, err
	}
	stage := migrationStage(taskID)
	if _, err := m.store.Mkdir(stage); err != nil {
		return "", migrationRecord{}, err
	}
	record := migrationRecord{Schema: 2, DataDir: m.store.Dir, TaskID: taskID, TunnelID: tunnelID, Phase: "prepared", StartedAt: time.Now().UTC()}
	for i, path := range migrationPaths(tunnelID) {
		entry := migrationFile{Path: path}
		info, err := os.Lstat(m.store.Path(path))
		if errors.Is(err, os.ErrNotExist) {
			record.Files = append(record.Files, entry)
			continue
		}
		if err != nil {
			_ = m.store.RemoveTree(stage)
			return "", migrationRecord{}, err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > migrationFileLimit(path) || info.Mode().Perm()&0077 != 0 {
			_ = m.store.RemoveTree(stage)
			return "", migrationRecord{}, errors.New("migration target is not a private regular file")
		}
		data, err := m.store.Read(path, migrationFileLimit(path))
		if err != nil {
			_ = m.store.RemoveTree(stage)
			return "", migrationRecord{}, err
		}
		backup := fmt.Sprintf("backup-%d", i)
		if err := m.store.Write(filepath.Join(stage, backup), data); err != nil {
			_ = m.store.RemoveTree(stage)
			return "", migrationRecord{}, err
		}
		digest := sha256.Sum256(data)
		entry.Exists, entry.Mode, entry.Backup, entry.SHA256 = true, info.Mode().Perm(), backup, hex.EncodeToString(digest[:])
		record.Files = append(record.Files, entry)
	}
	if err := m.store.WriteJSON(filepath.Join(stage, "record.json"), record); err != nil {
		_ = m.store.RemoveTree(stage)
		return "", migrationRecord{}, err
	}
	return stage, record, nil
}

func (m *Manager) ensureMigrationStageCapacity() error {
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), migrationStagePrefix) && validTaskID(strings.TrimPrefix(entry.Name(), migrationStagePrefix)) {
			count++
		}
	}
	if count >= createStageLimit {
		return errors.New("migration recovery storage is full; inspect pending tunnel migration tasks")
	}
	return nil
}

func (m *Manager) readMigrationRecord(stage, taskID string) (migrationRecord, error) {
	var record migrationRecord
	if !validTaskID(taskID) {
		return record, errors.New("invalid migration task identity")
	}
	data, err := m.store.Read(filepath.Join(stage, "record.json"), 64<<10)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, err
	}
	var want []string
	switch record.Schema {
	case 1:
		want = migrationPathsV1(record.TunnelID)
	case 2:
		want = migrationPaths(record.TunnelID)
	default:
		return record, errors.New("invalid migration recovery record identity")
	}
	if record.DataDir != m.store.Dir || record.TaskID != taskID || !cloudflared.ValidUUID(record.TunnelID) || record.StartedAt.IsZero() || len(record.Files) != len(want) {
		return record, errors.New("invalid migration recovery record identity")
	}
	switch record.Phase {
	case "prepared", "importing_certificate", "checking_account", "importing_tunnel", "completed", "restoring", "rolled_back":
	default:
		return record, errors.New("invalid migration recovery phase")
	}
	for i, file := range record.Files {
		if file.Path != want[i] {
			return record, errors.New("migration recovery file list does not match its tunnel identity")
		}
		if !file.Exists {
			if file.Mode != 0 || file.Backup != "" || file.SHA256 != "" {
				return record, errors.New("invalid absent migration backup")
			}
			continue
		}
		if file.Mode != file.Mode.Perm() || file.Mode.Perm()&0077 != 0 || file.Backup != fmt.Sprintf("backup-%d", i) || len(file.SHA256) != 64 {
			return record, errors.New("invalid migration backup metadata")
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return record, errors.New("invalid migration backup digest")
		}
	}
	if record.Phase == "completed" {
		if len(record.Committed) != len(want) {
			return record, errors.New("incomplete migration commit identity")
		}
		for _, path := range want {
			digest, ok := record.Committed[path]
			if !ok || digest != "" && len(digest) != 64 {
				return record, errors.New("invalid migration commit digest")
			}
			if digest != "" {
				if _, err := hex.DecodeString(digest); err != nil {
					return record, errors.New("invalid migration commit digest")
				}
			}
		}
	}
	return record, nil
}

func (m *Manager) completeMigration(stage string, record *migrationRecord) error {
	record.Committed = make(map[string]string, len(record.Files))
	for _, file := range record.Files {
		data, err := m.store.Read(file.Path, migrationFileLimit(file.Path))
		if errors.Is(err, os.ErrNotExist) {
			record.Committed[file.Path] = ""
			continue
		}
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		record.Committed[file.Path] = hex.EncodeToString(digest[:])
	}
	return m.setMigrationPhase(stage, record, "completed")
}

func (m *Manager) setMigrationPhase(stage string, record *migrationRecord, phase string) error {
	record.Phase = phase
	return m.store.WriteJSON(filepath.Join(stage, "record.json"), *record)
}

func (m *Manager) restoreMigration(stage string, record *migrationRecord) error {
	backups := make([][]byte, len(record.Files))
	for i, file := range record.Files {
		if !file.Exists {
			continue
		}
		data, err := m.store.Read(filepath.Join(stage, file.Backup), migrationFileLimit(file.Path))
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != file.SHA256 {
			return errors.New("migration backup digest mismatch")
		}
		backups[i] = data
	}
	if err := m.setMigrationPhase(stage, record, "restoring"); err != nil {
		return err
	}
	var restoreErrs []error
	for i, file := range record.Files {
		if !file.Exists {
			if err := m.store.Remove(file.Path); err != nil {
				restoreErrs = append(restoreErrs, err)
			}
			if err := store.SyncDirectory(filepath.Dir(m.store.Path(file.Path))); err != nil && !errors.Is(err, os.ErrNotExist) {
				restoreErrs = append(restoreErrs, err)
			}
			continue
		}
		if err := m.store.Write(file.Path, backups[i]); err != nil {
			restoreErrs = append(restoreErrs, err)
			continue
		}
		if err := os.Chmod(m.store.Path(file.Path), file.Mode.Perm()); err != nil {
			restoreErrs = append(restoreErrs, err)
		}
	}
	if m.accounts != nil {
		if err := m.accounts.Reload(); err != nil {
			restoreErrs = append(restoreErrs, err)
		}
	} else if err := m.account.ReloadSnapshot(); err != nil {
		restoreErrs = append(restoreErrs, err)
	}
	if err := errors.Join(restoreErrs...); err != nil {
		return err
	}
	return m.setMigrationPhase(stage, record, "rolled_back")
}

func (m *Manager) RecoverMigrations(ctx context.Context, tm *tasks.Manager) (bool, error) {
	root, err := m.store.Mkdir("tmp")
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, entry := range entries {
		taskID := strings.TrimPrefix(entry.Name(), migrationStagePrefix)
		if !entry.IsDir() || taskID == entry.Name() || !validTaskID(taskID) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		stage := filepath.Join("tmp", entry.Name())
		task, taskErr := tm.Get(taskID)
		if taskErr != nil && !errors.Is(taskErr, tasks.ErrNotFound) {
			return changed, taskErr
		}
		if taskErr == nil && (task.ID != taskID || task.Kind != "tunnel.migrate") {
			return changed, errors.New("migration recovery record does not match its task")
		}
		if taskErr == nil && (task.State == "succeeded" || (task.State == "failed" || task.State == "cancelled") && task.Result["rolledBack"] == true) {
			if err := m.store.RemoveTree(stage); err != nil {
				return changed, err
			}
			continue
		}
		if taskErr == nil && (task.State == "running" || task.State == "queued" || task.State == "waiting_user" || task.State == "cancelling") {
			return changed, errors.New("migration task is still running")
		}
		if errors.Is(taskErr, tasks.ErrNotFound) || task.State == "failed" || task.State == "cancelled" {
			if _, err := os.Stat(m.store.Path(filepath.Join(stage, "record.json"))); errors.Is(err, os.ErrNotExist) {
				if err := m.store.RemoveTree(stage); err != nil {
					return changed, err
				}
				continue
			}
		}
		record, recordErr := m.readMigrationRecord(stage, taskID)
		if recordErr != nil {
			return changed, fmt.Errorf("read tunnel migration recovery record: %w", recordErr)
		}
		if taskErr == nil && task.TargetID != record.TunnelID {
			return changed, errors.New("migration recovery tunnel does not match its task target")
		}
		if taskErr == nil && task.State == "partial" && task.Phase == "cleanup_pending" && task.Result["cleanupPending"] == true && record.Phase == "completed" {
			result := task.Result
			delete(result, "cleanupPending")
			if err := tm.RecordMigrationRecovery(taskID, "succeeded", result, ""); err != nil {
				return changed, err
			}
			changed = true
			if err := m.store.RemoveTree(stage); err != nil {
				return changed, err
			}
			continue
		}
		if taskErr == nil && task.State != "interrupted" && task.State != "partial" && task.State != "failed" && task.State != "cancelled" {
			return changed, errors.New("migration task is not awaiting recovery")
		}
		if record.Phase == "completed" {
			if err := m.validateCompletedMigration(record); err != nil {
				return changed, err
			}
			if taskErr == nil {
				if err := tm.RecordMigrationRecovery(taskID, "succeeded", map[string]any{"recoveredAfterInterruption": true, "id": record.TunnelID, "adopted": true}, ""); err != nil {
					return changed, err
				}
			}
			if err := m.store.RemoveTree(stage); err != nil {
				return changed, err
			}
			changed = true
			continue
		}
		if err := m.restoreMigration(stage, &record); err != nil {
			return changed, fmt.Errorf("restore interrupted tunnel migration: %w", err)
		}
		if taskErr == nil {
			result := map[string]any{"recoveredAfterInterruption": true, "rolledBack": true, "id": record.TunnelID}
			if err := tm.RecordMigrationRecovery(taskID, "failed", result, "interrupted migration was rolled back; review the original tunnel and authorization state"); err != nil {
				return changed, err
			}
		}
		if err := m.store.RemoveTree(stage); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func (m *Manager) validateCompletedMigration(record migrationRecord) error {
	for _, file := range record.Files {
		data, err := m.store.Read(file.Path, migrationFileLimit(file.Path))
		if errors.Is(err, os.ErrNotExist) && record.Committed[file.Path] == "" {
			continue
		}
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != record.Committed[file.Path] {
			return errors.New("migration committed files changed before recovery acknowledgement")
		}
	}
	state, err := readState(m.store, record.TunnelID)
	if err != nil {
		return err
	}
	if state.Ownership != "managed" || state.AutoStart || state.RuntimeState != "stopped" || m.localConfigState(state) != "valid" {
		return errors.New("completed migration does not match the local tunnel state")
	}
	return nil
}
