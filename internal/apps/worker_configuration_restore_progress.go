package apps

import (
	"encoding/json"
	"reflect"
	"time"
)

// The executor must complete its full preflight read before this durable intent.
// An unknown stage cannot be submitted again, including after a process restart.
func (m *Manager) beginWorkerConfigurationRestoreStep(record *Record, credential Credential, taskID string) error {
	if !taskIDPattern.MatchString(taskID) {
		return ErrInput
	}
	return m.saveWorkerConfigurationRestoreProgress(record, credential, func(state *WorkerConfigurationRestoreState, document workerConfigurationRestoreDocument) error {
		if err := state.beginStep(document); err != nil {
			return err
		}
		state.TaskID = taskID
		return nil
	})
}

// Only the complete read-only verifier supplies this digest. Persistence alone
// does not prove that unrelated code, configuration or routing stayed unchanged.
func (m *Manager) verifyWorkerConfigurationRestoreStep(record *Record, credential Credential, digest string) error {
	if !ValidFingerprint(digest) {
		return ErrInput
	}
	return m.saveWorkerConfigurationRestoreProgress(record, credential, func(state *WorkerConfigurationRestoreState, document workerConfigurationRestoreDocument) error {
		return state.verifyStep(document, digest)
	})
}

func (m *Manager) saveWorkerConfigurationRestoreProgress(record *Record, credential Credential, advance func(*WorkerConfigurationRestoreState, workerConfigurationRestoreDocument) error) error {
	if record == nil || record.Provider != "workers" || record.ConfigurationRestore == nil {
		return ErrRecord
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
		if profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) || latest == nil || latest.AccountID != record.AccountID || latest.Revision != record.Revision {
			return ErrRevision
		}
		if !reflect.DeepEqual(latest.ConfigurationRestore, record.ConfigurationRestore) {
			return ErrWorkerConfigurationRestorePending
		}
		// A nested code update must finish its own verification before advancing
		// the combination cursor. No unrelated Record fields are copied from input.
		if latest.Status != "ready" || latest.DomainIntent != nil || latest.AccessIntent != nil || latest.CronIntent != nil || latest.DeleteIntent != nil || rollbackPending(latest) {
			return ErrWorkerPending
		}
		document, err := readWorkerConfigurationRestoreDocument(m.Store, *latest)
		if err != nil {
			return err
		}
		if err := validateWorkerConfigurationRestoreSnapshots(m.Store, *latest, document); err != nil {
			return err
		}
		state := *latest.ConfigurationRestore
		if err := advance(&state, document); err != nil {
			return err
		}
		if err := state.checkDocument(document); err != nil {
			return err
		}
		if m.BeforeWorkerConfigurationRestore != nil {
			if err := m.BeforeWorkerConfigurationRestore(); err != nil {
				return err
			}
		}
		next := *latest
		next.ConfigurationRestore = &state
		next.Revision++
		next.UpdatedAt = time.Now().UTC()
		raw, err := json.Marshal(next)
		if err != nil {
			return ErrRecord
		}
		if _, err := ParseRecord(RecordPath(next.ProfileID, next.Provider, next.Name), raw); err != nil {
			return err
		}
		if err := m.Store.WriteJSON(RecordPath(next.ProfileID, next.Provider, next.Name), next); err != nil {
			return err
		}
		*record = next
		delete(m.cache, record.ProfileID+":workers")
		return nil
	})
}
