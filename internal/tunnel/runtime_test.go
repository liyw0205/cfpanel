//go:build !windows

package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRuntimeLifetimeStopAndClose(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	ctx, cancel := context.WithCancel(context.Background())
	if err := f.manager.runtime.Start(ctx, testID, f.manager.binary.Binary()); err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
	if state, _ := f.manager.runtime.State(testID); state != "running" {
		t.Fatal("connector lifetime follows task context")
	}
	if err := f.manager.runtime.Stop(testID); err != nil {
		t.Fatal(err)
	}
	if state, lastErr := f.manager.runtime.State(testID); state != "stopped" || lastErr != "" {
		t.Fatalf("intentional stop marked failure: %s %s", state, lastErr)
	}
	if err := f.manager.runtime.Start(context.Background(), testID, f.manager.binary.Binary()); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if state, _ := f.manager.runtime.State(testID); state != "stopped" {
		t.Fatal("close left process running")
	}
	if err := f.manager.runtime.Start(context.Background(), testID, f.manager.binary.Binary()); err == nil {
		t.Fatal("start accepted during shutdown")
	}
}

func waitForRuntimeState(t *testing.T, r *Runtime, id, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if state, _ := r.State(id); state == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	state, err := r.State(id)
	t.Fatalf("runtime state %s, want %s (%s)", state, want, err)
}

func TestSupervisorHasBoundedRetriesAndManualStopCancelsBackoff(t *testing.T) {
	t.Run("exhausts", func(t *testing.T) {
		f := newFixture(t)
		requireSuccess(t, createFixture(t, f, defaultInput()))
		if err := f.store.Write("bin/cloudflared", []byte("#!/system/bin/sh\nsleep 0.3\nexit 42\n")); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f.manager.binary.Binary(), 0700); err != nil {
			t.Fatal(err)
		}
		f.manager.runtime.retryBase = 5 * time.Millisecond
		if err := f.manager.runtime.Start(context.Background(), testID, f.manager.binary.Binary()); err != nil {
			t.Fatal(err)
		}
		waitForRuntimeState(t, f.manager.runtime, testID, "failed", 3*time.Second)
		if f.manager.runtime.Active(testID) {
			t.Fatal("exhausted supervisor retained a restart intent")
		}
	})
	t.Run("manual-stop", func(t *testing.T) {
		f := newFixture(t)
		requireSuccess(t, createFixture(t, f, defaultInput()))
		if err := f.store.Write("bin/cloudflared", []byte("#!/system/bin/sh\nsleep 0.4\nexit 42\n")); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f.manager.binary.Binary(), 0700); err != nil {
			t.Fatal(err)
		}
		f.manager.runtime.retryBase = 500 * time.Millisecond
		if err := f.manager.runtime.Start(context.Background(), testID, f.manager.binary.Binary()); err != nil {
			t.Fatal(err)
		}
		waitForRuntimeState(t, f.manager.runtime, testID, "backoff", time.Second)
		if err := f.manager.runtime.Stop(testID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(600 * time.Millisecond)
		if state, _ := f.manager.runtime.State(testID); state != "stopped" || f.manager.runtime.Active(testID) {
			t.Fatalf("manual stop did not cancel recovery: %s", state)
		}
	})
}

func TestLogsBoundedRotatedAndRedacted(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	log, err := newTunnelLog(f.store, testID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		if _, err := log.Write([]byte(strings.Repeat("line", 2500) + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	for _, chunk := range []string{"token=fi", "xture-secret\n", "https://dash.cloudflare.com/argotunnel?secret=fixture\n", "last one\nlast two\n"} {
		if _, err := log.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(log.path)
	if err != nil || info.Size() > maxLogSize || info.Mode().Perm() != 0600 {
		t.Fatalf("unbounded or public log: %v %v", info, err)
	}
	if _, err := os.Stat(log.path + ".1"); err != nil {
		t.Fatal("log did not rotate")
	}
	lines, err := tailFile(log.path, 200)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(lines, "\n")
	if strings.Contains(text, "fixture-secret") || strings.Contains(text, "https://dash.cloudflare.com/") {
		t.Fatal("sensitive log content retained")
	}
	lines, err = tailFile(log.path, 2)
	if err != nil || len(lines) != 2 || lines[0] != "last one" || lines[1] != "last two" {
		t.Fatalf("bad tail: %#v %v", lines, err)
	}
	if _, err := tailFile(log.path, 1001); err == nil {
		t.Fatal("invalid log limit accepted")
	}
	link := filepath.Join(f.store.Dir, "symlink.log")
	if err := os.Symlink(log.path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := tailFile(link, 2); err == nil {
		t.Fatal("symlink log accepted")
	}
}

func TestLogCursorStreamsDeltasResetsOnRotationAndRedactsAfterRestart(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	log, err := newTunnelLog(f.store, testID)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if _, err := log.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.manager.Logs(testID, 200)
	if err != nil || !slices.Equal(snapshot["lines"].([]string), []string{"first"}) {
		t.Fatalf("initial snapshot: %+v %v", snapshot, err)
	}
	cursor := snapshot["cursor"].(string)
	if _, err := log.Write([]byte("pending")); err != nil {
		t.Fatal(err)
	}
	lines, next, reset, err := readLogsSince(f.store, testID, cursor, 200, log.secrets)
	if err != nil || reset || len(lines) != 0 || next != cursor {
		t.Fatalf("partial line advanced the cursor: %#v %q %v %v", lines, next, reset, err)
	}
	if _, err := log.Write([]byte(" tail\n\nsecond\n")); err != nil {
		t.Fatal(err)
	}
	lines, cursor, reset, err = readLogsSince(f.store, testID, cursor, 200, log.secrets)
	if err != nil || reset || !slices.Equal(lines, []string{"pending tail", "", "second"}) {
		t.Fatalf("delta read: %#v %v %v", lines, reset, err)
	}
	log.size = maxLogSize
	if _, err := log.Write([]byte("new generation\n")); err != nil {
		t.Fatal(err)
	}
	lines, _, reset, err = readLogsSince(f.store, testID, cursor, 200, log.secrets)
	if err != nil || !reset || !slices.Equal(lines, []string{"new generation"}) {
		t.Fatalf("rotation did not reset to a snapshot: %#v %v %v", lines, reset, err)
	}
	lines, _, reset, err = readLogsSince(f.store, testID, "invalid-cursor", 200, log.secrets)
	if err != nil || !reset || !slices.Equal(lines, []string{"new generation"}) {
		t.Fatalf("invalid reconnect cursor was not replaced by a snapshot: %#v %v %v", lines, reset, err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("logs", "tunnels", testID+".log"), []byte(log.secrets[0]+"\n")); err != nil {
		t.Fatal(err)
	}
	result, err := f.manager.Logs(testID, 200)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(result["lines"].([]string), "\n")
	if strings.Contains(text, log.secrets[0]) || !strings.Contains(text, "[redacted]") {
		t.Fatal("restarted log reads did not redact the tunnel secret")
	}
}
