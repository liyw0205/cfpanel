package panelupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
)

func dataHelperFixture(t *testing.T) (string, string, string, []byte) {
	t.Helper()
	dir, id, executable, old := helperFixture(t, false)
	s := &store.Store{Dir: dir}
	if err := s.Write("config.json", []byte("original configuration")); err != nil {
		t.Fatal(err)
	}
	plan, err := readPlanForTarget(dir, id, "linux-arm64")
	if err != nil {
		t.Fatal(err)
	}
	plan.Schema = 2
	plan.Critical, err = persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePlan(s, plan); err != nil {
		t.Fatal(err)
	}
	return dir, id, executable, old
}

func TestHelperStartupFailureRestoresOriginalDataBeforeOldStart(t *testing.T) {
	dir, id, executable, old := dataHelperFixture(t)
	starts := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(string, string) (*service.Client, error) {
			starts++
			s := &store.Store{Dir: dir}
			if starts == 1 {
				if err := s.Write("config.json", []byte("broken new schema")); err != nil {
					t.Fatal(err)
				}
				if err := s.Write("cloudflare/remote.json", []byte("broken cache")); err != nil {
					t.Fatal(err)
				}
				return nil, errors.New("new schema cannot start")
			}
			if got, err := s.Read("config.json", 100); err != nil || string(got) != "original configuration" {
				t.Errorf("old program started before data restoration: %q %v", got, err)
			}
			if _, err := s.Stat("cloudflare/remote.json"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("new cache was retained: %v", err)
			}
			return &service.Client{}, nil
		},
		verify:       func(*service.Client, Plan) error { return nil },
		finish:       func(*service.Client, string) error { return nil },
		verifyHelper: func(Plan) error { return nil },
		rename:       fixtureRename,
	}
	if err := runHelper(dir, id, ops); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback: %v", err)
	}
	if starts != 2 {
		t.Errorf("start attempts: %d", starts)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, old) {
		t.Errorf("old binary not restored: %q %v", got, err)
	}
	plan, err := readPlanForTarget(dir, id, "linux-arm64")
	if err != nil || plan.DataBackup == nil {
		t.Errorf("durable backup plan missing: %v", err)
	}
}

func TestBackupCapacityFailureNeverSwitchesInstalledProgram(t *testing.T) {
	dir, id, executable, old := dataHelperFixture(t)
	s := &store.Store{Dir: dir}
	for i := 0; i < maxDataVersions; i++ {
		if _, err := s.Mkdir(dataRoot(fmt.Sprintf("%024x", i+1))); err != nil {
			t.Fatal(err)
		}
	}
	starts := 0
	err := runHelper(dir, id, helperOps{
		target:       "linux-arm64",
		connect:      func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		verifyHelper: func(Plan) error { return nil },
		start:        func(string, string) (*service.Client, error) { starts++; return &service.Client{}, nil },
	})
	if err == nil || !strings.Contains(err.Error(), "backup storage is full") {
		t.Fatalf("backup capacity did not refuse the switch: %v", err)
	}
	if starts != 1 {
		t.Fatalf("old service was not restarted: %d", starts)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, old) {
		t.Fatalf("installed binary changed after capacity failure: %q %v", got, err)
	}
}

func TestDataRollbackFailureKeepsIntentAndCanBeRetried(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses the directory write-permission fault")
	}
	dir, id, executable, old := dataHelperFixture(t)
	starts := 0
	ops := helperOps{
		target:  "linux-arm64",
		connect: func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		start: func(string, string) (*service.Client, error) {
			starts++
			if starts != 1 {
				t.Fatal("old service started with incomplete restored data")
			}
			if err := (&store.Store{Dir: dir}).Write("config.json", []byte("broken schema")); err != nil {
				t.Fatal(err)
			}
			if err := (&store.Store{Dir: dir}).Write("cloudflare/remote.json", []byte("new cache")); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(dir, "cloudflare"), 0500); err != nil {
				t.Fatal(err)
			}
			return nil, errors.New("failed new startup")
		},
		verifyHelper: func(Plan) error { return nil },
		rename:       fixtureRename,
	}
	err := runHelper(dir, id, ops)
	if chmodErr := os.Chmod(filepath.Join(dir, "cloudflare"), 0700); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	if err == nil || !strings.Contains(err.Error(), "data rollback failed") {
		t.Fatalf("data write fault did not fail rollback: %v", err)
	}
	if got, err := os.ReadFile(executable); err != nil || bytes.Equal(got, old) {
		t.Errorf("binary restored before data: %q %v", got, err)
	}
	var state State
	if err := (&store.Store{Dir: dir}).ReadJSON(statePath, &state); err != nil || state.Phase != "rollback" {
		t.Fatalf("recovery intent lost: %+v %v", state, err)
	}
	err = runRollbackHelper(dir, id, rollbackHelperOps{
		target:     "linux-arm64",
		connect:    func(string) (*service.Client, error) { return nil, errors.New("stopped") },
		verifySelf: func(Plan) error { return nil },
		rename:     fixtureRename,
		start:      func(string, string) (*service.Client, error) { starts++; return &service.Client{}, nil },
	})
	if err != nil || starts != 2 {
		t.Fatalf("recovery retry failed: starts=%d err=%v", starts, err)
	}
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, old) {
		t.Errorf("old binary not recovered: %q %v", got, err)
	}
	if got, _ := (&store.Store{Dir: dir}).Read("config.json", 100); string(got) != "original configuration" {
		t.Errorf("config not recovered: %q", got)
	}
}

func TestUpdateHelpersCannotOwnTheSamePlanConcurrently(t *testing.T) {
	dir, id, _, _ := dataHelperFixture(t)
	lease, err := lockUpdateHelper(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if err := runHelper(dir, id, helperOps{target: "linux-arm64"}); err == nil || !strings.Contains(err.Error(), "another helper") {
		t.Errorf("replacement helper bypassed lease: %v", err)
	}
	if err := runRollbackHelper(dir, id, rollbackHelperOps{target: "linux-arm64", waitTimeout: 5 * time.Millisecond, pollInterval: time.Millisecond}); err == nil || !strings.Contains(err.Error(), "another helper") {
		t.Errorf("rollback helper bypassed lease: %v", err)
	}
}

func TestStartupWaitsForHelperLeaseAndRespondsToShutdown(t *testing.T) {
	for _, scenario := range []string{"release", "shutdown", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			dir, id, _, _ := dataHelperFixture(t)
			lease, err := lockUpdateHelper(dir, id)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			timeout := 30 * time.Millisecond
			if scenario == "release" {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			checks := 0
			stopping, err := waitForReplacementHelperContext(ctx, &store.Store{Dir: dir}, id, func(context.Context) (bool, error) {
				checks++
				if scenario == "release" {
					if err := lease.Close(); err != nil {
						t.Fatal(err)
					}
					return false, nil
				}
				return scenario == "shutdown", nil
			})
			if scenario == "release" {
				if err != nil || checks != 1 {
					t.Fatalf("active helper was not awaited: checks=%d err=%v", checks, err)
				}
			}
			if scenario == "deadline" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wait was not bounded: %v", err)
			}
			if scenario != "deadline" && (err != nil || stopping != (scenario == "shutdown")) {
				t.Fatalf("helper wait result: stopping=%v err=%v", stopping, err)
			}
		})
	}
}
