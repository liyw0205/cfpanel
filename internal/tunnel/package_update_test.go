//go:build linux || android

package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPackageUpdateRestoresRuntimeWithoutFileRollback(t *testing.T) {
	for _, mode := range []string{"success", "keep-stopped", "failure-old-usable", "startup-failure"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			requireSuccess(t, createFixture(t, f, defaultInput()))
			m := f.manager.binary
			old, err := os.ReadFile(m.Binary())
			if err != nil {
				t.Fatal(err)
			}
			prefix, err := f.store.Mkdir("termux/bin")
			if err != nil {
				t.Fatal(err)
			}
			p := cloudflared.NewPackageManager(filepath.Dir(prefix))
			if err := os.WriteFile(p.Binary(), old, 0700); err != nil {
				t.Fatal(err)
			}
			m.Package, m.AssetName = p, ""
			newBinary := append(append([]byte{}, old...), []byte("# updated package\n")...)
			if mode == "startup-failure" {
				newBinary = []byte(strings.Split(string(old), "\n")[0] + "\nexit 42\n")
			}
			m.Inspect = func(_ context.Context, path string) (string, cloudflared.Capabilities, error) {
				data, err := os.ReadFile(path)
				version := "2026.11.2"
				if string(data) == string(newBinary) {
					version = "2026.12.0"
				}
				return version, cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, err
			}
			p.Run = func(_ context.Context, path string, args ...string) ([]byte, error) {
				switch filepath.Base(path) {
				case "apt-cache":
					return []byte("Candidate: 2026.12.0-1"), nil
				case "dpkg-query":
					if data, _ := os.ReadFile(p.Binary()); string(data) == string(newBinary) {
						return []byte("2026.12.0-1"), nil
					}
					return []byte("2026.11.2-1"), nil
				case "dpkg":
					return nil, nil
				case "pkg":
					if args[0] == "update" {
						return nil, nil
					}
					if mode == "failure-old-usable" {
						return nil, errors.New("fixture package download failed")
					}
					return nil, os.WriteFile(p.Binary(), newBinary, 0700)
				default:
					t.Fatalf("unexpected command: %s %v", path, args)
					return nil, errors.New("unexpected command")
				}
			}
			m.SwitchRuntime = f.manager.SwitchBinary
			m.Invalidate()
			if err := f.manager.start(context.Background(), testID); err != nil {
				t.Fatal(err)
			}
			original, err := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.Patch(ctx, run, testID, Patch{Revision: 1, OriginURL: "http://localhost:9090"})
			}))
			task := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return m.Install(ctx, run, "2026.12.0-1", "direct", mode != "keep-stopped")
			})
			want := "succeeded"
			if mode == "failure-old-usable" {
				want = "failed"
			}
			if mode == "startup-failure" {
				want = "partial"
			}
			if task.State != want || task.Result["rolledBack"] != false || task.Result["packageRollbackUnavailable"] != true {
				t.Fatalf("package result: %+v", task)
			}
			state, _ := f.manager.Get(testID)
			if mode == "success" || mode == "failure-old-usable" {
				if state.RuntimeState != "running" {
					t.Fatalf("package did not restore runtime: %+v", task)
				}
				actual, _ := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
				if string(actual) != string(original) || !state.RestartRequired {
					t.Fatal("package update applied pending config")
				}
			}
			if mode == "keep-stopped" && state.RuntimeState != "stopped" {
				t.Fatal("package update ignored keep-stopped confirmation")
			}
			if data, _ := os.ReadFile(f.store.Path("bin/cloudflared")); string(data) != string(old) {
				t.Fatal("pkg changed the managed-file binary")
			}
		})
	}
}

func TestInterruptedPackageUpdateVerifiesWithoutDowngrade(t *testing.T) {
	f, record, _, newBinary := recoveryFixture(t, "switching", false)
	m := f.manager.binary
	m.Package = cloudflared.NewPackageManager(f.store.Dir)
	m.Package.Run = func(context.Context, string, ...string) ([]byte, error) { return []byte("2026.12.0-1"), nil }
	m.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{}, nil
	}
	record.Binary.Method, record.Binary.PackageVersion, record.Binary.OldPackageVersion = "pkg", "2026.12.0-1", "2026.11.2-1"
	record.Binary.OldDigest, record.Binary.NewDigest = "", ""
	if err := f.store.WriteJSON(switchJournal, record); err != nil {
		t.Fatal(err)
	}
	recovered, err := f.manager.Recover(context.Background(), f.tasks)
	if err != nil || !recovered {
		t.Fatalf("pkg recovery: %t %v", recovered, err)
	}
	task, _ := f.tasks.Get(record.TaskID)
	if task.State != "failed" || task.Result["rolledBack"] != false || task.Result["runtimeRestored"] != true || task.Result["installedVersion"] != "2026.12.0" {
		t.Fatalf("pkg recovery claimed a downgrade: %+v", task)
	}
	if data, _ := os.ReadFile(m.Binary()); string(data) != string(newBinary) {
		t.Fatal("pkg recovery overwrote package binary")
	}
}
