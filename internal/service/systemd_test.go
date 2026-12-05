package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPanelUnitSeparatesPanelLifecycleFromTunnelLifecycle(t *testing.T) {
	unit, err := panelUnitContent(panelRegistration{Scope: "user", Executable: "/opt/cfpanel/bin/cfpanel", DataDir: "/home/test/.local/share/cfpanel"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--data-dir \"/home/test/.local/share/cfpanel\" serve", "Restart=no", "KillMode=process", "WantedBy=default.target"} {
		if !strings.Contains(string(unit), want) {
			t.Fatalf("unit lacks %q: %s", want, unit)
		}
	}
	if strings.Contains(string(unit), "cloudflared") {
		t.Fatal("panel unit unexpectedly manages cloudflared")
	}
}

func TestPanelSystemdRegistrationAndAutoStartUseOnlyMatchingUnit(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(t.TempDir(), "cfpanel.service")
	var calls []string
	enabled := false
	m := &PanelSystemd{dir: dir, supported: true, scope: "system", unitPath: unitPath, uid: "1000"}
	m.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		if name == "systemctl" && len(args) > 3 && args[2] == "show" && args[len(args)-1] == panelUnit {
			unitState := "disabled"
			if enabled {
				unitState = "enabled"
			}
			return []byte("LoadState=loaded\nUnitFileState=" + unitState + "\nFragmentPath=" + unitPath + "\n"), nil
		}
		if name == "systemctl" && len(args) > 1 && args[len(args)-1] == "--property=Version" {
			return []byte("systemd 256\n"), nil
		}
		if name == "systemctl" && len(args) > 1 && args[len(args)-2] == "enable" {
			enabled = true
		}
		if name == "systemctl" && len(args) > 1 && args[len(args)-2] == "disable" {
			enabled = false
		}
		return nil, nil
	}
	executable := filepath.Join(t.TempDir(), "cfpanel")
	if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(context.Background(), executable); err != nil {
		t.Fatal(err)
	}
	status := m.Status(context.Background())
	if !status.Available || !status.Enabled || !status.BootReady || status.Scope != "system" {
		t.Fatalf("unexpected panel status: %+v", status)
	}
	if !containsCall(calls, "systemctl --no-pager --no-ask-password enable cfpanel.service") {
		t.Fatalf("initial systemd registration did not enable autostart: %v", calls)
	}
	if _, err := m.control(context.Background(), executable, "start"); err != nil {
		t.Fatal(err)
	}
	if !containsCall(calls, "systemctl --no-pager --no-ask-password start cfpanel.service") {
		t.Fatalf("registered panel start bypassed systemd: %v", calls)
	}
	calls = nil
	status, err := m.SetAutoStart(context.Background(), false)
	if err != nil || status.Enabled {
		t.Fatalf("disable autostart: %+v, %v", status, err)
	}
	if !containsCall(calls, "systemctl --no-pager --no-ask-password disable cfpanel.service") {
		t.Fatalf("autostart toggle did not disable unit: %v", calls)
	}
	if containsCall(calls, "systemctl --no-pager --no-ask-password stop cfpanel.service") {
		t.Fatalf("autostart toggle also stopped the running service: %v", calls)
	}
}

func TestPanelSystemdRefusesForeignUnitAndBadPaths(t *testing.T) {
	for _, path := range []string{"relative", "/tmp/has\nnewline"} {
		if _, err := systemdQuote(path); err == nil {
			t.Fatalf("accepted unsafe systemd path %q", path)
		}
	}
	dir := t.TempDir()
	unitPath := filepath.Join(t.TempDir(), "cfpanel.service")
	if err := os.WriteFile(unitPath, []byte("# foreign unit"), 0600); err != nil {
		t.Fatal(err)
	}
	m := &PanelSystemd{dir: dir, supported: true, scope: "system", unitPath: unitPath}
	m.run = func(_ context.Context, _ string, _ ...string) ([]byte, error) { return []byte("systemd 256\n"), nil }
	executable := filepath.Join(t.TempDir(), "cfpanel")
	if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(context.Background(), executable); err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("foreign unit was replaced: %v", err)
	}
	if data, _ := os.ReadFile(unitPath); string(data) != "# foreign unit" {
		t.Fatal("foreign unit contents changed")
	}
	if _, err := os.Stat(filepath.Join(dir, panelRecord)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("foreign registration was persisted")
	}
}

func TestPanelSystemdDoesNotClaimUnsupportedRuntime(t *testing.T) {
	m := &PanelSystemd{dir: t.TempDir(), supported: false}
	if status := m.Status(context.Background()); status.Supported || status.Available || status.Error == "" {
		t.Fatalf("unsupported runtime misreported: %+v", status)
	}
}

func TestSystemdCommandLookupDoesNotUseCallerPath(t *testing.T) {
	if _, err := systemdCommandPath("sh"); err == nil {
		t.Fatal("arbitrary command name was accepted")
	}
}

func TestPanelUserServiceRequiresLingerOnlyWhenEnablingAutostart(t *testing.T) {
	dir := t.TempDir()
	unitPath := filepath.Join(t.TempDir(), "cfpanel.service")
	executable := filepath.Join(t.TempDir(), "cfpanel")
	if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	enabled, linger, denyLinger := false, false, true
	var calls []string
	m := &PanelSystemd{dir: dir, supported: true, scope: "user", unitPath: unitPath, uid: "1000"}
	m.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "loginctl" {
			if args[0] == "--no-ask-password" {
				if denyLinger {
					return nil, errors.New("denied")
				}
				linger = true
				return nil, nil
			}
			if linger {
				return []byte("yes\n"), nil
			}
			return []byte("no\n"), nil
		}
		if args[3] == "show" && args[len(args)-1] == panelUnit {
			state := "disabled"
			if enabled {
				state = "enabled"
			}
			return []byte("LoadState=loaded\nUnitFileState=" + state + "\nFragmentPath=" + unitPath + "\n"), nil
		}
		if len(args) > 4 && args[3] == "enable" {
			enabled = true
		}
		if len(args) > 4 && args[3] == "disable" {
			enabled = false
		}
		return nil, nil
	}
	if err := m.Register(context.Background(), executable); err == nil || !strings.Contains(err.Error(), "linger") {
		t.Fatalf("missing linger falsely reported enabled: %v", err)
	}
	if status := m.Status(context.Background()); !status.Installed || status.Enabled || status.BootReady {
		t.Fatalf("wrong unavailable boot state: %+v", status)
	}
	if _, err := m.SetAutoStart(context.Background(), false); err != nil {
		t.Fatalf("disabling unnecessarily required linger: %v", err)
	}
	denyLinger = false
	if status, err := m.SetAutoStart(context.Background(), true); err != nil || !status.Enabled || !status.BootReady {
		t.Fatalf("enable linger and unit: %+v, %v", status, err)
	}
	calls = nil
	if err := m.Register(context.Background(), executable); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		if strings.Contains(call, " enable ") || strings.Contains(call, " start ") {
			t.Fatalf("reinstallation changed runtime/autostart: %v", calls)
		}
	}
	if err := m.Unregister(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatal("unit not removed")
	}
	if _, err := os.Stat(filepath.Join(dir, panelRecord)); !os.IsNotExist(err) {
		t.Fatal("registration not removed")
	}
}

func containsCall(calls []string, expected string) bool {
	for _, call := range calls {
		if call == expected {
			return true
		}
	}
	return false
}
