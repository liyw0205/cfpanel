package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func pendingDeleteFixture(t *testing.T) (*fixture, tasks.Task) {
	t.Helper()
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	dir := f.store.Path(filepath.Join("tunnels", testID))
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	task := workTask(t, f, "tunnel.delete", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Delete(ctx, run, testID, 1, "fixture")
	})
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if task.State != "partial" || task.Result["remoteDeleted"] != true || task.Result["cleanupPending"] != true {
		t.Fatalf("expected remote deletion with local cleanup pending: %+v", task)
	}
	return f, task
}

func cleanupDeleteFixture(t *testing.T, f *fixture, original tasks.Task) tasks.Task {
	t.Helper()
	return workTask(t, f, "tunnel.cleanup", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.CleanupDeleted(ctx, run, f.tasks, original.ID, "fixture")
	})
}

func TestDeleteCleanupNeverReplaysCloudflareOperations(t *testing.T) {
	f, original := pendingDeleteFixture(t)
	if !DeleteCleanupAvailable(original) {
		t.Fatal("pending deletion has no cleanup entry")
	}
	f.mu.Lock()
	f.created, f.connections = true, 3
	reads, deletes := f.listReads, f.deletes
	f.mu.Unlock()
	if err := f.store.Remove("cloudflare/cert.pem"); err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, cleanupDeleteFixture(t, f, original))
	current, err := f.tasks.Get(original.ID)
	if err != nil || current.State != "succeeded" || current.Result["cleanupPending"] == true || current.Result["localCleaned"] != true {
		t.Fatalf("original deletion was not resolved: %+v %v", current, err)
	}
	if _, err := os.Stat(f.store.Path(filepath.Join("tunnels", testID))); !os.IsNotExist(err) {
		t.Fatalf("local directory remains: %v", err)
	}
	requireSuccess(t, cleanupDeleteFixture(t, f, original))
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.created || f.listReads != reads || f.deletes != deletes || f.dnsCalls != 0 {
		t.Fatalf("cleanup touched Cloudflare: created=%v reads=%d deletes=%d dns=%d", f.created, f.listReads, f.deletes, f.dnsCalls)
	}
	var persisted tasks.Task
	if err := f.store.ReadJSON("tasks/"+original.ID+".json", &persisted); err != nil || persisted.State != "succeeded" || persisted.RequestHash == "" {
		t.Fatalf("cleanup resolution not durable or request hash lost: %+v %v", persisted, err)
	}
}

func TestDeleteCleanupRefusesChangedOrRunningLocalTunnel(t *testing.T) {
	for _, mode := range []string{"changed", "running"} {
		t.Run(mode, func(t *testing.T) {
			f, original := pendingDeleteFixture(t)
			if mode == "changed" {
				state, err := readState(f.store, testID)
				if err != nil {
					t.Fatal(err)
				}
				state.OriginURL = "http://localhost:9090"
				if err := writeState(f.store, state); err != nil {
					t.Fatal(err)
				}
			} else {
				requireSuccess(t, workTask(t, f, "tunnel.start", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
					return f.manager.Start(ctx, run, testID, 1)
				}))
			}
			if task := cleanupDeleteFixture(t, f, original); task.State != "failed" {
				t.Fatalf("unsafe cleanup succeeded: %+v", task)
			}
			if _, err := readState(f.store, testID); err != nil {
				t.Fatalf("local configuration was removed: %v", err)
			}
			if mode == "running" && !f.manager.runtime.Active(testID) {
				t.Fatal("cleanup stopped a newly running tunnel")
			}
			if mode == "running" {
				requireSuccess(t, workTask(t, f, "tunnel.stop", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
					return f.manager.Stop(run, testID, 1)
				}))
				requireSuccess(t, cleanupDeleteFixture(t, f, original))
			}
		})
	}
}

func TestDeleteCleanupResolvesAlreadyRemovedDirectory(t *testing.T) {
	f, original := pendingDeleteFixture(t)
	if err := f.store.RemoveTree(filepath.Join("tunnels", testID)); err != nil {
		t.Fatal(err)
	}
	requireSuccess(t, cleanupDeleteFixture(t, f, original))
}

func TestDeleteCleanupRequiresAcknowledgedDeletion(t *testing.T) {
	f, original := pendingDeleteFixture(t)
	for _, field := range []string{"remoteDeleted", "localStateHash", "cleanupPending", "localRuntimeMode"} {
		candidate := original
		candidate.Result = make(map[string]any, len(original.Result))
		for key, value := range original.Result {
			candidate.Result[key] = value
		}
		delete(candidate.Result, field)
		if DeleteCleanupAvailable(candidate) {
			t.Errorf("accepted missing deletion evidence: %s", field)
		}
	}
	if err := f.store.Remove(filepath.Join("tunnels", testID, "state.json")); err != nil {
		t.Fatal(err)
	}
	if task := cleanupDeleteFixture(t, f, original); task.State != "failed" {
		t.Fatalf("cleaned residual files without local state: %+v", task)
	}
	if _, err := f.store.Read(filepath.Join("tunnels", testID, "credentials.json"), 64<<10); err != nil {
		t.Fatalf("residual credentials were removed: %v", err)
	}
}

func TestDeleteCleanupRetriesManagedUnitRemovalInOriginalScope(t *testing.T) {
	f := newFixture(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	configFn := func() config.Config { return cfg }
	f.manager.config, f.manager.binary.Config, f.manager.systemd.config = configFn, configFn, configFn
	driver := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	f.manager.systemd.supported, f.manager.systemd.run, f.manager.systemd.loginctl = true, driver.run, driver.runLoginctl
	input := defaultInput()
	input.AutoStart = true
	requireSuccess(t, createFixture(t, f, input))
	driver.fail["disable"] = os.ErrPermission
	original := workTask(t, f, "tunnel.delete", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Delete(ctx, run, testID, 1, "fixture")
	})
	if original.State != "partial" || original.Result["localSystemdScope"] != "user" || !DeleteCleanupAvailable(original) {
		t.Fatalf("unit removal failure did not preserve cleanup evidence: %+v", original)
	}
	delete(driver.fail, "disable")
	cfg.Runtime.SystemdScope = "system"
	if task := cleanupDeleteFixture(t, f, original); task.State != "failed" {
		t.Fatalf("cleanup accepted a different systemd scope: %+v", task)
	}
	cfg.Runtime.SystemdScope = "user"
	requireSuccess(t, cleanupDeleteFixture(t, f, original))
	if driver.linked || driver.enabled {
		t.Fatalf("unit still linked or enabled: %+v", driver)
	}
}
