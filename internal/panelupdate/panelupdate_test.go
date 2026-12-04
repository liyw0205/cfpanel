package panelupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func response(request *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body)), Request: request}
}

func makePackage(t *testing.T, version string, extra string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entries := map[string]string{"bin/cfpanel": "test executable", "VERSION": version + "\n", "README.md": "usage", "LICENSE": "license", "THIRD_PARTY_NOTICES.md": "notices"}
	if extra != "" {
		entries[extra] = "forbidden"
	}
	for name, content := range entries {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestExtractPackageEnforcesWhitelistVersionAndExecutableMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "release.zip")
	if err := os.WriteFile(path, makePackage(t, "v0.2.0", ""), 0600); err != nil {
		t.Fatal(err)
	}
	staged, err := extractPackage(path, dir, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(staged)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("staged binary mode: %v %v", info, err)
	}
	if _, err := os.ReadFile(staged); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, version, extra string }{
		{name: "version mismatch", version: "v0.3.0"},
		{name: "path traversal", version: "v0.2.0", extra: "../auth.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := t.TempDir()
			archivePath := filepath.Join(sub, "release.zip")
			if err := os.WriteFile(archivePath, makePackage(t, tc.version, tc.extra), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := extractPackage(archivePath, sub, "v0.2.0"); err == nil {
				t.Fatal("accepted unsafe or mismatched archive")
			}
		})
	}
}

func TestHelperIdentityIsPinnedToTheInstalledBinary(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("old CFPanel binary"), 0700); err != nil {
		t.Fatal(err)
	}
	hash, err := hashFile(helper, maxBinarySize)
	if err != nil {
		t.Fatal(err)
	}
	plan := Plan{Helper: helper, OldHash: hash}
	if err := verifyHelperIdentityAt(helper, plan); err != nil {
		t.Fatalf("valid helper identity rejected: %v", err)
	}
	if err := verifyHelperIdentityAt(helper+"-other", plan); err == nil {
		t.Fatal("helper invoked from a different path was accepted")
	}
	plan.OldHash = strings.Repeat("0", 64)
	if err := verifyHelperIdentityAt(helper, plan); err == nil {
		t.Fatal("helper with a mismatched installed-binary digest was accepted")
	}
}

func helperFixture(t *testing.T, badStagedDigest bool) (string, string, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("b", 24)
	updateDir, err := data.Mkdir(filepath.Join("updates", "cfpanel", id))
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "cfpanel")
	oldBinary, newBinary := []byte("old executable fixture"), []byte("new executable fixture")
	if err := os.WriteFile(executable, oldBinary, 0700); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(updateDir, "helper")
	staged := filepath.Join(updateDir, "new-cfpanel")
	if err := os.WriteFile(helper, oldBinary, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, newBinary, 0600); err != nil {
		t.Fatal(err)
	}
	oldHash, err := hashFile(executable, maxBinarySize)
	if err != nil {
		t.Fatal(err)
	}
	newHash, err := hashFile(staged, maxBinarySize)
	if err != nil {
		t.Fatal(err)
	}
	if badStagedDigest {
		newHash = strings.Repeat("0", 64)
	}
	critical, err := persistentIdentity(data)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state := State{ID: id, Phase: "restarting", StartedAt: now, ChangedAt: now}
	plan := Plan{Schema: 1, ID: id, DataDir: data.Dir, Executable: executable, Helper: helper, Staged: staged, OldHash: oldHash, NewHash: newHash, Version: "v0.2.0", Target: "linux-arm64", Critical: critical}
	if err := data.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	if err := data.WriteJSON(filepath.Join("updates", "cfpanel", id, "plan.json"), plan); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, id, executable, oldBinary
}

func rollbackFixture(t *testing.T, phase string, oldInstalled bool) (string, string, string, []byte, []byte, Plan, State) {
	t.Helper()
	dir := t.TempDir()
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("d", 24)
	updateDir, err := data.Mkdir(filepath.Join("updates", "cfpanel", id))
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "cfpanel")
	oldBinary, newBinary := []byte("old executable fixture"), []byte("new executable fixture")
	installed := newBinary
	if oldInstalled {
		installed = oldBinary
	}
	if err := os.WriteFile(executable, installed, 0700); err != nil {
		t.Fatal(err)
	}
	backup := executable + ".previous-" + id
	if !oldInstalled {
		if err := os.WriteFile(backup, oldBinary, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := data.Write("config.json", []byte("stable config")); err != nil {
		t.Fatal(err)
	}
	oldDigest, newDigest := sha256.Sum256(oldBinary), sha256.Sum256(newBinary)
	oldHash, newHash := hex.EncodeToString(oldDigest[:]), hex.EncodeToString(newDigest[:])
	critical, err := persistentIdentity(data)
	if err != nil {
		t.Fatal(err)
	}
	state := State{ID: id, Phase: phase, StartedAt: time.Now().UTC(), ChangedAt: time.Now().UTC()}
	plan := Plan{Schema: 1, ID: id, DataDir: data.Dir, Executable: executable, Helper: filepath.Join(updateDir, "helper"), Staged: filepath.Join(updateDir, "new-cfpanel"), OldHash: oldHash, NewHash: newHash, Version: "v0.2.0", Target: "linux-arm64", Critical: critical}
	if err := data.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	if err := data.WriteJSON(filepath.Join("updates", "cfpanel", id, "plan.json"), plan); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, id, executable, oldBinary, newBinary, plan, state
}

func fixtureRename(source, destination string) error {
	if runtime.GOOS == "windows" {
		if err := os.Remove(destination); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Rename(source, destination)
}

func TestHelperFailureBeforeSwitchRecordsRollbackAndRestartsOldProgram(t *testing.T) {
	dir, id, executable, oldBinary := helperFixture(t, true)
	started := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			started++
			if path != executable {
				t.Fatalf("restarted unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop:         func(string) error { return nil },
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
	}
	if err := runHelper(dir, id, ops); err == nil {
		t.Fatal("helper accepted a staged binary digest mismatch")
	}
	if started != 1 {
		t.Fatalf("old service restart count: %d", started)
	}
	got, err := os.ReadFile(executable)
	if err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("installed executable changed before validation: %q %v", got, err)
	}
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	var state State
	if err := data.ReadJSON(statePath, &state); err != nil || state.Phase != "rolled_back" || state.FinishedAt == nil {
		t.Fatalf("pre-switch failure was not terminal: %+v %v", state, err)
	}
}

func TestHelperIdentityFailureRestartsVerifiedInstalledProgram(t *testing.T) {
	dir, id, executable, oldBinary := helperFixture(t, false)
	starts := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if path != executable {
				t.Fatalf("restarted unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop:         func(string) error { return nil },
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return errors.New("fixture helper identity mismatch") },
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("helper identity failure was not reported: %v", err)
	}
	if starts != 1 {
		t.Fatalf("verified installed program restart attempts: %d", starts)
	}
	got, err := os.ReadFile(executable)
	if err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("installed old program changed: %q %v", got, err)
	}
}

func TestHelperAtomicReplacementFailureLeavesOldExecutableInPlace(t *testing.T) {
	dir, id, executable, oldBinary := helperFixture(t, false)
	starts := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if path != executable {
				t.Fatalf("restarted unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop:         func(string) error { return nil },
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
		rename:       func(string, string) error { return errors.New("fixture atomic rename failure") },
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "atomically replace") {
		t.Fatalf("atomic replace failure was not reported: %v", err)
	}
	got, err := os.ReadFile(executable)
	if err != nil || !bytes.Equal(got, oldBinary) || starts != 1 {
		t.Fatalf("old binary did not remain available: %q start=%d err=%v", got, starts, err)
	}
	if _, err := os.Stat(executable + ".previous-" + id); !os.IsNotExist(err) {
		t.Fatalf("unneeded rollback copy was retained: %v", err)
	}
}

func TestHelperAttemptsOldServiceRestartWhenDataLockDoesNotRelease(t *testing.T) {
	dir, id, executable, _ := helperFixture(t, false)
	locked, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	started := 0
	ops := helperOps{
		target:       "linux-arm64",
		waitTimeout:  5 * time.Millisecond,
		pollInterval: time.Millisecond,
		connect:      func(string) (*service.Client, error) { return nil, errors.New("unavailable") },
		start: func(_ string, path string) (*service.Client, error) {
			started++
			if path != executable {
				t.Fatalf("restart path: %s", path)
			}
			return nil, nil
		},
		stop:         func(string) error { return nil },
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "did not release") {
		t.Fatalf("lock timeout did not return a clear error: %v", err)
	}
	if started != 1 {
		t.Fatalf("old service restart attempts: %d", started)
	}
}

func TestHelperHealthFailureRestoresOldExecutable(t *testing.T) {
	dir, id, executable, oldBinary := helperFixture(t, false)
	starts, stops := 0, 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if starts == 1 {
				return &service.Client{}, nil
			}
			if path != executable {
				t.Fatalf("rollback restarted unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop:   func(string) error { stops++; return nil },
		verify: func(*service.Client, Plan) error { return errors.New("fixture readiness failure") },
		finish: func(*service.Client, string) error {
			t.Fatal("failed health check must not publish completion")
			return nil
		},
		verifyHelper: func(Plan) error { return nil },
		rename:       fixtureRename,
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("health failure did not report rollback: %v", err)
	}
	if starts != 2 || stops != 1 {
		t.Fatalf("start/stop calls: %d/%d", starts, stops)
	}
	got, err := os.ReadFile(executable)
	if err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("old executable was not restored: %q %v", got, err)
	}
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	var state State
	if err := data.ReadJSON(statePath, &state); err != nil || state.Phase != "rolled_back" || state.FinishedAt == nil {
		t.Fatalf("health rollback was not terminal: %+v %v", state, err)
	}
}

func TestHelperDoesNotRestartUnverifiedNewBinaryWhenRollbackFails(t *testing.T) {
	dir, id, executable, oldBinary := helperFixture(t, false)
	starts, stops, renames := 0, 0, 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if path != executable {
				t.Fatalf("started unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop: func(string) error { stops++; return nil },
		verify: func(*service.Client, Plan) error {
			if starts == 1 {
				return errors.New("fixture readiness failure")
			}
			return nil
		},
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
		rename: func(source, destination string) error {
			renames++
			if renames > 1 {
				return errors.New("fixture rollback rename failure")
			}
			return fixtureRename(source, destination)
		},
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "rollback could not") {
		t.Fatalf("rollback failure was not reported: %v", err)
	}
	if starts != 1 || stops != 1 {
		t.Fatalf("unverified binary was restarted: starts=%d stops=%d", starts, stops)
	}
	if got, err := os.ReadFile(executable); err != nil || string(got) != "new executable fixture" {
		t.Fatalf("unexpected executable after failed rollback: %q %v", got, err)
	}
	if got, err := os.ReadFile(executable + ".previous-" + id); err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("verified recovery binary was not preserved: %q %v", got, err)
	}
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	var state State
	if err := data.ReadJSON(statePath, &state); err != nil || state.Phase != "rollback" {
		t.Fatalf("rollback recovery state was lost: %+v %v", state, err)
	}
}

func TestHelperDoesNotSwitchWhenRollbackIntentCannotBePersisted(t *testing.T) {
	dir, id, executable, _ := helperFixture(t, false)
	starts := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(string, string) (*service.Client, error) {
			starts++
			return &service.Client{}, nil
		},
		stop: func(string) error {
			updates := filepath.Join(dir, "updates")
			cfpanel := filepath.Join(updates, "cfpanel")
			moved := filepath.Join(updates, "cfpanel.saved")
			if err := os.Rename(cfpanel, moved); err != nil {
				return err
			}
			return os.Symlink(moved, cfpanel)
		},
		verify:       func(*service.Client, Plan) error { return errors.New("fixture readiness failure") },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
		rename:       fixtureRename,
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "persist CFPanel rollback intent") {
		t.Fatalf("rollback intent persistence failure was ignored: %v", err)
	}
	if starts != 1 {
		t.Fatalf("unexpected service restart count after failed intent write: %d", starts)
	}
	if got, err := os.ReadFile(executable); err != nil || string(got) != "new executable fixture" {
		t.Fatalf("binary switched despite a failed rollback intent write: %q %v", got, err)
	}
	if got, err := os.ReadFile(executable + ".previous-" + id); err != nil || string(got) != "old executable fixture" {
		t.Fatalf("verified rollback copy was lost after intent write failure: %q %v", got, err)
	}
	stateData, err := os.ReadFile(filepath.Join(dir, "updates", "cfpanel.saved", "state.json"))
	if err != nil || !bytes.Contains(stateData, []byte(`"phase": "restarting"`)) {
		t.Fatalf("failed intent write unexpectedly altered persisted state: %s %v", stateData, err)
	}
}

func TestRollbackHelperRestoresVerifiedPreviousBinary(t *testing.T) {
	dir, id, executable, oldBinary, _, _, _ := rollbackFixture(t, "rollback", false)
	starts := 0
	ops := rollbackHelperOps{
		target:       "linux-arm64",
		waitTimeout:  20 * time.Millisecond,
		pollInterval: time.Millisecond,
		connect:      func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if path != executable {
				t.Fatalf("rollback started unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		verifySelf: func(Plan) error { return nil },
		rename:     fixtureRename,
	}
	if err := runRollbackHelper(dir, id, ops); err != nil {
		t.Fatalf("rollback helper failed: %v", err)
	}
	if starts != 1 {
		t.Fatalf("previous service start count: %d", starts)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("previous executable was not restored: %q %v", got, err)
	}
	if _, err := os.Stat(executable + ".previous-" + id); !os.IsNotExist(err) {
		t.Fatalf("rollback backup was not consumed atomically: %v", err)
	}
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	var state State
	if err := data.ReadJSON(statePath, &state); err != nil || state.Phase != "rolled_back" || state.FinishedAt == nil {
		t.Fatalf("rollback state was not finalized: %+v %v", state, err)
	}
}

func TestRollbackHelperRejectsCriticalDataChangeAndMissingBackup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, string, string)
	}{
		{name: "critical data changed", mutate: func(t *testing.T, dir, executable string) {
			if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("changed config"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "backup missing", mutate: func(t *testing.T, dir, executable string) {
			if err := os.Remove(executable + ".previous-" + strings.Repeat("d", 24)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "backup digest mismatch", mutate: func(t *testing.T, dir, executable string) {
			if err := os.WriteFile(executable+".previous-"+strings.Repeat("d", 24), []byte("different executable"), 0700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, id, executable, _, newBinary, _, _ := rollbackFixture(t, "rollback", false)
			tc.mutate(t, dir, executable)
			starts := 0
			ops := rollbackHelperOps{
				target:       "linux-arm64",
				waitTimeout:  20 * time.Millisecond,
				pollInterval: time.Millisecond,
				connect:      func(string) (*service.Client, error) { return nil, errors.New("stopped") },
				start: func(string, string) (*service.Client, error) {
					starts++
					return nil, nil
				},
				verifySelf: func(Plan) error { return nil },
			}
			if err := runRollbackHelper(dir, id, ops); err == nil {
				t.Fatal("unsafe rollback state was accepted")
			}
			if starts != 0 {
				t.Fatalf("rollback started service without verified state: %d", starts)
			}
			if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, newBinary) {
				t.Fatalf("new executable changed before rollback validation: %q %v", got, err)
			}
		})
	}
}

func TestRollbackHelperRenameFailureCanBeRetried(t *testing.T) {
	dir, id, executable, oldBinary, newBinary, _, _ := rollbackFixture(t, "rollback", false)
	ops := rollbackHelperOps{
		target:       "linux-arm64",
		waitTimeout:  20 * time.Millisecond,
		pollInterval: time.Millisecond,
		connect:      func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start:        func(string, string) (*service.Client, error) { return nil, nil },
		verifySelf:   func(Plan) error { return nil },
		rename:       func(string, string) error { return errors.New("fixture rename failure") },
	}
	if err := runRollbackHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "cannot restore previous") {
		t.Fatalf("rollback rename failure was not retained: %v", err)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, newBinary) {
		t.Fatalf("failed rollback changed installed binary: %q %v", got, err)
	}
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var state State
	if err := data.ReadJSON(statePath, &state); err != nil || state.Phase != "rollback" {
		data.Close()
		t.Fatalf("failed rollback intent was not retained: %+v %v", state, err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	ops.rename = fixtureRename
	if err := runRollbackHelper(dir, id, ops); err != nil {
		t.Fatalf("rollback retry failed: %v", err)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, oldBinary) {
		t.Fatalf("rollback retry did not restore old binary: %q %v", got, err)
	}
}

func TestRollbackHelperValidatesPersistenceAfterBinaryAlreadyRestored(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%v", changed), func(t *testing.T) {
			dir, id, executable, oldBinary, _, _, _ := rollbackFixture(t, "rollback", true)
			if changed {
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("unexpected migrated config"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			starts := 0
			ops := rollbackHelperOps{
				target:  "linux-arm64",
				connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
				start: func(string, string) (*service.Client, error) {
					starts++
					return nil, nil
				},
				verifySelf: func(Plan) error { return nil },
				rename: func(string, string) error {
					t.Fatal("already-restored binary must not be replaced again")
					return nil
				},
			}
			err := runRollbackHelper(dir, id, ops)
			if changed && (err == nil || starts != 0) {
				t.Fatalf("changed persistence allowed old service to start: starts=%d err=%v", starts, err)
			}
			if !changed && (err != nil || starts != 1) {
				t.Fatalf("already-restored binary could not resume: starts=%d err=%v", starts, err)
			}
			if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, oldBinary) {
				t.Fatalf("already-restored binary was modified: %q %v", got, err)
			}
		})
	}
}

func TestInterruptedRollbackDispatchRequiresVerifiedRecoveryInputs(t *testing.T) {
	dir, id, executable, _, _, plan, state := rollbackFixture(t, "rollback", false)
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	newHash, err := hashFile(executable, maxBinarySize)
	if err != nil {
		t.Fatal(err)
	}
	starts, shutdowns := 0, 0
	start := func(path, dataDir, updateID string) error {
		starts++
		if path != plan.Executable || dataDir != data.Dir || updateID != id {
			t.Fatalf("unexpected rollback helper invocation: %s %s %s", path, dataDir, updateID)
		}
		return nil
	}
	dispatched, err := dispatchInterruptedRollback(data, state, plan, newHash, plan.Version, start, func() { shutdowns++ })
	if err != nil || !dispatched || starts != 1 || shutdowns != 1 {
		t.Fatalf("verified rollback was not dispatched: dispatched=%v starts=%d shutdowns=%d err=%v", dispatched, starts, shutdowns, err)
	}
	dispatched, err = dispatchInterruptedRollback(data, state, plan, plan.OldHash, "v0.1.0", start, func() { shutdowns++ })
	if err != nil || dispatched || starts != 1 || shutdowns != 1 {
		t.Fatalf("already-restored old binary was incorrectly dispatched: dispatched=%v starts=%d shutdowns=%d err=%v", dispatched, starts, shutdowns, err)
	}
	if _, err := os.Stat(executable + ".previous-" + id); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(executable + ".previous-" + id); err != nil {
		t.Fatal(err)
	}
	if _, err := dispatchInterruptedRollback(data, state, plan, newHash, plan.Version, start, func() { shutdowns++ }); err == nil {
		t.Fatal("rollback without a verified backup was dispatched")
	}
	if starts != 1 || shutdowns != 1 {
		t.Fatalf("invalid recovery inputs caused side effects: starts=%d shutdowns=%d", starts, shutdowns)
	}
}

func TestRuntimeRecoveryPlanIsValidatedBeforeRestoringTunnels(t *testing.T) {
	dir, _, executable, _, _, plan, _ := rollbackFixture(t, "rollback", false)
	data, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	if err := validateRuntimeRecoveryPlan(data, plan, executable, plan.Version); err != nil {
		t.Fatalf("verified runtime recovery plan was rejected: %v", err)
	}
	if err := validateRuntimeRecoveryPlan(data, plan, executable+"-other", plan.Version); err == nil {
		t.Fatal("runtime restoration accepted a different executable path")
	}
	if err := validateRuntimeRecoveryPlan(data, plan, executable, "v0.9.0"); err == nil {
		t.Fatal("runtime restoration accepted an inconsistent new binary version")
	}
	if err := data.Write("config.json", []byte("changed configuration")); err != nil {
		t.Fatal(err)
	}
	if err := validateRuntimeRecoveryPlan(data, plan, executable, plan.Version); err == nil {
		t.Fatal("runtime restoration accepted changed persistent configuration")
	}
}

func TestInterruptedRollbackDispatchFailsClosed(t *testing.T) {
	for _, tc := range []string{"unknown binary", "wrong version", "wrong update ID", "missing shutdown", "changed persistence", "helper launch failed"} {
		t.Run(tc, func(t *testing.T) {
			dir, _, _, _, _, plan, state := rollbackFixture(t, "rollback", false)
			data, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer data.Close()
			currentHash, version := plan.NewHash, plan.Version
			launches, shutdowns := 0, 0
			shutdown := func() { shutdowns++ }
			start := func(string, string, string) error {
				launches++
				return errors.New("fixture launch failure")
			}
			switch tc {
			case "unknown binary":
				currentHash = strings.Repeat("0", 64)
			case "wrong version":
				version = "v0.9.0"
			case "wrong update ID":
				state.ID = strings.Repeat("e", 24)
			case "missing shutdown":
				shutdown = nil
			case "changed persistence":
				if err := data.Write("config.json", []byte("changed config")); err != nil {
					t.Fatal(err)
				}
			}
			dispatched, err := dispatchInterruptedRollback(data, state, plan, currentHash, version, start, shutdown)
			if dispatched || err == nil || shutdowns != 0 {
				t.Fatalf("invalid rollback dispatch stopped service: dispatched=%v shutdowns=%d err=%v", dispatched, shutdowns, err)
			}
			wantLaunches := 0
			if tc == "helper launch failed" {
				wantLaunches = 1
			}
			if launches != wantLaunches {
				t.Fatalf("invalid rollback dispatch reached launcher: got %d want %d", launches, wantLaunches)
			}
		})
	}
}

func TestHelperReplacesExecutableOnlyAfterHealthAndFinish(t *testing.T) {
	dir, id, executable, _ := helperFixture(t, false)
	starts, finishes := 0, 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(_ string, path string) (*service.Client, error) {
			starts++
			if path != executable {
				t.Fatalf("started unexpected executable: %s", path)
			}
			return &service.Client{}, nil
		},
		stop:         func(string) error { return nil },
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { finishes++; return nil },
		verifyHelper: func(Plan) error { return nil },
		rename:       fixtureRename,
	}
	if err := runHelper(dir, id, ops); err != nil {
		t.Fatalf("successful update failed: %v", err)
	}
	if starts != 1 || finishes != 1 {
		t.Fatalf("start/finish calls: %d/%d", starts, finishes)
	}
	got, err := os.ReadFile(executable)
	if err != nil || string(got) != "new executable fixture" {
		t.Fatalf("new executable was not installed: %q %v", got, err)
	}
	if _, err := os.Stat(executable + ".previous-" + id); !os.IsNotExist(err) {
		t.Fatalf("successful helper kept an old executable backup: %v", err)
	}
}

func TestCheckUsesOfficialDigestAndPersistsStaleFailure(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	packageData := makePackage(t, "v0.2.0", "")
	h := sha256.Sum256(packageData)
	digest := "sha256:" + hex.EncodeToString(h[:])
	manager := &Manager{store: s, current: "v0.1.0-dev", target: "linux-amd64", executable: filepath.Join(t.TempDir(), "cfpanel"), client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/repos/liyw0205/cfpanel/releases/latest" {
			return response(request, 404, nil), nil
		}
		body := fmt.Sprintf(`{"tag_name":"v0.2.0","html_url":"https://github.com/liyw0205/cfpanel/releases/tag/v0.2.0","assets":[{"name":"cfpanel-linux-amd64.zip","browser_download_url":"https://github.com/liyw0205/cfpanel/releases/download/v0.2.0/cfpanel-linux-amd64.zip","size":%d,"digest":"%s"}]}`, len(packageData), digest)
		return response(request, 200, []byte(body)), nil
	})}, apiBase: "https://api.github.com/repos/liyw0205/cfpanel", Channel: "stable"}
	if err := os.WriteFile(manager.executable, []byte("old executable"), 0700); err != nil {
		t.Fatal(err)
	}
	info, err := manager.Check(context.Background(), "")
	if err != nil || !info.Available || !info.Installable || info.Latest != "v0.2.0" {
		t.Fatalf("official release check: %+v %v", info, err)
	}
	var cached Info
	if err := s.ReadJSON(checkPath, &cached); err != nil || cached.Latest != info.Latest {
		t.Fatalf("release check was not persisted: %+v %v", cached, err)
	}
	manager.client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) { return response(request, 404, nil), nil })
	stale, err := manager.Check(context.Background(), "")
	if err == nil || !stale.Stale || stale.Latest != "v0.2.0" || stale.Error == "" {
		t.Fatalf("failed check discarded last known release: %+v %v", stale, err)
	}
}

func TestPrereleaseChannelAndSourceURLPolicy(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	manager := &Manager{store: s, current: "v0.1.0-rc.1", target: "linux-amd64", executable: t.TempDir(), client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body := `[{"tag_name":"v0.2.0-rc.2","prerelease":true,"assets":[]},{"tag_name":"v0.1.0","prerelease":false,"assets":[]}]`
		return response(request, 200, []byte(body)), nil
	})}, apiBase: "https://api.github.com/repos/liyw0205/cfpanel", Channel: "auto"}
	release, err := manager.fetchRelease(context.Background(), "")
	if err != nil || release.Tag != "v0.2.0-rc.2" {
		t.Fatalf("auto channel did not follow current prerelease: %+v %v", release, err)
	}
	if _, err := manager.request(context.Background(), http.MethodGet, "https://evil.example/release.zip", "direct"); err == nil {
		t.Fatal("unapproved release host accepted")
	}
	if _, err := source("https://evil.example"); err == nil {
		t.Fatal("arbitrary source ID accepted")
	}
	if allowedURL("https://gh-proxy.com/https://github.com/liyw0205/cfpanel/file", sources[1]) == false {
		t.Fatal("approved proxy host rejected")
	}
	if allowedURL("http://gh-proxy.com/https://github.com/liyw0205/cfpanel/file", sources[1]) {
		t.Fatal("insecure proxy URL accepted")
	}
	if manager.CheckIntervalDue(24) == false {
		t.Fatal("missing check timestamp was treated as fresh")
	}
}

func TestReleasesForUIIncludesReleaseNotes(t *testing.T) {
	manager := &Manager{
		apiBase: "https://api.github.com/repos/liyw0205/cfpanel",
		client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			if request.URL.Path != "/repos/liyw0205/cfpanel/releases" {
				return response(request, http.StatusNotFound, nil), nil
			}
			body := `[{"tag_name":"v1.2.0","html_url":"https://github.com/liyw0205/cfpanel/releases/tag/v1.2.0","body":"## Changes\n- improved update recovery"},{"tag_name":"v1.1.0","body":"old notes"}]`
			return response(request, http.StatusOK, []byte(body)), nil
		})},
	}
	items, err := manager.ReleasesForUI(context.Background())
	if err != nil || len(items) != 2 {
		t.Fatalf("release listing: %#v %v", items, err)
	}
	if items[0]["body"] != "## Changes\n- improved update recovery" || items[1]["body"] != "old notes" {
		t.Fatalf("release notes were lost: %#v", items)
	}
}

func TestMalformedReleaseTagRejected(t *testing.T) {
	for _, value := range []string{"", "../v1.0.0", "v1.0", "v1.0.0-"} {
		if validVersion(value) {
			t.Errorf("invalid version accepted: %q", value)
		}
	}
	if !strings.Contains(Repository, "cfpanel") {
		t.Fatal("release repository identity changed")
	}
}

func TestStaleRollbackStatePreservesRollbackIntent(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state := State{ID: strings.Repeat("a", 24), Phase: "rollback", ChangedAt: time.Now().Add(-3 * time.Minute)}
	if err := s.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	manager, err := Open(s, "v0.1.0-dev")
	if err != nil {
		t.Fatal(err)
	}
	if got := manager.State(); got.Phase != "rollback" {
		t.Fatalf("stale rollback intent was lost: %+v", got)
	}
}

func TestStartupUpdateRecoveryChoosesOnlyVerifiedBinarySide(t *testing.T) {
	id := strings.Repeat("c", 24)
	plan := Plan{ID: id, OldHash: "old-digest", NewHash: "new-digest", Version: "v0.2.0"}
	for _, test := range []struct {
		name    string
		phase   string
		hash    string
		version string
		want    string
		wantErr bool
	}{
		{name: "new binary commits helper interruption", phase: "interrupted", hash: "new-digest", version: "v0.2.0", want: "commit"},
		{name: "new binary commits normal restart", phase: "restarting", hash: "new-digest", version: "v0.2.0", want: "commit"},
		{name: "old binary records failed switch", phase: "restarting", hash: "old-digest", version: "v0.1.0", want: "rollback"},
		{name: "old binary finishes rollback", phase: "rolled_back", hash: "old-digest", version: "v0.1.0", want: "rollback"},
		{name: "rollback phase cannot confirm new binary", phase: "rollback", hash: "new-digest", version: "v0.2.0", wantErr: true},
		{name: "unknown digest fails closed", phase: "interrupted", hash: "unknown-digest", version: "v0.2.0", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			action, err := startupAction(State{ID: id, Phase: test.phase}, plan, test.hash, test.version)
			if test.wantErr {
				if err == nil {
					t.Fatal("unsafe startup binary state was accepted")
				}
				return
			}
			if err != nil || action != test.want {
				t.Fatalf("startup action=%q error=%v, want %q", action, err, test.want)
			}
		})
	}
}
