package apps

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestWorkerConfigurationRestoreProgressPersistsWithoutChangingPlan(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	planPath := workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)
	planBefore, err := m.Store.Read(planPath, maxWorkerConfigurationRestorePlanSize)
	if err != nil {
		t.Fatal(err)
	}
	taskID := strings.Repeat("4", 24)
	if err := m.beginWorkerConfigurationRestoreStep(record, credential, taskID); err != nil || record.Revision != 3 || record.ConfigurationRestore.Status != "unknown" || record.ConfigurationRestore.TaskID != taskID {
		t.Fatal("stage not persisted before write", err, record)
	}
	restarted := New(m.Store, m.Accounts)
	record, err = restarted.record(record.ProfileID, record.Name)
	if err != nil || record.ConfigurationRestore.Status != "unknown" {
		t.Fatal("restart lost unknown stage", err)
	}
	before, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if !errors.Is(restarted.beginWorkerConfigurationRestoreStep(record, credential, taskID), ErrWorkerConfigurationRestorePending) {
		t.Fatal("unknown stage could be resubmitted")
	}
	if !errors.Is(restarted.verifyWorkerConfigurationRestoreStep(record, credential, document.Steps[0].BeforeDigest), ErrWorkerConfigurationRestorePending) {
		t.Fatal("unchanged stage treated as successful")
	}
	after, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if string(before) != string(after) || record.Revision != 3 {
		t.Fatal("rejected transitions changed persistent cursor")
	}
	if err := restarted.verifyWorkerConfigurationRestoreStep(record, credential, document.Steps[0].TargetDigest); err != nil || record.Revision != 4 || record.ConfigurationRestore.Status != "verified" || record.ConfigurationRestore.Cursor != 1 {
		t.Fatal("target proof not persisted", err, record)
	}
	if !errors.Is(restarted.verifyWorkerConfigurationRestoreStep(record, credential, document.Steps[0].TargetDigest), ErrWorkerConfigurationRestorePending) {
		t.Fatal("completed stage verified twice")
	}
	planAfter, err := m.Store.Read(planPath, maxWorkerConfigurationRestorePlanSize)
	if err != nil || string(planBefore) != string(planAfter) {
		t.Fatal("stage persistence rewrote immutable plan", err)
	}
	loaded, err := restarted.record(record.ProfileID, record.Name)
	if err != nil || !reflect.DeepEqual(loaded, record) {
		t.Fatal("terminal cursor lost on reload", err)
	}
}

func TestWorkerConfigurationRestoreProgressRequiresEachStage(t *testing.T) {
	m, credential, record, baseline := configurationHistoryFixture(t, true)
	target := baseline
	target.Crons.Items = []cloudflareapi.WorkerCron{}
	target.Crons.Fingerprint = cloudflareapi.WorkerCronsFingerprint(record.AccountID, record.Name, []string{})
	target.Routing.Dev.Enabled = !target.Routing.Dev.Enabled
	refreshRestoreRoutingFixture(record.AccountID, &target)
	targetID, baselineID := strings.Repeat("1", 24), strings.Repeat("3", 24)
	if _, err := m.saveWorkerConfigurationSnapshot(record, credential, target, targetID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.saveWorkerConfigurationSnapshot(record, credential, baseline, baselineID); err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory(record.ProfileID, record.Name, targetID)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepareWorkerConfigurationRestore(detail, baseline, record.Revision, cloudflareapi.WorkerSnapshotReferences{})
	if err != nil || len(plan.Steps) != 2 {
		t.Fatal("invalid two-stage fixture", err, plan)
	}
	document := workerConfigurationRestoreDocument{Schema: 1, ID: strings.Repeat("2", 24), ProfileID: record.ProfileID, AccountID: record.AccountID, Name: record.Name, SnapshotID: targetID, BaselineSnapshotID: baselineID, WorkerTag: baseline.Worker.Tag, InitialRevision: record.Revision, InitialFingerprint: workerConfigurationStateDigest(baseline), Steps: plan.Steps}
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	for i, step := range document.Steps {
		if !errors.Is(m.verifyWorkerConfigurationRestoreStep(record, credential, step.TargetDigest), ErrWorkerConfigurationRestorePending) {
			t.Fatal("verification skipped the durable write intent")
		}
		if err := m.beginWorkerConfigurationRestoreStep(record, credential, fmt.Sprintf("%024x", i+4)); err != nil {
			t.Fatal(err)
		}
		if i == 0 && !errors.Is(m.verifyWorkerConfigurationRestoreStep(record, credential, document.Steps[1].TargetDigest), ErrWorkerConfigurationRestorePending) {
			t.Fatal("verification skipped ahead to a later stage")
		}
		if err := m.verifyWorkerConfigurationRestoreStep(record, credential, step.TargetDigest); err != nil || record.ConfigurationRestore.Cursor != i+1 {
			t.Fatal("stage did not advance exactly once", err)
		}
	}
	if record.ConfigurationRestore.Status != "verified" || record.Revision != 6 {
		t.Fatal("multi-stage restore falsely completed or lost revisions", record)
	}
}

func TestWorkerConfigurationRestoreProgressCannotPublishUnrelatedChanges(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	fingerprint := record.Fingerprint
	createdAt := record.CreatedAt
	m.cache[record.ProfileID+":workers"] = Snapshot{}
	record.Fingerprint, record.Ownership = strings.Repeat("9", 64), "created"
	record.CreatedAt = record.CreatedAt.AddDate(1, 0, 0)
	if err := m.beginWorkerConfigurationRestoreStep(record, credential, strings.Repeat("4", 24)); err != nil {
		t.Fatal(err)
	}
	if record.Fingerprint != fingerprint || record.Ownership != "adopted" || !record.CreatedAt.Equal(createdAt) {
		t.Fatal("cursor save published unrelated caller fields", record)
	}
	if _, exists := m.cache[record.ProfileID+":workers"]; exists {
		t.Fatal("stage progress left stale application cache")
	}
}

func TestWorkerConfigurationRestoreProgressWaitsForNestedUpdate(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	if err := m.beginWorkerConfigurationRestoreStep(record, credential, strings.Repeat("4", 24)); err != nil {
		t.Fatal(err)
	}
	_, _, updating := versionUpdateRecordFixture(t)
	record.Status, record.TaskID, record.Update = "unknown", record.ConfigurationRestore.TaskID, updating.Update
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		t.Fatal("could not persist valid nested update fixture", err)
	}
	before, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if !errors.Is(m.verifyWorkerConfigurationRestoreStep(record, credential, document.Steps[0].TargetDigest), ErrWorkerPending) {
		t.Fatal("combination cursor advanced before nested update was resolved")
	}
	after, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if string(before) != string(after) || record.ConfigurationRestore.Status != "unknown" {
		t.Fatal("unresolved nested update lost its recovery cursor")
	}
}

func TestWorkerConfigurationRestoreCannotBeIntroducedByOrdinarySave(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	state, err := newWorkerConfigurationRestoreState(document, document.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	record.Schema, record.ConfigurationRestore = 29, &state
	if !errors.Is(m.saveWorkerOutcome(record, credential), ErrWorkerConfigurationRestorePending) {
		t.Fatal("ordinary save published a cursor without its immutable dependencies")
	}
	after, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if string(before) != string(after) || record.Revision != 1 {
		t.Fatal("ordinary save bypassed dedicated recovery preparation")
	}
}

func TestWorkerConfigurationRestoreProgressRejectsUnsafeSaves(t *testing.T) {
	for _, verifying := range []bool{false, true} {
		for _, mode := range []string{"hook", "token", "account", "profile", "provider", "revision", "cursor", "missing-plan", "missing-target", "missing-baseline", "tampered-plan", "invalid-input"} {
			t.Run(fmt.Sprintf("verify=%t/%s", verifying, mode), func(t *testing.T) {
				m, credential, record, document := preparedRestoreFixture(t)
				if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
					t.Fatal(err)
				}
				taskID, digest := strings.Repeat("4", 24), document.Steps[0].TargetDigest
				if verifying {
					if err := m.beginWorkerConfigurationRestoreStep(record, credential, taskID); err != nil {
						t.Fatal(err)
					}
				}
				path := RecordPath(record.ProfileID, record.Provider, record.Name)
				before, _ := m.Store.Read(path, 64<<10)
				switch mode {
				case "hook":
					m.BeforeWorkerConfigurationRestore = func() error { return ErrRecord }
				case "token":
					credential.Token = "changed-fixture-token"
				case "account":
					record.AccountID = strings.Repeat("d", 32)
				case "profile":
					record.ProfileID = strings.Repeat("d", 32)
				case "provider":
					record.Provider = "pages"
				case "revision":
					record.Revision++
				case "cursor":
					state := *record.ConfigurationRestore
					state.TaskID = strings.Repeat("5", 24)
					record.ConfigurationRestore = &state
				case "missing-plan":
					if err := m.Store.Remove(workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)); err != nil {
						t.Fatal(err)
					}
				case "missing-target", "missing-baseline":
					id := document.SnapshotID
					if mode == "missing-baseline" {
						id = document.BaselineSnapshotID
					}
					if err := m.Store.Remove(workerHistoryRoot(record.AccountID, record.Name) + "/" + id + ".json"); err != nil {
						t.Fatal(err)
					}
				case "tampered-plan":
					document.Steps[0].TargetDigest = strings.Repeat("9", 64)
					if err := m.Store.WriteJSON(workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID), document); err != nil {
						t.Fatal(err)
					}
				case "invalid-input":
					taskID, digest = "invalid", "invalid"
				}
				candidate := *record
				var err error
				if verifying {
					err = m.verifyWorkerConfigurationRestoreStep(record, credential, digest)
				} else {
					err = m.beginWorkerConfigurationRestoreStep(record, credential, taskID)
				}
				if err == nil || !reflect.DeepEqual(record, &candidate) {
					t.Fatal("unsafe progress changed in-memory state", err)
				}
				after, _ := m.Store.Read(path, 64<<10)
				if string(before) != string(after) {
					t.Fatal("unsafe progress changed persistent state")
				}
			})
		}
	}
}

func TestWorkerConfigurationRestoreBaselinePreservesOldestTarget(t *testing.T) {
	m, credential, record, baseline := configurationHistoryFixture(t, true)
	targetID := fmt.Sprintf("%024x", 1)
	for i := 1; i <= WorkerHistoryLimit; i++ {
		if _, err := m.saveWorkerConfigurationSnapshot(record, credential, baseline, fmt.Sprintf("%024x", i)); err != nil {
			t.Fatal(err)
		}
	}
	baselineID := strings.Repeat("3", 24)
	if _, err := m.saveWorkerConfigurationSnapshot(record, credential, baseline, baselineID, targetID); err != nil {
		t.Fatal("restore baseline could not protect target before publishing cursor", err)
	}
	index, err := readWorkerHistoryIndex(m.Store, workerHistoryRoot(record.AccountID, record.Name))
	if err != nil || len(index.Items) != WorkerHistoryLimit || !slices.ContainsFunc(index.Items, func(item WorkerHistoryEntry) bool { return item.ID == targetID }) || !slices.ContainsFunc(index.Items, func(item WorkerHistoryEntry) bool { return item.ID == baselineID }) {
		t.Fatal("target lost or history limit relaxed", err, index)
	}
	if _, err := m.ReadWorkerHistory(record.ProfileID, record.Name, targetID); err != nil {
		t.Fatal("protected target payload removed", err)
	}
}

func TestWorkerConfigurationRestoreBaselineRejectsMissingTargetBeforeWrite(t *testing.T) {
	for _, pins := range [][]string{{"invalid"}, {strings.Repeat("1", 24)}, {strings.Repeat("1", 24), strings.Repeat("2", 24)}} {
		t.Run(strings.Join(pins, ","), func(t *testing.T) {
			m, credential, record, baseline := configurationHistoryFixture(t, true)
			id := strings.Repeat("3", 24)
			if _, err := m.saveWorkerConfigurationSnapshot(record, credential, baseline, id, pins...); err == nil {
				t.Fatal("invalid preservation request accepted")
			}
			if _, err := m.Store.Stat(workerHistoryRoot(record.AccountID, record.Name) + "/" + id + ".json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("rejected baseline wrote payload", err)
			}
		})
	}
}
