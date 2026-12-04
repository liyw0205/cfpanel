//go:build linux || android

package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func fixtureDigest(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func recoveryFixture(t *testing.T, phase string, restart bool) (*fixture, binarySwitchRecord, []byte, []byte) {
	t.Helper()
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	old, err := f.store.Read("bin/cloudflared", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	newBinary := append(append([]byte{}, old...), []byte("# new fixture binary\n")...)
	if err := f.store.Write("bin/cloudflared.previous", old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.store.Path("bin/cloudflared.previous"), 0700); err != nil {
		t.Fatal(err)
	}
	if phase != "prepared" && phase != "stopping" {
		if err := f.store.Write("bin/cloudflared", newBinary); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f.manager.binary.Binary(), 0700); err != nil {
			t.Fatal(err)
		}
	}
	state, err := readState(f.store, testID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := runningTunnel{ID: testID, Binary: f.manager.binary.Binary(), Configuration: f.manager.configYAML(testID, state.OriginURL, state.Protocol)}
	state.OriginURL, state.AutoStart, state.RestartRequired, state.Revision = "http://localhost:9090", true, true, 2
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", testID, "config.yml"), f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	second := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	state.ID, state.AutoStart = second, true
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", second, "credentials.json"), []byte(strings.ReplaceAll(string(credentialFixture()), testID, second))); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", second, "config.yml"), f.manager.configYAML(second, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	f.tasks.Close()
	id := "0123456789abcdef01234567"
	if err := f.store.WriteJSON("tasks/"+id+".json", tasks.Task{ID: id, Kind: "cloudflared.install", TargetID: "cloudflared", State: "running", StartedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	f.tasks, err = tasks.Open(f.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.tasks.Close)
	record := binarySwitchRecord{Schema: 1, DataDir: f.store.Dir, TaskID: id, Phase: phase, Running: []runningTunnel{snapshot}, RestartRunning: restart,
		Binary: cloudflared.BinarySwitchPlan{TaskID: id, HadBinary: true, OldDigest: fixtureDigest(old), NewDigest: fixtureDigest(newBinary), OldVersion: "2026.11.2", NewVersion: "2026.12.0"}}
	if phase == "recovering" || phase == "recovered" {
		record.RecoveryOutcome = "rollback"
	}
	if err := f.store.WriteJSON(switchJournal, record); err != nil {
		t.Fatal(err)
	}
	f.manager.binary.BeforeInstall = f.manager.CheckUpdateRecovery
	return f, record, old, newBinary
}

func TestRecoveryAcrossSwitchPhases(t *testing.T) {
	for _, phase := range []string{"prepared", "stopping", "switching", "restoring", "rolling_back", "failed", "recovering", "recovered", "completed"} {
		t.Run(phase, func(t *testing.T) {
			f, record, old, newBinary := recoveryFixture(t, phase, true)
			recovered, err := f.manager.Recover(context.Background(), f.tasks)
			if err != nil || !recovered {
				t.Fatalf("recovery failed: %v %v", recovered, err)
			}
			want, wantTask := old, "failed"
			if phase == "completed" {
				want, wantTask = newBinary, "succeeded"
			}
			data, err := f.store.Read("bin/cloudflared", 64<<10)
			if err != nil || string(data) != string(want) {
				t.Fatal("incorrect recovered binary", err)
			}
			item, _ := f.manager.Get(testID)
			if item.RuntimeState != "running" || !item.AutoStart || !item.RestartRequired || item.Revision != 2 || item.OriginURL != "http://localhost:9090" {
				t.Fatalf("lost original policy/pending edit: %+v", item)
			}
			runtimeConfig, err := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
			if err != nil || string(runtimeConfig) != string(record.Running[0].Configuration) {
				t.Fatal("recovery applied pending config")
			}
			other, _ := f.manager.Get("aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee")
			if other.RuntimeState != "stopped" || !other.AutoStart {
				t.Fatal("recovery started previously stopped autoStart tunnel")
			}
			task, _ := f.tasks.Get(record.TaskID)
			if task.State != wantTask || task.Result["recoveryRequired"] != false || task.Result["connectorHealth"] != "not_verified" {
				t.Fatalf("bad recovery task: %+v", task)
			}
		})
	}
}

func TestCommittedStopAndOrdinaryStartupAfterAcknowledgement(t *testing.T) {
	f, record, _, _ := recoveryFixture(t, "completed", false)
	if recovered, err := f.manager.Recover(context.Background(), f.tasks); err != nil || !recovered {
		t.Fatal(recovered, err)
	}
	if f.manager.HasRunning() {
		t.Fatal("committed stop intent was ignored")
	}
	task, _ := f.tasks.Get(record.TaskID)
	if task.State != "succeeded" || task.Result["localHealth"] != "intentionally_stopped" {
		t.Fatal("committed stop not recorded")
	}
	// The next ordinary startup must not replay an old update forever.
	if recovered, err := f.manager.Recover(context.Background(), f.tasks); err != nil || recovered {
		t.Fatal("acknowledged recovery repeated", recovered, err)
	}
	if _, err := f.store.Read(switchJournal, 1<<20); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("acknowledged journal not retired")
	}
	if err := f.manager.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	other, _ := f.manager.Get("aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee")
	if other.RuntimeState != "running" {
		t.Fatal("ordinary autoStart remains suppressed")
	}
}

func TestRecoveryRefusesUnsafeEvidence(t *testing.T) {
	for _, fault := range []string{"task", "data-dir", "phase", "snapshot-id", "configuration", "duplicate", "credentials", "target-digest", "backup-digest", "missing-backup", "symlink"} {
		t.Run(fault, func(t *testing.T) {
			f, record, _, newBinary := recoveryFixture(t, "switching", true)
			switch fault {
			case "task":
				record.TaskID = "aaaaaaaaaaaaaaaaaaaaaaaa"
				record.Binary.TaskID = record.TaskID
			case "data-dir":
				record.DataDir = filepath.Dir(f.store.Dir)
			case "phase":
				record.Phase = "unknown"
			case "snapshot-id":
				record.Running[0].ID = "../../invalid"
			case "configuration":
				record.Running[0].Configuration = []byte(`{"url":"http://localhost:80","credentials-file":"/tmp/foreign"}`)
			case "duplicate":
				record.Running = append(record.Running, record.Running[0])
			case "credentials":
				if err := f.store.Remove(filepath.Join("tunnels", testID, "credentials.json")); err != nil {
					t.Fatal(err)
				}
			case "target-digest":
				if err := f.store.Write("bin/cloudflared", []byte("unrecognized")); err != nil {
					t.Fatal(err)
				}
				newBinary = []byte("unrecognized")
			case "backup-digest":
				if err := f.store.Write("bin/cloudflared.previous", []byte("unrecognized backup")); err != nil {
					t.Fatal(err)
				}
			case "missing-backup":
				if err := f.store.Remove("bin/cloudflared.previous"); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := f.store.Remove("bin/cloudflared.previous"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(f.manager.binary.Binary(), f.store.Path("bin/cloudflared.previous")); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.store.WriteJSON(switchJournal, record); err != nil {
				t.Fatal(err)
			}
			if _, err := f.manager.Recover(context.Background(), f.tasks); err == nil {
				t.Fatal("unsafe recovery accepted")
			}
			if f.manager.HasRunning() {
				t.Fatal("unsafe recovery launched connector")
			}
			data, err := f.store.Read("bin/cloudflared", 64<<10)
			if err != nil || string(data) != string(newBinary) {
				t.Fatal("unsafe evidence overwritten")
			}
		})
	}
}

func TestRecoveryCanResumeAfterRuntimeRestoreFailure(t *testing.T) {
	f, record, old, _ := recoveryFixture(t, "restoring", true)
	path := filepath.Join("tunnels", testID, "runtime.yml")
	if _, err := f.store.Mkdir(path); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Recover(context.Background(), f.tasks); err == nil {
		t.Fatal("restore unexpectedly succeeded")
	}
	saved, err := f.manager.readSwitch()
	if err != nil || saved.Phase != "recovering" || saved.RecoveryOutcome != "rollback" {
		t.Fatal("recovery intent lost", err)
	}
	task, _ := f.tasks.Get(record.TaskID)
	if task.State != "partial" || task.Result["recoveryRequired"] != true {
		t.Fatal("partial recovery not recorded")
	}
	before, _ := f.store.Read("bin/cloudflared.previous", 64<<10)
	if err := f.manager.CheckUpdateRecovery(); err == nil {
		t.Fatal("unresolved backup is unprotected")
	}
	failedInstall := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.binary.Install(ctx, run, "2026.12.0", "direct", true)
	})
	if failedInstall.State != "failed" {
		t.Fatal("next install bypassed recovery guard")
	}
	after, _ := f.store.Read("bin/cloudflared.previous", 64<<10)
	if string(before) != string(after) {
		t.Fatal("next install replaced recovery backup")
	}
	if err := f.store.RemoveTree(path); err != nil {
		t.Fatal(err)
	}
	if recovered, err := f.manager.Recover(context.Background(), f.tasks); err != nil || !recovered {
		t.Fatal(recovered, err)
	}
	data, _ := f.store.Read("bin/cloudflared", 64<<10)
	if string(data) != string(old) {
		t.Fatal("repeated recovery changed old binary")
	}
}
