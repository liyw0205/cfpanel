package panelupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestReadPlanRejectsOversizedDocument(t *testing.T) {
	dir, id, _, _ := helperFixture(t, false)
	path := filepath.Join(dir, "updates", "cfpanel", id, "plan.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(strings.Repeat(" ", (32<<20)-len(data)))
	if writeErr == nil {
		if _, err := readPlanForTarget(dir, id, "linux-arm64"); err != nil {
			t.Errorf("maximum plan size rejected: %v", err)
		}
		_, writeErr = f.WriteString(" ")
	}
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("prepare oversized plan: %v %v", writeErr, closeErr)
	}
	if _, err := readPlanForTarget(dir, id, "linux-arm64"); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversized plan was not rejected at its size boundary: %v", err)
	}
}

func TestReadPlanAcceptsFullSupportedSnapshotCapacity(t *testing.T) {
	dir, id, _, _ := helperFixture(t, false)
	plan, err := readPlanForTarget(dir, id, "linux-arm64")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 256; i++ {
		plan.Running = append(plan.Running, tunnel.PanelRuntimeSnapshot{ID: identityTunnelID, Binary: "/fixture/cloudflared", Configuration: make([]byte, 64<<10)})
	}
	s := &store.Store{Dir: dir}
	name := filepath.Join("updates", "cfpanel", id, "plan.json")
	if err := s.WriteJSON(name, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := readPlanForTarget(dir, id, "linux-arm64"); err != nil {
		t.Fatalf("supported runtime snapshot capacity rejected: %v", err)
	}
	plan.Running[0].Configuration = make([]byte, 64<<10+1)
	if err := s.WriteJSON(name, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := readPlanForTarget(dir, id, "linux-arm64"); err == nil {
		t.Fatal("accepted an oversized runtime configuration")
	}
}

func TestPlanWritesEnforceReaderLimitsBeforeShutdown(t *testing.T) {
	dir, id, _, _ := helperFixture(t, false)
	plan, err := readPlanForTarget(dir, id, "linux-arm64")
	if err != nil {
		t.Fatal(err)
	}
	s := &store.Store{Dir: dir}
	plan.Critical = make(map[string]string)
	for i := 0; i < 1024; i++ {
		name := filepath.Join("tunnels", fmt.Sprintf("%08x-89ab-cdef-0123-456789abcdef", i), "state.json")
		plan.Critical[name] = strings.Repeat("a", 64)
	}
	if err := writePlan(s, plan); err != nil {
		t.Fatalf("supported identity capacity rejected: %v", err)
	}
	if _, err := readPlanForTarget(dir, id, "linux-arm64"); err != nil {
		t.Fatalf("reader rejected writer's supported identity capacity: %v", err)
	}
	name := filepath.Join("updates", "cfpanel", id, "plan.json")
	before, err := s.Read(name, maxPlanSize)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"critical count", "snapshot count", "configuration size", "document size"} {
		t.Run(scenario, func(t *testing.T) {
			candidate := plan
			switch scenario {
			case "critical count":
				candidate.Critical = make(map[string]string)
				for i := 0; i < 1025; i++ {
					candidate.Critical[fmt.Sprint(i)] = strings.Repeat("a", 64)
				}
			case "snapshot count":
				candidate.Running = make([]tunnel.PanelRuntimeSnapshot, 257)
			case "configuration size":
				candidate.Running = []tunnel.PanelRuntimeSnapshot{{Configuration: make([]byte, 64<<10+1)}}
			case "document size":
				candidate.Executable = "/" + strings.Repeat("a", maxPlanSize)
			}
			if err := writePlan(s, candidate); err == nil {
				t.Fatal("writer accepted a plan that exceeds helper limits")
			}
			after, err := s.Read(name, maxPlanSize)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("rejected plan replaced the saved plan: %v", err)
			}
		})
	}
}

func TestReadPlanRejectsSymlinkComponents(t *testing.T) {
	for _, component := range []string{"updates", "cfpanel", "id", "plan.json"} {
		t.Run(component, func(t *testing.T) {
			dir, id, _, _ := helperFixture(t, false)
			path := filepath.Join(dir, "updates")
			if component != "updates" {
				path = filepath.Join(path, "cfpanel")
			}
			if component == "id" || component == "plan.json" {
				path = filepath.Join(path, id)
			}
			if component == "plan.json" {
				path = filepath.Join(path, "plan.json")
			}
			if err := os.Rename(path, path+"-saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+"-saved", path); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := readPlanForTarget(dir, id, "linux-arm64"); err == nil {
				t.Fatal("accepted a symbolic link in the helper plan path")
			}
		})
	}
}

func TestPrepareRejectsCapacityBeforeLaunchingHelperOrShutdown(t *testing.T) {
	for _, scenario := range []string{"snapshot count", "configuration size", "critical count"} {
		t.Run(scenario, func(t *testing.T) {
			m := channelFixture(t)
			old := []byte("old executable fixture; must never run")
			if err := os.WriteFile(m.executable, old, 0700); err != nil {
				t.Fatal(err)
			}
			archive := makePackage(t, "v0.2.0", "")
			digest := sha256.Sum256(archive)
			release := Release{Tag: "v0.2.0", Assets: []Asset{{Name: assetName(m.target), URL: "https://github.com/" + Repository + "/releases/download/v0.2.0/" + assetName(m.target), Size: int64(len(archive)), Digest: "sha256:" + hex.EncodeToString(digest[:])}}}
			metadata, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}
			m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "api.github.com" {
					return response(r, 200, metadata), nil
				}
				if r.URL.Host == "github.com" {
					return response(r, 200, archive), nil
				}
				t.Fatalf("unexpected network target: %s", r.URL)
				return nil, fmt.Errorf("unexpected target")
			})}
			m.Snapshot = func() ([]tunnel.PanelRuntimeSnapshot, error) {
				if scenario == "snapshot count" {
					return make([]tunnel.PanelRuntimeSnapshot, 257), nil
				}
				if scenario == "configuration size" {
					return []tunnel.PanelRuntimeSnapshot{{Configuration: make([]byte, 64<<10+1)}}, nil
				}
				return nil, nil
			}
			if scenario == "critical count" {
				for i := 0; i < 341; i++ {
					dir, err := m.store.Mkdir(filepath.Join("tunnels", fmt.Sprintf("%08x-89ab-cdef-0123-456789abcdef", i)))
					if err != nil {
						t.Fatal(err)
					}
					for _, file := range []string{"state.json", "credentials.json", "config.yml"} {
						if err := os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			stopped := false
			m.Shutdown = func() { stopped = true }
			id := strings.Repeat("e", 24)
			m.state.ID = id
			err = m.prepare(context.Background(), id, "v0.2.0", "direct")
			if err == nil || stopped || m.State().Phase != "verifying" {
				t.Fatalf("capacity rejection happened after helper launch or shutdown: %v stopped=%v phase=%s", err, stopped, m.State().Phase)
			}
			if _, err := os.Stat(m.store.Path(filepath.Join("updates", "cfpanel", id, "plan.json"))); !os.IsNotExist(err) {
				t.Fatalf("invalid plan reached the helper: %v", err)
			}
			if got, err := os.ReadFile(m.executable); err != nil || !bytes.Equal(old, got) {
				t.Fatalf("capacity failure changed the installed binary: %v", err)
			}
		})
	}
}
