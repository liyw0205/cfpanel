package panelupdate

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

func bootstrapFixture(t *testing.T, oldInstalled bool) (*store.Store, Plan, State) {
	t.Helper()
	dir, _, _, old, _, plan, state := rollbackFixture(t, "restarting", oldInstalled)
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.WriteJSON("config.json", config.Default()); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("control.key", []byte("original control")); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("auth.json", []byte("original auth")); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON("updates/cfpanel/runtime.json", map[string]any{"schema": 1, "dataDir": dir, "updateId": plan.ID, "running": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("updates/cfpanel/"+plan.ID+"/helper", old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plan.Helper, 0700); err != nil {
		t.Fatal(err)
	}
	plan.Schema = 2
	plan.Critical, err = persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePlan(s, plan); err != nil {
		t.Fatal(err)
	}
	return s, plan, state
}

func TestStartupRecoversOldDataBeforeConfigurationDecode(t *testing.T) {
	s, plan, state := bootstrapFixture(t, true)
	state.Phase = "rollback"
	if err := s.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte("broken new schema")); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(s); err == nil {
		t.Fatal("fixture config was not broken")
	}
	launches := 0
	err := recoverBeforeOpen(s, plan.Executable, "v0.1.0", plan.Target, func(string, string, string) error { launches++; return nil })
	if err != nil {
		t.Fatalf("old data recovery failed: %v", err)
	}
	if launches != 0 {
		t.Fatal("already-restored binary launched another helper")
	}
	if _, err := config.Load(s); err != nil {
		t.Fatalf("configuration still cannot be decoded: %v", err)
	}
	if err := s.ReadJSON(statePath, &state); err != nil || state.Phase != "rolled_back" {
		t.Fatalf("rollback completion not durable: %+v %v", state, err)
	}
}

func TestBrokenNewStartupSchedulesHelperWithoutConfiguration(t *testing.T) {
	s, plan, state := bootstrapFixture(t, false)
	if err := s.Write("config.json", []byte("not valid JSON")); err != nil {
		t.Fatal(err)
	}
	launches := 0
	err := recoverBeforeOpen(s, plan.Executable, plan.Version, plan.Target, func(executable, dir, id string) error {
		launches++
		if executable != plan.Helper || dir != s.Dir || id != plan.ID {
			t.Errorf("wrong helper identity: %s %s %s", executable, dir, id)
		}
		return nil
	})
	if !errors.Is(err, ErrRollbackScheduled) || launches != 1 {
		t.Fatalf("rollback not scheduled: launches=%d err=%v", launches, err)
	}
	if err := s.ReadJSON(statePath, &state); err != nil || state.Phase != "rollback" {
		t.Fatalf("rollback intent missing: %+v %v", state, err)
	}
	if got, _ := s.Read("config.json", 100); string(got) != "not valid JSON" {
		t.Fatal("live data restored before startup released its lock")
	}
}

func TestStartupRollbackRejectsUnverifiedInputs(t *testing.T) {
	for _, fault := range []string{"helper", "backup", "binary", "version", "path", "data"} {
		t.Run(fault, func(t *testing.T) {
			s, plan, state := bootstrapFixture(t, false)
			state.Phase = "rollback"
			if err := s.WriteJSON(statePath, state); err != nil {
				t.Fatal(err)
			}
			if err := s.Write("config.json", []byte("broken")); err != nil {
				t.Fatal(err)
			}
			executable, version := plan.Executable, plan.Version
			switch fault {
			case "helper":
				if err := s.Write("updates/cfpanel/"+plan.ID+"/helper", []byte("wrong helper")); err != nil {
					t.Fatal(err)
				}
			case "backup":
				if err := os.Remove(plan.Executable + ".previous-" + plan.ID); err != nil {
					t.Fatal(err)
				}
			case "binary":
				if err := os.WriteFile(plan.Executable, []byte("unknown executable"), 0700); err != nil {
					t.Fatal(err)
				}
			case "version":
				version = "v99.0.0"
			case "path":
				executable += ".other"
			case "data":
				for index, file := range plan.DataBackup.Files {
					if file.Existed {
						if err := s.Remove(dataBackupPath(plan.ID, index)); err != nil {
							t.Fatal(err)
						}
						break
					}
				}
			}
			launches := 0
			if err := recoverBeforeOpen(s, executable, version, plan.Target, func(string, string, string) error { launches++; return nil }); err == nil {
				t.Fatal("unverified rollback accepted")
			}
			if launches != 0 {
				t.Fatal("unverified helper launched")
			}
			if got, _ := s.Read("config.json", 100); string(got) != "broken" {
				t.Fatal("unverified recovery changed data")
			}
		})
	}
}

func TestFailedModuleStartupRecordsRecoverableRollback(t *testing.T) {
	s, plan, state := bootstrapFixture(t, false)
	launches := 0
	err := failedStartup(s, plan.Executable, plan.Version, plan.Target, func(string, string, string) error { launches++; return errors.New("launch failed") }, errors.New("auth schema failed"))
	if err == nil || launches != 1 {
		t.Fatalf("failed startup did not attempt rollback: %d %v", launches, err)
	}
	if err := s.ReadJSON(statePath, &state); err != nil || state.Phase != "rollback" {
		t.Fatalf("failed helper launch lost recovery intent: %+v %v", state, err)
	}
	err = recoverBeforeOpen(s, plan.Executable, plan.Version, plan.Target, func(string, string, string) error { launches++; return nil })
	if !errors.Is(err, ErrRollbackScheduled) || launches != 2 {
		t.Fatalf("failed launch was not retryable: %d %v", launches, err)
	}
}

func TestCompletedRollbackDoesNotReplaySnapshotOrOverrideUserEdits(t *testing.T) {
	s, plan, state := bootstrapFixture(t, true)
	state.Phase = "rolled_back"
	if err := s.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("updates/cfpanel/runtime.json"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte("later user edit")); err != nil {
		t.Fatal(err)
	}
	if err := recoverBeforeOpen(s, plan.Executable, "v0.1.0", plan.Target, nil); err != nil {
		t.Fatalf("completed rollback replayed: %v", err)
	}
	m := &Manager{store: s, state: state, executable: plan.Executable, current: "v0.1.0"}
	if id, snapshots, pending, err := m.PendingRuntime(); err != nil || pending || id != "" || len(snapshots) != 0 {
		t.Fatalf("completed rollback replayed runtime: %q %v %v", id, pending, err)
	}
	if got, _ := s.Read("config.json", 100); string(got) != "later user edit" {
		t.Fatal("completed rollback overwrote later user edits")
	}
}

func TestInterruptedDownloadWithoutPlanDoesNotBlockOrdinaryStartup(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.WriteJSON(statePath, State{ID: strings.Repeat("a", 24), Phase: "interrupted"}); err != nil {
		t.Fatal(err)
	}
	if err := recoverBeforeOpen(s, "/unused", "v0.1.0", "linux-arm64", nil); err != nil {
		t.Fatalf("incomplete download blocked startup: %v", err)
	}
	m, err := Open(s, "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Busy() {
		t.Fatal("incomplete download locked dashboard actions")
	}
}

func TestInterruptedReplacementKeepsDashboardWritesBlocked(t *testing.T) {
	s, _, state := bootstrapFixture(t, false)
	state.Phase = "interrupted"
	if err := s.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if !m.Busy() {
		t.Fatal("interrupted replacement unlocked writes before recovery committed")
	}
}
