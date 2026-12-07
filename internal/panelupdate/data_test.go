package panelupdate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestUpdateBacksUpApplicationRecordsAndHistoryManifest(t *testing.T) {
	s, plan, _ := dataPlanFixture(t)
	plan.ID = strings.Repeat("f", 24)
	recordPath := apps.RecordPath("legacy", "workers", "fixture")
	root := "worker-history/" + strings.Repeat("a", 64)
	manifestPath, payloadPath := root+"/index.json", root+"/"+strings.Repeat("b", 24)+".json"
	for name, data := range map[string][]byte{recordPath: []byte(`{"revision":1}`), manifestPath: []byte(`{"schema":1,"items":[]}`), payloadPath: []byte("immutable source and private settings")} {
		if err := s.Write(name, data); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	plan.Critical, err = persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal("application/history data cannot be backed up for panel update", err)
	}
	if plan.Critical[recordPath] == "" || plan.Critical[manifestPath] == "" || plan.Critical[payloadPath] != "" {
		t.Fatal("incorrect critical scope")
	}
	for _, file := range plan.DataBackup.Files {
		if file.Path == payloadPath {
			t.Fatal("large immutable payload copied into bounded updater backup")
		}
	}
	if err := s.Write(recordPath, []byte(`{"revision":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(manifestPath, []byte(`{"schema":2,"items":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := criticalMatches(plan.Critical, s); err == nil {
		t.Fatal("changed history manifest not detected")
	}
	if err := restoreData(s, plan); err != nil {
		t.Fatal(err)
	}
	payload, err := s.Read(payloadPath, 1024)
	if err != nil || string(payload) != "immutable source and private settings" {
		t.Fatal("rollback modified immutable snapshot payload", err)
	}
}

func dataPlanFixture(t *testing.T) (*store.Store, Plan, map[string][]byte) {
	t.Helper()
	return dataPlanFixtureWithPanelService(t, false)
}

func dataPlanFixtureWithPanelService(t *testing.T, registered bool) (*store.Store, Plan, map[string][]byte) {
	t.Helper()
	dir, id, _, _, _, plan, _ := rollbackFixture(t, "rollback", false)
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	previous := map[string][]byte{
		"config.json":                         []byte("original configuration"),
		"auth.json":                           []byte("original token and cookie state"),
		"control.key":                         []byte("original control key"),
		"cloudflare/cert.pem":                 []byte("original certificate"),
		"cloudflare/remote.json":              []byte("original account cache"),
		"updates/cfpanel/check.json":          []byte("original panel version cache"),
		"tasks/0123456789abcdef01234567.json": []byte("original task"),
		"tunnels/01234567-89ab-cdef-0123-456789abcdef/credentials.json": []byte("original credentials"),
		"tunnels/01234567-89ab-cdef-0123-456789abcdef/config.yml":       []byte("original tunnel config"),
		"tunnels/01234567-89ab-cdef-0123-456789abcdef/state.json":       []byte("original policy"),
	}
	if registered {
		previous["panel-service.json"] = []byte("original panel service identity")
	}
	for name, data := range previous {
		if err := s.Write(name, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(s.Path("cloudflare/cert.pem"), 0400); err != nil {
		t.Fatal(err)
	}
	plan.ID, plan.Schema = id, 2
	plan.Critical, err = persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal(err)
	}
	return s, plan, previous
}

func TestPanelServiceRegistrationUpdateRecovery(t *testing.T) {
	for _, registered := range []bool{false, true} {
		t.Run(fmt.Sprintf("registered=%t", registered), func(t *testing.T) {
			s, plan, previous := dataPlanFixtureWithPanelService(t, registered)
			if (plan.Critical["panel-service.json"] != "") != registered {
				t.Fatal("panel service identity is not protected when present")
			}
			found := false
			for _, file := range plan.DataBackup.Files {
				if file.Path == "panel-service.json" {
					found = file.Existed
				}
			}
			if found != registered {
				t.Fatal("panel service backup does not reflect the original registration")
			}
			if err := writePlan(s, plan); err != nil {
				t.Fatalf("schema 2 plan compatibility: %v", err)
			}
			if err := dataMatches(s, plan); err != nil {
				t.Fatalf("original data rejected: %v", err)
			}
			if err := s.Write("panel-service.json", []byte("changed by new version")); err != nil {
				t.Fatal(err)
			}
			if err := dataMatches(s, plan); err == nil {
				t.Fatal("changed panel service registration was not detected")
			}
			if err := criticalMatches(plan.Critical, s); err == nil {
				t.Fatal("changed panel service identity was not detected")
			}
			if err := restoreData(s, plan); err != nil {
				t.Fatal(err)
			}
			if registered {
				got, err := s.Read("panel-service.json", 1024)
				if err != nil || !bytes.Equal(got, previous["panel-service.json"]) {
					t.Fatalf("original registration not restored: %q %v", got, err)
				}
			} else if _, err := s.Stat("panel-service.json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("legacy plan retained a new registration: %v", err)
			}
		})
	}
}

func TestUpdateDataRestorePreservesBytesPermissionsAndUnrelatedFiles(t *testing.T) {
	s, plan, previous := dataPlanFixture(t)
	for name := range previous {
		if err := s.Write(name, []byte("partially migrated data")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Remove("cloudflare/cert.pem"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"setup.code", "cloudflare/new-schema.json", "tunnels/12345678-89ab-cdef-0123-456789abcdef/state.json"} {
		if err := s.Write(name, []byte("created by new version")); err != nil {
			t.Fatal(err)
		}
	}
	retained := []string{"unrelated.txt", "logs/server.log", "tunnels/01234567-89ab-cdef-0123-456789abcdef/logs/latest.log", "tunnels/01234567-89ab-cdef-0123-456789abcdef/runtime.json", "updates/cfpanel/runtime.json"}
	for _, name := range retained {
		if err := s.Write(name, []byte("retain current evidence")); err != nil {
			t.Fatal(err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := restoreData(s, plan); err != nil {
			t.Fatalf("restore attempt %d: %v", attempt+1, err)
		}
	}
	for name, want := range previous {
		got, err := s.Read(name, 1<<20)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("restored %s = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"setup.code", "cloudflare/new-schema.json", "tunnels/12345678-89ab-cdef-0123-456789abcdef"} {
		if _, err := os.Stat(s.Path(name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("new-version entry retained: %s: %v", name, err)
		}
	}
	for _, name := range retained {
		got, err := s.Read(name, 100)
		if err != nil || string(got) != "retain current evidence" {
			t.Errorf("unrelated or volatile file changed: %s: %q %v", name, got, err)
		}
	}
	info, err := os.Stat(s.Path("cloudflare/cert.pem"))
	if err != nil || info.Mode().Perm() != 0400 {
		t.Errorf("original permission not restored: %v %v", info, err)
	}
	if err := criticalMatches(plan.Critical, s); err != nil {
		t.Errorf("critical identity not restored: %v", err)
	}
}

func TestUpdateDataCorruptBackupFailsBeforeAnyRestoreWrite(t *testing.T) {
	for _, fault := range []string{"changed", "missing", "symlink", "metadata"} {
		t.Run(fault, func(t *testing.T) {
			s, plan, previous := dataPlanFixture(t)
			for name := range previous {
				if err := s.Write(name, []byte("new version data")); err != nil {
					t.Fatal(err)
				}
			}
			index := len(plan.DataBackup.Files) - 1
			for !plan.DataBackup.Files[index].Existed {
				index--
			}
			name := dataBackupPath(plan.ID, index)
			switch fault {
			case "changed":
				if err := s.Write(name, []byte("corrupted backup")); err != nil {
					t.Fatal(err)
				}
			case "missing", "symlink":
				if err := s.Remove(name); err != nil {
					t.Fatal(err)
				}
				if fault == "symlink" {
					if err := os.Symlink(s.Path("config.json"), s.Path(name)); err != nil {
						t.Fatal(err)
					}
				}
			case "metadata":
				plan.DataBackup.Files[index].Path = "../outside"
			}
			if err := restoreData(s, plan); err == nil {
				t.Fatal("invalid backup was accepted")
			}
			for name := range previous {
				got, err := s.Read(name, 100)
				if err != nil || string(got) != "new version data" {
					t.Errorf("modified %s before complete backup validation: %q %v", name, got, err)
				}
			}
		})
	}
}

func TestUpdateDataRejectsUnsafeLiveTargetWithoutTouchingIt(t *testing.T) {
	s, plan, _ := dataPlanFixture(t)
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "sentinel"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveTree("cloudflare"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, s.Path("cloudflare")); err != nil {
		t.Fatal(err)
	}
	if err := restoreData(s, plan); err == nil {
		t.Fatal("unsafe live parent was accepted")
	}
	if got, err := os.ReadFile(filepath.Join(out, "sentinel")); err != nil || string(got) != "outside" {
		t.Fatalf("outside data changed: %q %v", got, err)
	}
}

func TestUpdateDataDirectoryConflictFailsBeforeCreatingMissingDirectories(t *testing.T) {
	s, plan, previous := dataPlanFixture(t)
	conflict := "tunnels/01234567-89ab-cdef-0123-456789abcdef"
	if err := s.RemoveTree(conflict); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(conflict, []byte("new schema file")); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveTree("tasks"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte("new configuration")); err != nil {
		t.Fatal(err)
	}
	if err := restoreData(s, plan); err == nil {
		t.Fatal("file replacing an original directory was accepted")
	}
	if _, err := s.Stat("tasks"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore created a directory before checking all structure conflicts: %v", err)
	}
	if got, err := s.Read("config.json", 100); err != nil || string(got) != "new configuration" {
		t.Fatalf("configuration changed before preflight finished: %q %v", got, err)
	}
	if got, err := s.Read("auth.json", 100); err != nil || !bytes.Equal(got, previous["auth.json"]) {
		t.Fatalf("authentication changed during failed preflight: %q %v", got, err)
	}
}

func TestUpdateDataBackupDoesNotReadArbitraryRootFiles(t *testing.T) {
	dir, _, _, _, _, plan, _ := rollbackFixture(t, "rollback", false)
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), s.Path("unrelated")); err != nil {
		t.Fatal(err)
	}
	plan.Schema = 2
	if _, err := captureData(s, plan); err != nil {
		t.Fatalf("unrelated root symlink was inspected: %v", err)
	}
}

func TestUpdateDataCaptureRejectsOversizedDeepAndFullStorage(t *testing.T) {
	for _, fault := range []string{"file size", "depth", "versions"} {
		t.Run(fault, func(t *testing.T) {
			dir, _, _, _, _, plan, _ := rollbackFixture(t, "restarting", false)
			s, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			plan.Schema = 2
			switch fault {
			case "file size":
				if _, err := s.Mkdir("tasks"); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(s.Path("tasks/large"))
				if err != nil {
					t.Fatal(err)
				}
				err = f.Truncate(maxDataFileSize + 1)
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			case "depth":
				if _, err := s.Mkdir("cloudflare/" + strings.Repeat("nested/", 16)); err != nil {
					t.Fatal(err)
				}
			case "versions":
				for i := 0; i < maxDataVersions; i++ {
					if _, err := s.Mkdir(dataRoot(fmt.Sprintf("%024x", i+1))); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := captureData(s, plan); err == nil {
				t.Fatal("unbounded backup capture accepted")
			}
			if _, err := s.Stat(dataRoot(plan.ID)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed preflight created a data backup: %v", err)
			}
			if got, _ := s.Read("config.json", 100); string(got) != "stable config" {
				t.Fatal("capture preflight mutated original configuration")
			}
		})
	}
}

func TestUpdateDataPlanRejectsCriticalMismatchAndOversizedMetadata(t *testing.T) {
	s, plan, _ := dataPlanFixture(t)
	if err := writePlan(s, plan); err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"critical", "count", "permission", "duplicate", "total"} {
		t.Run(fault, func(t *testing.T) {
			candidate := plan
			backup := *plan.DataBackup
			backup.Files = append([]BackupFile(nil), backup.Files...)
			candidate.DataBackup = &backup
			switch fault {
			case "critical":
				candidate.Critical = map[string]string{"config.json": strings.Repeat("0", 64)}
			case "count":
				backup.Files = make([]BackupFile, maxDataEntries+1)
			case "permission":
				backup.Files[0].Mode = 0777
			case "duplicate":
				backup.Files[1].Path = backup.Files[0].Path
			case "total":
				for i := range backup.Files {
					backup.Files[i].Size = maxDataFileSize
					backup.Files[i].Existed = true
					backup.Files[i].SHA256 = strings.Repeat("a", 64)
				}
			}
			if err := writePlan(s, candidate); err == nil {
				t.Fatal("unsafe recovery metadata accepted")
			}
		})
	}
}
