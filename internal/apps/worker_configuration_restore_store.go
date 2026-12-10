package apps

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func WorkerConfigurationRestorePending(record *Record) bool {
	return record != nil && record.ConfigurationRestore != nil && (record.ConfigurationRestore.Status == "prepared" || record.ConfigurationRestore.Status == "unknown")
}

func IsWorkerConfigurationRestorePlanPath(name string) bool {
	parts := strings.Split(name, "/")
	if len(parts) != 3 || parts[0] != "applications" || !recordIDPattern.MatchString(parts[1]) {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(parts[2], "configuration-restore-"), ".json")
	return taskIDPattern.MatchString(id) && parts[2] == "configuration-restore-"+id+".json"
}

func readWorkerConfigurationRestoreDocument(s *store.Store, record Record) (workerConfigurationRestoreDocument, error) {
	if record.Provider != "workers" || record.Schema < 29 || record.ConfigurationRestore == nil {
		return workerConfigurationRestoreDocument{}, ErrRecord
	}
	name := workerConfigurationRestorePlanPath(record.ProfileID, record.Name, record.ConfigurationRestore.PlanID)
	raw, err := s.Read(name, maxWorkerConfigurationRestorePlanSize)
	if err != nil {
		return workerConfigurationRestoreDocument{}, ErrRecord
	}
	document, err := parseWorkerConfigurationRestoreDocument(name, raw)
	if err != nil || document.AccountID != record.AccountID || record.Revision <= document.InitialRevision || record.ConfigurationRestore.checkDocument(document) != nil {
		return workerConfigurationRestoreDocument{}, ErrRecord
	}
	return document, nil
}

// All dependencies must exist and validate before publishing a cursor or updating
// the panel. Limits are per file; large plans must not relax unrelated file limits.
func WorkerConfigurationRestoreFiles(s *store.Store, record Record) (map[string]int64, error) {
	files := map[string]int64{}
	if record.ConfigurationRestore == nil {
		return files, nil
	}
	document, err := readWorkerConfigurationRestoreDocument(s, record)
	if err != nil {
		return nil, err
	}
	if err := validateWorkerConfigurationRestoreSnapshots(s, record, document); err != nil {
		return nil, err
	}
	files[workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)] = maxWorkerConfigurationRestorePlanSize
	root := workerHistoryRoot(record.AccountID, record.Name)
	files[root+"/index.json"] = 64 << 10
	files[root+"/"+document.SnapshotID+".json"] = maxWorkerSnapshotSize
	files[root+"/"+document.BaselineSnapshotID+".json"] = maxWorkerSnapshotSize
	return files, nil
}

func validateWorkerConfigurationRestoreSnapshots(s *store.Store, record Record, document workerConfigurationRestoreDocument) error {
	target, err := readWorkerHistory(s, record.AccountID, record.Name, document.SnapshotID)
	if err != nil {
		return ErrWorkerHistory
	}
	baseline, err := readWorkerHistory(s, record.AccountID, record.Name, document.BaselineSnapshotID)
	if err != nil || target.Configuration == nil || baseline.Configuration == nil || target.Configuration.Routing.Tag != document.WorkerTag || baseline.Configuration.Routing.Tag != document.WorkerTag || target.ScriptType != baseline.ScriptType {
		return ErrWorkerHistory
	}
	c := baseline.Configuration
	digest := configurationRestoreDigest([]any{c.WorkerFingerprint, c.ContentFingerprint, baseline.Entry.BundleSHA256, baseline.Entry.SettingsSHA256, c.Routing.SourceFingerprint, c.Crons.SourceFingerprint, c.Crons.Editable})
	if digest != document.InitialFingerprint {
		return ErrWorkerHistory
	}
	return nil
}

func (m *Manager) savePreparedWorkerConfigurationRestore(record *Record, credential Credential, document workerConfigurationRestoreDocument) error {
	if record == nil || !validWorkerConfigurationRestoreDocument(document) || document.ProfileID != record.ProfileID || document.AccountID != record.AccountID || document.Name != record.Name || document.InitialRevision != record.Revision {
		return ErrRecord
	}
	state, err := newWorkerConfigurationRestoreState(document, document.ID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(record.ProfileID, func() error {
		profile, current, _, _, err := m.resolve(record.ProfileID)
		if err != nil {
			return err
		}
		latest, err := m.record(record.ProfileID, record.Name)
		if err != nil {
			return err
		}
		if profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) || latest == nil || latest.Revision != record.Revision {
			return ErrRevision
		}
		if WorkerConfigurationRestorePending(latest) {
			return ErrWorkerConfigurationRestorePending
		}
		if latest.Status != "ready" || latest.DomainIntent != nil || latest.AccessIntent != nil || latest.CronIntent != nil || latest.DeleteIntent != nil || rollbackPending(latest) {
			return ErrWorkerPending
		}
		if err := validateWorkerConfigurationRestoreSnapshots(m.Store, *latest, document); err != nil {
			return err
		}
		baseline, err := readWorkerHistory(m.Store, record.AccountID, record.Name, document.BaselineSnapshotID)
		if err != nil || baseline.Configuration == nil || baseline.Configuration.WorkerFingerprint != latest.Fingerprint {
			return ErrWorkerDrift
		}
		name := workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)
		if _, err := m.Store.Stat(name); !errors.Is(err, os.ErrNotExist) {
			return ErrRecord
		}
		if m.BeforeWorkerConfigurationRestore != nil {
			if err := m.BeforeWorkerConfigurationRestore(); err != nil {
				return err
			}
		}
		next := *latest
		next.Schema, next.ConfigurationRestore = max(next.Schema, 29), &state
		next.Revision++
		next.UpdatedAt = time.Now().UTC()
		raw, err := json.Marshal(next)
		if err != nil {
			return ErrRecord
		}
		if _, err := ParseRecord(RecordPath(next.ProfileID, next.Provider, next.Name), raw); err != nil {
			return err
		}
		plan, err := json.Marshal(document)
		if err != nil || len(plan) > maxWorkerConfigurationRestorePlanSize {
			return ErrRecord
		}
		if err := m.Store.Write(name, plan); err != nil {
			return err
		}
		if err := m.Store.WriteJSON(RecordPath(next.ProfileID, next.Provider, next.Name), next); err != nil {
			// An orphan plan is harmless; no cursor or cloud write was committed.
			return err
		}
		*record = next
		return nil
	})
}
