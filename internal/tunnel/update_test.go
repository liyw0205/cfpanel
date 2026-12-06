//go:build !windows

package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func updateFixture(t *testing.T, f *fixture, mode string, beforeDownload func()) []byte {
	t.Helper()
	m := f.manager.binary
	old, err := os.ReadFile(m.Binary())
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("#!" + sh + "\n# fixture new version\nexec sleep 60\n")
	if mode == "startup-failure" {
		body = []byte("#!" + sh + "\n# fixture new version\nexit 42\n")
	}
	h := sha256.Sum256(body)
	digest := "sha256:" + hex.EncodeToString(h[:])
	if mode == "wrong-digest" {
		digest = "sha256:" + strings.Repeat("0", 64)
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/binary" {
			if beforeDownload != nil {
				beforeDownload()
			}
			_, _ = w.Write(body)
			return
		}
		_ = json.NewEncoder(w).Encode(cloudflared.Release{Tag: "2026.12.0", Assets: []cloudflared.Asset{{Name: "fixture-binary", URL: server.URL + "/binary", Size: int64(len(body)), Digest: digest}}})
	}))
	t.Cleanup(server.Close)
	m.AssetName, m.Releases.APIBase = "fixture-binary", server.URL
	m.Releases.AllowURL = func(raw string) bool { return strings.HasPrefix(raw, server.URL+"/") }
	m.Inspect = func(_ context.Context, path string) (string, cloudflared.Capabilities, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", cloudflared.Capabilities{}, err
		}
		version := "2026.11.2"
		if string(data) == string(body) {
			version = "2026.12.0"
		}
		return version, cloudflared.Capabilities{NoAutoUpdate: true}, nil
	}
	m.Invalidate()
	m.SwitchRuntime = f.manager.SwitchBinary
	return old
}

func TestBinaryUpdateRestoresOnlyRunningAndRollsBack(t *testing.T) {
	for _, mode := range []string{"success", "keep-stopped", "startup-failure", "wrong-digest", "backup-failure"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			requireSuccess(t, createFixture(t, f, defaultInput()))
			state, err := readState(f.store, testID)
			if err != nil {
				t.Fatal(err)
			}
			state.AutoStart = true
			if err := writeState(f.store, state); err != nil {
				t.Fatal(err)
			}
			if err := f.manager.start(context.Background(), testID); err != nil {
				t.Fatal(err)
			}
			originalRuntime, err := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			secondID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
			state.ID, state.AutoStart = secondID, true
			if err := writeState(f.store, state); err != nil {
				t.Fatal(err)
			}
			if err := f.store.Write(filepath.Join("tunnels", secondID, "credentials.json"), []byte(strings.ReplaceAll(string(credentialFixture()), testID, secondID))); err != nil {
				t.Fatal(err)
			}
			if err := f.store.Write(filepath.Join("tunnels", secondID, "config.yml"), f.manager.configYAML(secondID, state.OriginURL, state.Protocol)); err != nil {
				t.Fatal(err)
			}
			requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.Patch(ctx, run, testID, Patch{Revision: 1, OriginURL: "http://localhost:9090"})
			}))
			old := updateFixture(t, f, mode, nil)
			if mode == "backup-failure" {
				if _, err := f.store.Mkdir("bin/cloudflared.previous"); err != nil {
					t.Fatal(err)
				}
				if err := f.store.Write("bin/cloudflared.previous/file", []byte("fixture")); err != nil {
					t.Fatal(err)
				}
			}
			task := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.binary.Install(ctx, run, "2026.12.0", "direct", mode != "keep-stopped")
			})
			if mode == "success" || mode == "keep-stopped" {
				requireSuccess(t, task)
			} else if task.State != "failed" {
				t.Fatalf("expected safe failure: %+v", task)
			}
			item, err := f.manager.Get(testID)
			if err != nil || !item.AutoStart || !item.RestartRequired || item.Revision != 2 {
				t.Fatalf("policy/config changed: %+v %v", item, err)
			}
			wantState := "running"
			if mode == "keep-stopped" {
				wantState = "stopped"
			}
			if item.RuntimeState != wantState {
				t.Fatalf("runtime state %s, want %s: %+v", item.RuntimeState, wantState, task)
			}
			if other, _ := f.manager.Get(secondID); other.RuntimeState != "stopped" || !other.AutoStart {
				t.Fatal("update started previously stopped tunnel")
			}
			if mode == "startup-failure" && (task.Result["rolledBack"] != true || task.Result["runtimeRestored"] != true) {
				t.Fatalf("rollback not recorded: %+v", task)
			}
			if mode == "wrong-digest" || mode == "startup-failure" || mode == "backup-failure" {
				data, err := os.ReadFile(f.manager.binary.Binary())
				if err != nil || string(data) != string(old) {
					t.Fatal("old binary not restored")
				}
			}
			runtimeConfig, err := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
			if err != nil || string(runtimeConfig) != string(originalRuntime) {
				t.Fatal("update applied pending configuration edit")
			}
		})
	}
}

func TestDownloadAllowsStopAndSwitchBlocksConfiguration(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	if err := f.manager.start(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	updateFixture(t, f, "success", func() {
		if err := f.manager.runtime.Stop(testID); err != nil {
			t.Error(err)
		}
	})
	task := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.binary.Install(ctx, run, "2026.12.0", "direct", true)
	})
	requireSuccess(t, task)
	if item, _ := f.manager.Get(testID); item.RuntimeState != "stopped" {
		t.Fatal("update ignored stop during download")
	}
	entered, release, mutation := make(chan struct{}), make(chan struct{}), make(chan struct{})
	item, err := f.tasks.Start("cloudflared.install", "cloudflared", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		plan := cloudflared.BinarySwitchPlan{TaskID: run.ID(), NewDigest: strings.Repeat("0", 64), NewVersion: "2026.12.0"}
		return f.manager.SwitchBinary(ctx, run, true, plan, func() error { close(entered); <-release; return nil }, func() error { return nil })
	})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	go func() { unlock := f.manager.tunnelLock(testID); close(mutation); unlock() }()
	select {
	case <-mutation:
		t.Error("configuration lock bypassed switch maintenance")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case <-mutation:
	case <-time.After(time.Second):
		t.Fatal("maintenance lock not released")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if current, _ := f.tasks.Get(item.ID); current.State == "succeeded" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("switch task did not complete")
}
