package cloudflared

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPackageCandidateParsing(t *testing.T) {
	for _, candidate := range []string{"2026.12.0", "2026.12.0-1", "1:2026.12.0-2"} {
		got, err := packageCandidate([]byte("cloudflared:\n  Installed: (none)\n  Candidate: " + candidate + "\n  Version table:\n"))
		if err != nil || got != candidate {
			t.Fatalf("candidate: %q %v", got, err)
		}
	}
	for _, data := range []string{"Candidate: (none)", "Candidate: 2026.12.0\nCandidate: 2026.12.1", "Candidate: 2026.12.0;touch /tmp/x", "Candidate: --allow-unauthenticated", "Installed: 2026.12.0"} {
		if _, err := packageCandidate([]byte(data)); err == nil {
			t.Fatalf("unsafe candidate accepted: %q", data)
		}
	}
}

func TestTermuxPackageInstallCheckAndReadOnlyBoundary(t *testing.T) {
	a, tm := accountFixture(t)
	m := a.Binary
	p := NewPackageManager(t.TempDir())
	m.Package, m.AssetName = p, ""
	if err := os.Mkdir(filepath.Dir(p.Binary()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Binary(), []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	m.Inspect = func(_ context.Context, path string) (string, Capabilities, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", Capabilities{}, err
		}
		v := "2026.11.2"
		if string(b) == "new" {
			v = "2026.12.0"
		}
		return v, Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	var calls []string
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	notNewer := exec.Command(sh, "-c", "exit 1").Run()
	p.Run = func(_ context.Context, path string, args ...string) ([]byte, error) {
		calls = append(calls, filepath.Base(path)+" "+strings.Join(args, " "))
		switch {
		case filepath.Base(path) == "pkg" && slices.Equal(args, []string{"update", "-y"}):
			return nil, nil
		case filepath.Base(path) == "apt-cache" && slices.Equal(args, []string{"policy", "cloudflared"}):
			return []byte("Candidate: 2026.12.0-1\n"), nil
		case filepath.Base(path) == "dpkg-query":
			if b, _ := os.ReadFile(p.Binary()); string(b) == "new" {
				return []byte("2026.12.0-1"), nil
			}
			return []byte("2026.11.2-1"), nil
		case filepath.Base(path) == "dpkg" && slices.Equal(args, []string{"--compare-versions", "2026.12.0-1", "gt", "2026.11.2-1"}):
			return nil, nil
		case filepath.Base(path) == "dpkg" && slices.Equal(args, []string{"--compare-versions", "2026.12.0-1", "gt", "2026.12.0-1"}):
			return nil, notNewer
		case filepath.Base(path) == "pkg" && slices.Equal(args, []string{"install", "-y", "cloudflared=2026.12.0-1"}):
			return nil, os.WriteFile(p.Binary(), []byte("new"), 0700)
		default:
			t.Fatalf("unexpected package command: %s %v", path, args)
			return nil, errors.New("unexpected command")
		}
	}
	m.Invalidate()
	info, err := m.Check(context.Background(), "")
	if err != nil || info.Method != "pkg" || info.Latest != "2026.12.0" || !info.Installable || m.Status(context.Background()).InstallMethod != "pkg" {
		t.Fatalf("package check: %+v %v", info, err)
	}
	if info := m.CachedInfo(); !info.Installable {
		t.Fatal("pkg candidate cannot install from cache")
	}
	task, err := tm.Start("cloudflared.install", "cloudflared", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return m.Install(ctx, run, "", "direct", true)
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, tm, task.ID); result.State != "succeeded" || result.Result["rolledBack"] != false {
		t.Fatalf("pkg install: %+v", result)
	}
	if !slices.Contains(calls, "pkg install -y cloudflared=2026.12.0-1") {
		t.Fatal("package install was not pinned to verified candidate")
	}
	if b, _ := m.Store.Read("bin/cloudflared", 100); string(b) != "fixture" {
		t.Fatal("pkg installation overwrote a managed file")
	}
	m.Invalidate()
	m.Status(context.Background())
	if info := m.CachedInfo(); info.Installable || info.Available {
		t.Fatalf("same pkg version remains installable: %+v", info)
	}
	count := len(calls)
	if _, err := m.Check(context.Background(), "2026.12.0"); err == nil {
		t.Fatal("GitHub tag accepted in pkg mode")
	}
	if len(calls) != count {
		t.Fatal("invalid pkg selection executed a command")
	}
	m.Config = func() config.Config {
		c := config.Default()
		c.Cloudflared.BinaryMode = "external"
		c.Cloudflared.ExternalPath = p.Binary()
		return c
	}
	m.Invalidate()
	if m.InstallMethod() != "external" || m.CachedInfo().Installable {
		t.Fatal("external package became writable")
	}
}

func TestPackageRecoveryDoesNotDowngradeOrOverwrite(t *testing.T) {
	a, _ := accountFixture(t)
	m := a.Binary
	m.Package = NewPackageManager(t.TempDir())
	plan := BinarySwitchPlan{TaskID: "0123456789abcdef01234567", Method: "pkg", PackageVersion: "2026.12.0-1", OldPackageVersion: "2026.11.2-1", HadBinary: true, OldVersion: "2026.11.2", NewVersion: "2026.12.0"}
	if !plan.Valid() {
		t.Fatal("valid package plan rejected")
	}
	m.Inspect = func(context.Context, string) (string, Capabilities, error) { return "2026.12.0", Capabilities{}, nil }
	m.Package.Run = func(context.Context, string, ...string) ([]byte, error) { return []byte("2026.12.0-1"), nil }
	if err := m.RollbackSwitch(plan); err != nil {
		t.Fatal(err)
	}
	plan.NewDigest = strings.Repeat("a", 64)
	if plan.Valid() {
		t.Fatal("mixed package/file recovery accepted")
	}
	plan.NewDigest = ""
	m.Inspect = func(context.Context, string) (string, Capabilities, error) { return "2026.13.0", Capabilities{}, nil }
	if err := m.RollbackSwitch(plan); err == nil {
		t.Fatal("unknown installed package version accepted")
	}
}

func TestPackageRevisionComparisonUsesDpkg(t *testing.T) {
	dpkg, err := exec.LookPath("dpkg")
	if err != nil {
		t.Skip("dpkg is unavailable")
	}
	for _, candidate := range []struct {
		version string
		newer   bool
	}{{"2026.12.0-2", true}, {"2026.12.0-1", false}, {"2026.11.2-4", false}} {
		p := NewPackageManager(t.TempDir())
		p.Run = func(ctx context.Context, path string, args ...string) ([]byte, error) {
			if filepath.Base(path) == "dpkg-query" {
				return []byte("2026.12.0-1"), nil
			}
			if filepath.Base(path) != "dpkg" {
				t.Fatalf("unexpected comparison command: %s", path)
			}
			return exec.CommandContext(ctx, dpkg, args...).Output()
		}
		newer, err := p.Newer(context.Background(), candidate.version, true)
		if err != nil || newer != candidate.newer {
			t.Fatalf("candidate %s newer=%t: %v", candidate.version, newer, err)
		}
	}
}
