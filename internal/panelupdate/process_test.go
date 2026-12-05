package panelupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/auth"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/web"
)

func processBinaries(t *testing.T) (string, string) {
	t.Helper()
	old, next := os.Getenv("CFPANEL_TEST_OLD_BINARY"), os.Getenv("CFPANEL_TEST_NEW_BINARY")
	if old == "" || next == "" {
		t.Skip("set CFPANEL_TEST_OLD_BINARY and CFPANEL_TEST_NEW_BINARY to built Linux v0.1.0/v0.2.0 executables")
	}
	if !SupportedTarget("linux-" + runtime.GOARCH) {
		t.Skip("process update fixture requires Linux amd64/arm64 executables")
	}
	for path, version := range map[string]string{old: "v0.1.0", next: "v0.2.0"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, path, "version").Output()
		cancel()
		if err != nil || strings.TrimSpace(string(out)) != version {
			t.Fatalf("fixture binary version mismatch: %s: %q %v", path, out, err)
		}
	}
	return old, next
}

func waitProcessState(t *testing.T, dir, version, phase string) *service.Client {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		client, err := service.Connect(dir)
		if err == nil {
			data, err := client.Request("GET", "/api/status", nil)
			var status struct {
				Version string `json:"version"`
			}
			if err == nil && json.Unmarshal(data, &status) == nil && status.Version == version {
				var state State
				if (&store.Store{Dir: dir}).ReadJSON(statePath, &state) == nil && state.Phase == phase {
					if _, err := os.Stat(filepath.Join(dir, "updates/cfpanel/runtime.json")); errors.Is(err, os.ErrNotExist) {
						return client
					}
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	log, _ := (&store.Store{Dir: dir}).Read("logs/server.log", 1<<20)
	t.Fatalf("process did not reach %s/%s: %s", version, phase, log)
	return nil
}

func TestPanelUpdateProcessRecovery(t *testing.T) {
	old, next := processBinaries(t)
	scenarios := []string{"helper success", "helper absent after switch", "broken data after helper exit", "unsupported configuration schema"}
	brokenUI := os.Getenv("CFPANEL_TEST_BROKEN_UI_BINARY")
	if brokenUI != "" {
		scenarios = append(scenarios, "missing UI asset after switch")
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			helperDriven := scenario == "helper success" || scenario == "missing UI asset after switch"
			rollback := scenario == "broken data after helper exit" || scenario == "unsupported configuration schema" || scenario == "missing UI asset after switch"
			candidate := next
			if scenario == "missing UI asset after switch" {
				candidate = brokenUI
			}
			root := t.TempDir()
			dir := filepath.Join(root, "data")
			executable := filepath.Join(root, "cfpanel")
			if err := copyFile(old, executable, 0700); err != nil {
				t.Fatal(err)
			}
			s, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.Server.Bind, cfg.Server.Port = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			if err := s.WriteJSON("config.json", cfg); err != nil {
				t.Fatal(err)
			}
			if err := s.Write("control.key", []byte(store.Secret())); err != nil {
				t.Fatal(err)
			}
			administrator, err := auth.Open(s)
			if err != nil {
				t.Fatal(err)
			}
			cookie, session, err := administrator.Setup("fixture-update-token", "fixture-update-token", "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := service.StartExecutable(dir, executable); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if client, err := service.Connect(dir); err == nil {
					if err := service.Stop(dir); err != nil {
						t.Errorf("fixture cleanup stop failed: %v", err)
						if process, findErr := os.FindProcess(client.Instance.PID); findErr == nil && client.Instance.PID > 1 {
							_ = process.Kill()
						}
					}
				}
			})
			if err := service.Stop(dir); err != nil {
				t.Fatal(err)
			}
			s, err = store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("f", 24)
			base, err := s.Mkdir(filepath.Join("updates", "cfpanel", id))
			if err != nil {
				t.Fatal(err)
			}
			plan := Plan{Schema: 2, ID: id, DataDir: dir, Executable: executable, Helper: filepath.Join(base, "helper"), Staged: filepath.Join(base, "new-cfpanel"), Version: "v0.2.0", Target: "linux-" + runtime.GOARCH}
			if err := copyFile(old, plan.Helper, 0700); err != nil {
				t.Fatal(err)
			}
			if err := copyFile(candidate, plan.Staged, 0700); err != nil {
				t.Fatal(err)
			}
			plan.OldHash, err = hashFile(executable, maxBinarySize)
			if err != nil {
				t.Fatal(err)
			}
			plan.NewHash, err = hashFile(plan.Staged, maxBinarySize)
			if err != nil {
				t.Fatal(err)
			}
			plan.Critical, err = persistentIdentity(s)
			if err != nil {
				t.Fatal(err)
			}
			state := State{ID: id, Phase: "restarting", Version: plan.Version, StartedAt: time.Now().UTC(), ChangedAt: time.Now().UTC()}
			if err := s.WriteJSON(statePath, state); err != nil {
				t.Fatal(err)
			}
			if !helperDriven {
				plan.DataBackup, err = captureData(s, plan)
				if err != nil {
					t.Fatal(err)
				}
				if err := copyFile(executable, executable+".previous-"+id, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(plan.Staged, executable); err != nil {
					t.Fatal(err)
				}
				if err := s.WriteJSON("updates/cfpanel/runtime.json", map[string]any{"schema": 1, "dataDir": dir, "updateId": id, "running": []any{}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := writePlan(s, plan); err != nil {
				t.Fatal(err)
			}
			if rollback && !helperDriven {
				for _, name := range []string{"config.json", "auth.json", "control.key", "cloudflare/remote.json", "updates/cfpanel/check.json"} {
					if err := s.Write(name, []byte("broken new schema")); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "unsupported configuration schema" {
					unsupported := cfg
					unsupported.SchemaVersion = 2
					if err := s.WriteJSON("config.json", unsupported); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if helperDriven {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				cmd := exec.CommandContext(ctx, plan.Helper, "__update-helper", id)
				cmd.Env = append(os.Environ(), "CFPANEL_UPDATE_DIR="+dir)
				out, err := cmd.CombinedOutput()
				cancel()
				if !rollback && err != nil {
					t.Fatalf("real replacement helper failed: %s %v", out, err)
				}
				if rollback && (err == nil || !strings.Contains(string(out), "rolled back")) {
					t.Fatalf("missing UI did not trigger helper rollback: %s %v", out, err)
				}
			} else {
				_, startErr := service.StartExecutable(dir, executable)
				if startErr != nil && !rollback {
					t.Fatal(startErr)
				}
			}
			wantVersion, wantPhase := "v0.2.0", "succeeded"
			if rollback {
				wantVersion, wantPhase = "v0.1.0", "rolled_back"
			}
			client := waitProcessState(t, dir, wantVersion, wantPhase)
			data, err := client.Request("GET", "/api/config", nil)
			var actual config.Config
			if err != nil || json.Unmarshal(data, &actual) != nil || actual.Server.Port != cfg.Server.Port {
				t.Fatalf("saved listener changed: %s %v", data, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+client.Instance.Address+"/api/auth/session", nil)
			req.AddCookie(&http.Cookie{Name: "cfpanel_session", Value: cookie})
			transport := &http.Transport{Proxy: nil}
			httpClient := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := httpClient.Do(req)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			transport.CloseIdleConnections()
			cancel()
			var restoredSession auth.Session
			if readErr != nil || resp.StatusCode != 200 || json.Unmarshal(body, &restoredSession) != nil || restoredSession.CSRF != session.CSRF {
				t.Fatal("existing browser session did not survive update recovery")
			}
			if rollback {
				if err := service.Stop(dir); err != nil {
					t.Fatal(err)
				}
				s, err := store.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				actual.TunnelDefaults.OriginURL = "http://127.0.0.1:8081"
				actual.Revision++
				if err := s.WriteJSON("config.json", actual); err != nil {
					t.Fatal(err)
				}
				s.Close()
				client, err = service.StartExecutable(dir, executable)
				if err != nil {
					t.Fatalf("ordinary restart replayed completed rollback: %v", err)
				}
				data, err = client.Request("GET", "/api/config", nil)
				if err != nil || json.Unmarshal(data, &actual) != nil || actual.TunnelDefaults.OriginURL != "http://127.0.0.1:8081" {
					t.Fatal("ordinary restart overwrote later user configuration")
				}
			}
		})
	}
}

func TestPanelManifestCommandHasNoRuntimeSideEffects(t *testing.T) {
	_, next := processBinaries(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, next, "__web-manifest")
	cmd.Dir = dir
	data, err := cmd.Output()
	if err != nil || len(data) > web.MaxManifestSize {
		t.Fatalf("manifest command failed or output unbounded: %d %v", len(data), err)
	}
	var manifest web.AssetManifest
	if json.Unmarshal(data, &manifest) != nil || manifest.Version != "v0.2.0" || web.ValidateAssetManifest(manifest) != nil {
		t.Fatal("manifest command returned an invalid embedded manifest")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("manifest command initialized runtime data: %v %v", entries, err)
	}
}
