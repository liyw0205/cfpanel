package tunnel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

const migrationRecoveryTaskID = "0123456789abcdef01234567"

func legacySourceFixture(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{
		"cert.pem":       legacyCertFixture(),
		testID + ".json": credentialFixture(),
		"site.yml":       []byte("tunnel: " + testID + "\nurl: http://localhost:8080\nprotocol: http2\n"),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, files
}

func migrationRecoveryFixture(t *testing.T, phase string) (*fixture, string, migrationRecord, map[string][]byte) {
	t.Helper()
	f := newFixture(t)
	f.tasks.Close()
	if err := f.store.WriteJSON("tasks/"+migrationRecoveryTaskID+".json", tasks.Task{
		ID: migrationRecoveryTaskID, Kind: "tunnel.migrate", TargetID: testID, State: "running", StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	tm, err := tasks.Open(f.store)
	if err != nil {
		t.Fatal(err)
	}
	f.tasks = tm
	t.Cleanup(tm.Close)
	previous := map[string][]byte{}
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range migrationPaths(testID) {
		data, err := f.store.Read(path, migrationFileLimit(path))
		if err == nil {
			previous[path] = data
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	stage, record, err := f.manager.beginMigration(migrationRecoveryTaskID, testID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.setMigrationPhase(stage, &record, phase); err != nil {
		t.Fatal(err)
	}
	return f, stage, record, previous
}

func assertMigrationFiles(t *testing.T, f *fixture, want map[string][]byte) {
	t.Helper()
	for _, path := range migrationPaths(testID) {
		actual, err := f.store.Read(path, migrationFileLimit(path))
		expected, existed := want[path]
		if existed && (err != nil || string(actual) != string(expected)) {
			t.Fatalf("migration file was not restored: %s data=%q err=%v", path, actual, err)
		}
		if !existed && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("new migration file was not removed: %s err=%v", path, err)
		}
	}
}

func TestMigrationRecoveryRestoresEveryInterruptedPhaseWithoutRemoteCalls(t *testing.T) {
	for _, phase := range []string{"prepared", "importing_certificate", "checking_account", "importing_tunnel", "restoring", "rolled_back"} {
		t.Run(phase, func(t *testing.T) {
			f, stage, _, previous := migrationRecoveryFixture(t, phase)
			for _, path := range migrationPaths(testID) {
				if err := f.store.Write(path, []byte("partial migration file")); err != nil {
					t.Fatal(err)
				}
			}
			reads := f.listReads
			changed, err := f.manager.RecoverMigrations(context.Background(), f.tasks)
			if err != nil || !changed {
				t.Fatalf("migration recovery failed: changed=%v err=%v", changed, err)
			}
			assertMigrationFiles(t, f, previous)
			if f.listReads != reads || f.creates != 0 || f.deletes != 0 || f.dnsCalls != 0 {
				t.Fatal("local migration recovery invoked remote operations")
			}
			task, err := f.tasks.Get(migrationRecoveryTaskID)
			if err != nil || task.State != "failed" || task.Result["rolledBack"] != true {
				t.Fatalf("migration recovery task was not finalized: %+v %v", task, err)
			}
			if _, err := os.Stat(f.store.Path(stage)); !os.IsNotExist(err) {
				t.Fatalf("migration recovery journal was not cleaned: %v", err)
			}
			if changed, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err != nil || changed {
				t.Fatalf("migration recovery was not idempotent: changed=%v err=%v", changed, err)
			}
		})
	}
}

func TestMigrationRecoveryRejectsCorruptedBackupBeforeChangingAnyFiles(t *testing.T) {
	f, stage, record, _ := migrationRecoveryFixture(t, "importing_tunnel")
	for _, path := range migrationPaths(testID) {
		if err := f.store.Write(path, []byte("keep current evidence")); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.Write(filepath.Join(stage, record.Files[0].Backup), []byte("corrupt backup")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("corrupt migration backup was accepted: %v", err)
	}
	for _, path := range migrationPaths(testID) {
		data, err := f.store.Read(path, migrationFileLimit(path))
		if err != nil || string(data) != "keep current evidence" {
			t.Fatalf("corrupt backup caused partial restoration: %s %q %v", path, data, err)
		}
	}
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatalf("corrupted backup evidence was removed: %v", err)
	}
}

func TestMigrationRecoveryPreservesJournalWhenTaskResultWriteFails(t *testing.T) {
	f, stage, _, previous := migrationRecoveryFixture(t, "importing_tunnel")
	path := "tunnels/" + testID + "/credentials.json"
	if err := f.store.Write(path, credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.store.Path("tasks"), f.store.Path("tasks.saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.store.Path("tasks.saved"), f.store.Path("tasks")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err == nil {
		t.Fatal("failed recovered task write was ignored")
	}
	assertMigrationFiles(t, f, previous)
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatalf("task write failure discarded migration journal: %v", err)
	}
	if err := os.Remove(f.store.Path("tasks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.store.Path("tasks.saved"), f.store.Path("tasks")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err != nil {
		t.Fatalf("migration task write recovery retry failed: %v", err)
	}
}

func TestLegacyImportBacksUpSourcesAndRollsBackNewAuthorizationOnFailure(t *testing.T) {
	f := newFixture(t)
	f.created = true
	f.manager.systemd.run = noLegacyUnit
	if err := f.manager.account.Clear(); err != nil {
		t.Fatal(err)
	}
	dir, source := legacySourceFixture(t)
	preview, err := f.manager.PreviewLegacy(dir)
	if err != nil || !preview.Items[0].Adoptable {
		t.Fatalf("migration preview: %+v %v", preview, err)
	}
	execute := f.manager.account.Execute
	f.manager.account.Execute = func(ctx context.Context, binary, home string, args []string, log func(string)) ([]byte, error) {
		result, err := execute(ctx, binary, home, args, log)
		f.mu.Lock()
		f.listFail = true
		f.mu.Unlock()
		return result, err
	}
	task := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportLegacy(ctx, run, dir, testID, preview.Items[0].Fingerprint, true)
	})
	if task.State != "failed" || task.Result["rolledBack"] != true {
		t.Fatalf("failed account verification was not rolled back: %+v", task)
	}
	if status := f.manager.account.Status(); status.CertificatePresent || status.State != "missing" {
		t.Fatalf("failed migration retained new authorization: %+v", status)
	}
	if snapshot := f.manager.account.Snapshot(); len(snapshot.Items) != 0 || !snapshot.CheckedAt.IsZero() {
		t.Fatalf("failed migration retained stale in-memory account: %+v", snapshot)
	}
	if _, err := os.Stat(f.store.Path(migrationStage(task.ID))); !os.IsNotExist(err) {
		t.Fatalf("durable rollback did not clean journal: %v", err)
	}
	for name, expected := range source {
		actual, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(actual) != string(expected) {
			t.Fatalf("legacy source was changed: %s %v", name, err)
		}
	}
	for name, expected := range map[string][]byte{"config.yml": source["site.yml"], "cert.pem": source["cert.pem"], "credentials.json": source[testID+".json"]} {
		path := filepath.Join("backups", "migrations", task.ID, name)
		actual, err := f.store.Read(path, legacyConfigLimit)
		if err != nil || string(actual) != string(expected) {
			t.Fatalf("legacy source backup was not preserved: %s %v", name, err)
		}
		info, err := os.Stat(f.store.Path(path))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("migration source backup is not private: %s %v", name, err)
		}
	}
}

func TestMigrationCompletedRecordAcknowledgesWithoutRemoteOrRuntimeActions(t *testing.T) {
	f, stage, record, _ := migrationRecoveryFixture(t, "importing_tunnel")
	state := State{ID: testID, Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "http2", Revision: 2,
		Ownership: "managed", RuntimeMode: "process", RuntimeState: "stopped", CredentialsPresent: true}
	if err := f.store.Write("tunnels/"+testID+"/credentials.json", credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("tunnels/"+testID+"/config.yml", f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.completeMigration(stage, &record); err != nil {
		t.Fatal(err)
	}
	reads := f.listReads
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(migrationRecoveryTaskID)
	if err != nil || task.State != "succeeded" || task.Result["adopted"] != true || f.listReads != reads {
		t.Fatalf("completed migration was not acknowledged locally: %+v reads=%d err=%v", task, f.listReads, err)
	}
	if runtime, _ := f.manager.runtime.State(testID); runtime != "stopped" {
		t.Fatalf("migration acknowledgement started a tunnel: %s", runtime)
	}
}

func TestMigrationRecordRejectsForeignPathsAndIdentity(t *testing.T) {
	for _, tc := range []string{"data directory", "tunnel ID", "task ID", "phase", "backup path", "target path"} {
		t.Run(tc, func(t *testing.T) {
			f, stage, record, _ := migrationRecoveryFixture(t, "prepared")
			switch tc {
			case "data directory":
				record.DataDir = t.TempDir()
			case "tunnel ID":
				record.TunnelID = "../foreign"
			case "task ID":
				record.TaskID = strings.Repeat("a", 24)
			case "phase":
				record.Phase = "unexpected"
			case "backup path":
				record.Files[0].Backup = "../../foreign"
			case "target path":
				record.Files[0].Path = "config.json"
			}
			if err := f.store.WriteJSON(filepath.Join(stage, "record.json"), record); err != nil {
				t.Fatal(err)
			}
			if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err == nil {
				t.Fatal("unsafe migration recovery record was accepted")
			}
		})
	}
}

func TestMigrationBackupAndJournalStorageIsBounded(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < createStageLimit; i++ {
		id := fmt.Sprintf("%024x", i)
		if _, err := f.store.Mkdir(migrationStage(id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.manager.beginMigration(migrationRecoveryTaskID, testID); err == nil {
		t.Fatal("migration journal storage accepted more than its limit")
	}
	for i := 0; i < createStageLimit; i++ {
		if _, err := f.store.Mkdir(filepath.Join("backups", "migrations", fmt.Sprintf("%024x", i))); err != nil {
			t.Fatal(err)
		}
	}
	dir, source := legacySourceFixture(t)
	if err := f.manager.backupLegacySources(migrationRecoveryTaskID, dir, "site.yml", source["cert.pem"], source[testID+".json"], legacyFingerprint(source["site.yml"], source[testID+".json"])); err == nil {
		t.Fatal("migration source backup storage accepted more than its limit")
	}
}

func TestMigrationCompletedRecoveryRejectsChangedFiles(t *testing.T) {
	f, stage, record, _ := migrationRecoveryFixture(t, "importing_tunnel")
	state := State{ID: testID, Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "http2", Revision: 2,
		Ownership: "managed", RuntimeMode: "process", RuntimeState: "stopped", CredentialsPresent: true}
	if err := f.store.Write("tunnels/"+testID+"/credentials.json", credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("tunnels/"+testID+"/config.yml", f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.completeMigration(stage, &record); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("cloudflare/cert.pem", append(legacyCertFixture(), '\n')); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err == nil {
		t.Fatal("changed committed authorization was acknowledged")
	}
	if task, _ := f.tasks.Get(migrationRecoveryTaskID); task.State != "interrupted" {
		t.Fatalf("changed commit altered task state: %+v", task)
	}
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatalf("changed commit discarded its recovery evidence: %v", err)
	}
}

func TestDurablyAcknowledgedMigrationCleanupDoesNotRequireItsJournal(t *testing.T) {
	f, stage, _, _ := migrationRecoveryFixture(t, "rolled_back")
	if err := f.tasks.RecordMigrationRecovery(migrationRecoveryTaskID, "failed", map[string]any{"rolledBack": true}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Remove(filepath.Join(stage, "record.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverMigrations(context.Background(), f.tasks); err != nil {
		t.Fatalf("durable rollback required a partially-cleaned journal: %v", err)
	}
	if _, err := os.Stat(f.store.Path(stage)); !os.IsNotExist(err) {
		t.Fatalf("acknowledged journal was not cleaned: %v", err)
	}
}

func TestMigrationRecoveryRestoresOriginalPrivateMode(t *testing.T) {
	f := newFixture(t)
	path := "tunnels/" + testID + "/credentials.json"
	if err := f.store.Write(path, credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.store.Path(path), 0400); err != nil {
		t.Fatal(err)
	}
	stage, record, err := f.manager.beginMigration(migrationRecoveryTaskID, testID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(path, []byte("replacement credentials")); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.restoreMigration(stage, &record); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(f.store.Path(path))
	if err != nil || info.Mode().Perm() != 0400 {
		t.Fatalf("migration rollback did not preserve credential mode: %v %v", info, err)
	}
}

func TestStartupRestoresMigrationAuthorizationBeforeOtherWork(t *testing.T) {
	f, _, _, previous := migrationRecoveryFixture(t, "checking_account")
	if err := f.store.Write("cloudflare/cert.pem", []byte("partial certificate")); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("cloudflare/remote.json", []byte("partial snapshot")); err != nil {
		t.Fatal(err)
	}
	skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks)
	if err != nil || skipAutoStart {
		t.Fatalf("migration startup recovery broke ordinary startup policy: skip=%v err=%v", skipAutoStart, err)
	}
	assertMigrationFiles(t, f, previous)
	if status := f.manager.account.Status(); !status.CertificatePresent || status.State != "authorized" {
		t.Fatalf("restored authorization snapshot was not reloaded: %+v", status)
	}
}

func TestPendingMigrationBlocksNewImportsBeforeExternalWork(t *testing.T) {
	f, _, _, _ := migrationRecoveryFixture(t, "importing_tunnel")
	dir, _ := legacySourceFixture(t)
	reads := f.listReads
	task := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportLegacy(ctx, run, dir, testID, strings.Repeat("a", 64), true)
	})
	if task.State != "failed" || f.listReads != reads || !strings.Contains(task.Error, "previous tunnel migration") {
		t.Fatalf("new import overwrote unresolved recovery: %+v reads=%d", task, f.listReads)
	}
}
