package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type systemdFixture struct {
	mu           sync.Mutex
	commands     [][]string
	linked       bool
	active       string
	enabled      bool
	status       string
	fragmentPath string
	linger       string
	fail         map[string]error
}

func (f *systemdFixture) run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	args = slices.Clone(args)
	f.commands = append(f.commands, args)
	verbArgs := args
	if len(verbArgs) > 0 && verbArgs[0] == "--user" {
		verbArgs = verbArgs[1:]
	}
	if len(verbArgs) == 0 {
		return nil, errors.New("empty systemctl command")
	}
	verb := verbArgs[0]
	if err := f.fail[verb]; err != nil {
		return nil, err
	}
	switch verb {
	case "is-system-running":
		return []byte(f.status), nil
	case "show":
		if !f.linked && f.active == "inactive" {
			return []byte("LoadState=not-found\n"), nil
		}
		fileState := "linked"
		if f.enabled {
			fileState = "enabled"
		}
		return []byte("LoadState=loaded\nActiveState=" + f.active + "\nSubState=" + f.active + "\nUnitFileState=" + fileState + "\nFragmentPath=" + f.fragmentPath + "\n"), nil
	case "link":
		f.linked, f.fragmentPath = true, verbArgs[len(verbArgs)-1]
	case "start", "restart":
		f.active = "active"
	case "stop":
		f.active = "inactive"
	case "enable":
		f.enabled = true
	case "disable":
		f.linked, f.enabled = false, false
	case "daemon-reload":
	default:
		return nil, errors.New("unexpected systemctl command: " + verb)
	}
	return nil, nil
}

func (f *systemdFixture) runLoginctl(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, append([]string{"loginctl"}, args...))
	if err := f.fail["loginctl"]; err != nil {
		return nil, err
	}
	return []byte(f.linger), nil
}

func newSystemdTestDriver(t *testing.T) (*systemdDriver, *systemdFixture) {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Write("bin/cloudflared", []byte("fixture binary")); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(filepath.Join("tunnels", testID, "runtime.yml"), []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	f := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	d := newSystemdDriver(s, func() config.Config { return cfg })
	d.supported, d.run, d.loginctl = true, f.run, f.runLoginctl
	return d, f
}

func TestRenderSystemdUnitEscapesArgumentsAndChecksScope(t *testing.T) {
	dataDir := "/tmp/cfpanel $data"
	id := testID
	content, err := renderSystemdUnit(dataDir, id, `/opt/cloud"flared%$BIN`, "/tmp/runtime config.yml", "/tmp/home", "user", 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, want := range []string{`ExecStart="/opt/cloud\"flared%%$$BIN" "--no-autoupdate" "tunnel" "--config" "/tmp/runtime config.yml" "run" "` + id + `"`, `Environment="HOME=/tmp/home"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("unit does not contain escaped %q:\n%s", want, text)
		}
	}
	if _, err := renderSystemdUnit(dataDir, id, "/bin/cf", "/tmp/config\n.yml", "/tmp/home", "user", 1000, 1000); err == nil {
		t.Fatal("accepted newline in a unit path")
	}
	systemUnit, err := renderSystemdUnit(dataDir, id, "/bin/cf", "/tmp/config", "/tmp/home", "system", 1000, 1001)
	if err != nil || !strings.Contains(string(systemUnit), "User=1000\nGroup=1001\n") || !strings.Contains(string(systemUnit), "WantedBy=multi-user.target") {
		t.Fatalf("system unit identity: %v\n%s", err, systemUnit)
	}
}

func TestRenderSystemdWorkingDirectoryUsesLiteralPath(t *testing.T) {
	home := `/tmp/cf home"%$dir\name`
	content, err := renderSystemdUnit("/tmp/cfpanel", testID, "/bin/cf", "/tmp/config", home, "system", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := "WorkingDirectory=" + strings.ReplaceAll(home, "%", "%%") + "\n"
	if !strings.Contains(string(content), want) {
		t.Fatalf("WorkingDirectory must be an unquoted literal path: %s", content)
	}
}

func TestSystemdInspectAcceptsOnlyLinkToManagedUnit(t *testing.T) {
	d, f := newSystemdTestDriver(t)
	ctx := context.Background()
	if err := d.SetEnabled(ctx, testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home"), true); err != nil {
		t.Fatal(err)
	}
	unitPath, err := d.unitPath(testID)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), filepath.Base(unitPath))
	if err := os.Symlink(unitPath, link); err != nil {
		t.Fatal(err)
	}
	f.fragmentPath = link
	d.invalidate(testID)
	info, err := d.Inspect(ctx, testID)
	if err != nil || !info.Present || !info.Enabled || info.State != "stopped" {
		t.Fatalf("systemctl link fragment was rejected: %+v, %v", info, err)
	}
	foreign := filepath.Join(t.TempDir(), "foreign.service")
	content, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(foreign, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, link); err != nil {
		t.Fatal(err)
	}
	d.invalidate(testID)
	if _, err := d.Inspect(ctx, testID); !errors.Is(err, errSystemdIdentityMismatch) {
		t.Fatalf("link to a foreign copy of the managed unit was accepted: %v", err)
	}
}

func TestSystemdLifecycleKeepsEnablePolicySeparateFromStop(t *testing.T) {
	d, f := newSystemdTestDriver(t)
	ctx := context.Background()
	binary, runtimeConfig, home := d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home")
	if err := d.SetEnabled(ctx, testID, binary, runtimeConfig, home, true); err != nil {
		t.Fatal(err)
	}
	info, err := d.Inspect(ctx, testID)
	if err != nil || !info.Present || !info.Enabled || info.State != "stopped" {
		t.Fatalf("enabled service should remain stopped: %+v, %v", info, err)
	}
	if err := d.Start(ctx, testID, binary, runtimeConfig, home); err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(ctx, testID); err != nil {
		t.Fatal(err)
	}
	info, err = d.Inspect(ctx, testID)
	if err != nil || info.State != "stopped" || !info.Enabled {
		t.Fatalf("stop changed enable policy: %+v, %v", info, err)
	}
	if err := d.Start(ctx, testID, binary, runtimeConfig, home); err != nil {
		t.Fatal(err)
	}
	if err := d.SetEnabled(ctx, testID, binary, runtimeConfig, home, false); err != nil {
		t.Fatal(err)
	}
	info, err = d.Inspect(ctx, testID)
	if err != nil || info.State != "running" || info.Enabled {
		t.Fatalf("disable changed active state: %+v, %v", info, err)
	}
	if err := d.Remove(ctx, testID); err != nil {
		t.Fatal(err)
	}
	if f.linked || f.enabled || f.active != "inactive" {
		t.Fatalf("unit remained after removal: %+v", f)
	}
	if _, err := os.Stat(d.store.Path(filepath.Join("systemd", "user", systemdUnitPrefix+testID+".service"))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unit file remains: %v", err)
	}
	if !hasSystemdCommand(f.commands, "stop") || !hasSystemdCommand(f.commands, "disable") || hasSystemdCommand(f.commands, "unlink") {
		t.Fatalf("missing lifecycle commands: %#v", f.commands)
	}
	for _, args := range f.commands {
		if len(args) > 0 && args[0] != "loginctl" && args[0] != "--user" {
			t.Fatalf("user manager command omitted --user scope: %#v", args)
		}
	}
}

func TestSystemdRemoveUsesDisableForLinkedUnitsAndIsIdempotent(t *testing.T) {
	for _, scope := range []string{"user", "system"} {
		for _, mode := range []string{"linked", "enabled", "running", "unlinked"} {
			t.Run(scope+"/"+mode, func(t *testing.T) {
				d, f := newSystemdTestDriver(t)
				cfg := d.config()
				cfg.Runtime.SystemdScope = scope
				d.config = func() config.Config { return cfg }
				ctx := context.Background()
				if err := d.ensureUnit(ctx, testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home")); err != nil {
					t.Fatal(err)
				}
				f.enabled = mode == "enabled"
				if mode == "running" {
					f.active = "active"
				}
				if mode == "unlinked" {
					f.linked = false
				}
				f.commands = nil
				for attempt := 0; attempt < 2; attempt++ {
					if err := d.Remove(ctx, testID); err != nil {
						t.Fatalf("remove attempt %d: %v", attempt, err)
					}
				}
				if f.linked || f.enabled || f.active != "inactive" || hasSystemdCommand(f.commands, "unlink") {
					t.Fatalf("incorrect unit cleanup: %+v", f)
				}
				if mode != "unlinked" && !hasSystemdCommand(f.commands, "disable") {
					t.Fatalf("linked unit was not disabled: %v", f.commands)
				}
				path, _ := d.unitPath(testID)
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("managed unit file remains: %v", err)
				}
				for _, args := range f.commands {
					if (args[0] == "--user") != (scope == "user") {
						t.Fatalf("incorrect cleanup scope: %v", args)
					}
				}
			})
		}
	}
}

func TestSystemdRemovePreservesDisableErrorsAndRetriesReload(t *testing.T) {
	d, f := newSystemdTestDriver(t)
	ctx := context.Background()
	if err := d.ensureUnit(ctx, testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home")); err != nil {
		t.Fatal(err)
	}
	path, _ := d.unitPath(testID)
	f.fail["disable"] = os.ErrPermission
	if err := d.Remove(ctx, testID); err == nil || !strings.Contains(err.Error(), "disable") {
		t.Fatalf("disable permission error was ignored: %v", err)
	}
	if _, err := os.Stat(path); err != nil || !f.linked {
		t.Fatalf("failed disable deleted the managed unit: %v", err)
	}
	delete(f.fail, "disable")
	f.fail["daemon-reload"] = os.ErrPermission
	if err := d.Remove(ctx, testID); err == nil || !strings.Contains(err.Error(), "reload") {
		t.Fatalf("reload failure was ignored: %v", err)
	}
	if err := d.Remove(ctx, testID); err == nil || !strings.Contains(err.Error(), "reload") {
		t.Fatalf("retry ignored unresolved reload failure: %v", err)
	}
	delete(f.fail, "daemon-reload")
	if err := d.Remove(ctx, testID); err != nil {
		t.Fatalf("reload cleanup retry failed: %v", err)
	}
}

func hasSystemdCommand(commands [][]string, verb string) bool {
	for _, args := range commands {
		if slices.Contains(args, verb) {
			return true
		}
	}
	return false
}

func TestSystemdRejectsUnmanagedAndIdentityMismatch(t *testing.T) {
	t.Run("unmanaged local file", func(t *testing.T) {
		d, f := newSystemdTestDriver(t)
		rel := filepath.Join("systemd", "user", systemdUnitPrefix+testID+".service")
		if err := d.store.Write(rel, []byte("[Service]\nExecStart=/tmp/other\n")); err != nil {
			t.Fatal(err)
		}
		err := d.Start(context.Background(), testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home"))
		if err == nil || !strings.Contains(err.Error(), "unmanaged") {
			t.Fatalf("unmanaged unit was accepted: %v", err)
		}
		if f.linked || hasSystemdCommand(f.commands, "link") {
			t.Fatalf("unmanaged unit was linked: %#v", f.commands)
		}
		if err := d.Remove(context.Background(), testID); err == nil || !strings.Contains(err.Error(), "unmanaged") {
			t.Fatalf("unmanaged local unit was removed: %v", err)
		}
		if hasSystemdCommand(f.commands, "disable") {
			t.Fatalf("unmanaged local unit was disabled: %v", f.commands)
		}
	})

	t.Run("foreign loaded unit", func(t *testing.T) {
		d, f := newSystemdTestDriver(t)
		f.linked, f.fragmentPath = true, "/etc/systemd/system/foreign.service"
		unit := d.store.Path(filepath.Join("systemd", "user", systemdUnitPrefix+testID+".service"))
		if err := d.store.Write(filepath.Join("systemd", "user", systemdUnitPrefix+testID+".service"), []byte(systemdMarker(d.store.Dir)+"foreign")); err != nil {
			t.Fatal(err)
		}
		err := d.Start(context.Background(), testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home"))
		if !errors.Is(err, errSystemdIdentityMismatch) {
			t.Fatalf("foreign unit identity was not rejected: %v", err)
		}
		if f.active != "inactive" || hasSystemdCommand(f.commands, "start") {
			t.Fatalf("foreign unit was affected: path=%s commands=%#v", unit, f.commands)
		}
		if err := d.Remove(context.Background(), testID); !errors.Is(err, errSystemdIdentityMismatch) {
			t.Fatalf("foreign loaded unit was removed: %v", err)
		}
		if hasSystemdCommand(f.commands, "disable") {
			t.Fatalf("foreign loaded unit was disabled: %v", f.commands)
		}
	})
}

func TestSystemdAvailabilityAndUserLingerAreExplicit(t *testing.T) {
	d, f := newSystemdTestDriver(t)
	f.status = "starting"
	if err := d.Start(context.Background(), testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home")); err == nil || !strings.Contains(err.Error(), "manager is starting") {
		t.Fatalf("unavailable manager was accepted: %v", err)
	}
	f.status, f.linger = "running", "no"
	if err := d.SetEnabled(context.Background(), testID, d.store.Path("bin/cloudflared"), d.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), d.store.Path("cloudflare/home"), true); err == nil || !strings.Contains(err.Error(), "requires lingering") {
		t.Fatalf("missing linger was accepted: %v", err)
	}
	if hasSystemdCommand(f.commands, "link") || hasSystemdCommand(f.commands, "enable") {
		t.Fatalf("failed linger check changed unit state: %#v", f.commands)
	}
	if !hasSystemdCommand(f.commands, "loginctl") {
		t.Fatalf("loginctl fixture was not used: %#v", f.commands)
	}
}

func TestSystemdCommandUsesConfiguredManagerScope(t *testing.T) {
	d, f := newSystemdTestDriver(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "system"
	d.config = func() config.Config { return cfg }
	if _, err := d.command(context.Background(), "is-system-running"); err != nil {
		t.Fatal(err)
	}
	if len(f.commands) != 1 || len(f.commands[0]) != 1 || f.commands[0][0] != "is-system-running" {
		t.Fatalf("system scope unexpectedly used user manager: %#v", f.commands)
	}
	var journalArgs []string
	d.journal = func(_ context.Context, args ...string) ([]byte, error) {
		journalArgs = slices.Clone(args)
		return nil, nil
	}
	if _, err := d.journalCommand(context.Background(), testID, "--lines=1"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(journalArgs, "--user-unit="+systemdUnitPrefix+testID+".service") || !slices.Contains(journalArgs, "--unit="+systemdUnitPrefix+testID+".service") {
		t.Fatalf("system journal used wrong unit selector: %#v", journalArgs)
	}
	d.supported = false
	if _, err := d.command(context.Background(), "is-system-running"); err == nil || !strings.Contains(err.Error(), "only on Linux") {
		t.Fatalf("unsupported platform accepted systemd command: %v", err)
	}
}

func TestSystemdJournalSnapshotAndDeltaAreBoundedAndRedacted(t *testing.T) {
	d, _ := newSystemdTestDriver(t)
	var calls [][]string
	d.journal = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, slices.Clone(args))
		if slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--after-cursor=") }) {
			return journalFixture(t, "c4", "next secret-value"), nil
		}
		return append(journalFixture(t, "c1", "first line"), append(journalFixture(t, "c2", "token=abc"), journalFixture(t, "c3", "secret-value connected")...)...), nil
	}
	lines, cursor, err := d.Logs(context.Background(), testID, 2, []string{"secret-value"})
	if err != nil || cursor != "journal:c3" || len(lines) != 2 || lines[0] != "token=[redacted]" || lines[1] != "[redacted] connected" {
		t.Fatalf("snapshot: lines=%q cursor=%q err=%v", lines, cursor, err)
	}
	if !slices.Contains(calls[0], "--user-unit="+systemdUnitPrefix+testID+".service") || !slices.Contains(calls[0], "--lines=3") {
		t.Fatalf("snapshot arguments: %#v", calls[0])
	}
	delta, next, reset, err := d.LogsSince(context.Background(), testID, cursor, 2, []string{"secret-value"})
	if err != nil || reset || next != "journal:c4" || len(delta) != 1 || delta[0] != "next [redacted]" {
		t.Fatalf("delta: lines=%q cursor=%q reset=%v err=%v", delta, next, reset, err)
	}
	if !slices.ContainsFunc(calls[1], func(arg string) bool { return arg == "--after-cursor=c3" }) {
		t.Fatalf("delta did not use the supplied cursor: %#v", calls[1])
	}
	invalidCalls := len(calls)
	if _, _, reset, err := d.LogsSince(context.Background(), testID, "journal:c3\n--system", 2, nil); err != nil || !reset {
		t.Fatalf("invalid cursor did not reset: reset=%v err=%v", reset, err)
	}
	if len(calls) != invalidCalls+1 || slices.ContainsFunc(calls[len(calls)-1], func(arg string) bool { return strings.Contains(arg, "--system") }) {
		t.Fatalf("invalid cursor reached journalctl: %#v", calls[len(calls)-1])
	}
}

func journalFixture(t *testing.T, cursor, message string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]string{"__CURSOR": cursor, "MESSAGE": message})
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func TestSystemdJournalEmptyCursorStaysQuietUntilFirstRecord(t *testing.T) {
	d, _ := newSystemdTestDriver(t)
	d.journal = func(context.Context, ...string) ([]byte, error) { return nil, nil }
	lines, cursor, err := d.Logs(context.Background(), testID, 20, nil)
	if err != nil || len(lines) != 0 || cursor != emptyJournalCursor {
		t.Fatalf("empty snapshot: %q %q %v", lines, cursor, err)
	}
	lines, next, reset, err := d.LogsSince(context.Background(), testID, cursor, 20, nil)
	if err != nil || reset || next != cursor || len(lines) != 0 {
		t.Fatalf("empty journal poll: %q %q reset=%v err=%v", lines, next, reset, err)
	}
}

func TestManagerSystemdStartStopAndAutoStartStayIndependent(t *testing.T) {
	f := newFixture(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	configFn := func() config.Config { return cfg }
	f.manager.config, f.manager.binary.Config, f.manager.systemd.config = configFn, configFn, configFn
	systemd := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	f.manager.systemd.supported, f.manager.systemd.run, f.manager.systemd.loginctl = true, systemd.run, systemd.runLoginctl
	f.manager.systemd.journal = func(_ context.Context, args ...string) ([]byte, error) {
		if slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--after-cursor=") }) {
			return journalFixture(t, "c2", "second line"), nil
		}
		return journalFixture(t, "c1", "token=fixture"), nil
	}
	f.created = true
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	state := State{ID: testID, Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", Revision: 1, Ownership: "managed", ConfigState: "valid", RuntimeMode: "systemd", RuntimeState: "stopped"}
	if err := f.store.Write(filepath.Join("tunnels", testID, "credentials.json"), credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", testID, "config.yml"), f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.start(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	if got := f.manager.runtimeState(testID); got != "running" {
		t.Fatalf("start state = %s", got)
	}
	logs, err := f.manager.Logs(testID, 20)
	if err != nil || logs["cursor"] != "journal:c1" || !slices.Equal(logs["lines"].([]string), []string{"token=[redacted]"}) {
		t.Fatalf("systemd log snapshot: %#v, %v", logs, err)
	}
	delta, err := f.manager.LogsSince(testID, "journal:c1", 20)
	if err != nil || delta["cursor"] != "journal:c2" || !slices.Equal(delta["lines"].([]string), []string{"second line"}) || delta["reset"] != false {
		t.Fatalf("systemd log delta: %#v, %v", delta, err)
	}
	stopped := workTask(t, f, "tunnel.stop", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Stop(run, testID, 1)
	})
	if stopped.State != "succeeded" || systemd.active != "inactive" || systemd.enabled {
		t.Fatalf("stop should stop without enabling: task=%+v systemd=%+v", stopped, systemd)
	}
	enabled := workTask(t, f, "tunnel.autostart", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.SetAutoStart(run, testID, 1, true)
	})
	if enabled.State != "succeeded" || systemd.active != "inactive" || !systemd.enabled {
		t.Fatalf("auto-start enable started the service: task=%+v systemd=%+v", enabled, systemd)
	}
	item, err := f.manager.Get(testID)
	if err != nil || !item.AutoStart || item.RuntimeState != "stopped" || item.Revision != 2 {
		t.Fatalf("enabled policy view: %+v, %v", item, err)
	}
	started := workTask(t, f, "tunnel.start", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Start(ctx, run, testID, 2)
	})
	if started.State != "succeeded" || systemd.active != "active" || !systemd.enabled {
		t.Fatalf("start changed auto-start policy: task=%+v systemd=%+v", started, systemd)
	}
	disabled := workTask(t, f, "tunnel.autostart", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.SetAutoStart(run, testID, 2, false)
	})
	if disabled.State != "succeeded" || systemd.active != "active" || systemd.enabled {
		t.Fatalf("auto-start disable stopped the service: task=%+v systemd=%+v", disabled, systemd)
	}
	item, err = f.manager.Get(testID)
	if err != nil || item.AutoStart || item.RuntimeState != "running" || item.Revision != 3 {
		t.Fatalf("disabled policy view: %+v, %v", item, err)
	}
}

func TestSystemdAutoStartDuringCreateEnablesWithoutStarting(t *testing.T) {
	f := newFixture(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	configFn := func() config.Config { return cfg }
	f.manager.config, f.manager.binary.Config, f.manager.systemd.config = configFn, configFn, configFn
	systemd := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	f.manager.systemd.supported, f.manager.systemd.run, f.manager.systemd.loginctl = true, systemd.run, systemd.runLoginctl
	input := Input{Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", AutoStart: true}
	task := workTask(t, f, "tunnel.create", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Create(ctx, run, input)
	})
	if task.State != "succeeded" {
		t.Fatalf("create task: %+v", task)
	}
	item, err := f.manager.Get(testID)
	if err != nil || !item.AutoStart || item.RuntimeState != "stopped" {
		t.Fatalf("created systemd policy: %+v, %v", item, err)
	}
	if !systemd.enabled || systemd.active != "inactive" || hasSystemdCommand(systemd.commands, "start") {
		t.Fatalf("create auto-start did not remain stopped: %+v", systemd)
	}
}

func TestSystemdBinarySwitchRestoresOrKeepsUnitStoppedWithoutChangingPolicy(t *testing.T) {
	f := newFixture(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	configFn := func() config.Config { return cfg }
	f.manager.config, f.manager.binary.Config, f.manager.systemd.config = configFn, configFn, configFn
	systemd := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	f.manager.systemd.supported, f.manager.systemd.run, f.manager.systemd.loginctl = true, systemd.run, systemd.runLoginctl
	f.created = true
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	state := State{ID: testID, Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", Revision: 1, Ownership: "managed", ConfigState: "valid", RuntimeMode: "systemd", RuntimeState: "stopped"}
	if err := f.store.Write(filepath.Join("tunnels", testID, "credentials.json"), credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", testID, "config.yml"), f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.start(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	enabled := workTask(t, f, "tunnel.autostart", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.SetAutoStart(run, testID, 1, true)
	})
	if enabled.State != "succeeded" {
		t.Fatalf("enable auto-start: %+v", enabled)
	}
	oldBinary, err := f.store.Read("bin/cloudflared", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	task := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		plan := cloudflared.BinarySwitchPlan{TaskID: run.ID(), HadBinary: true, OldDigest: strings.Repeat("a", 64), NewDigest: strings.Repeat("b", 64), OldVersion: "2026.11.2", NewVersion: "2026.12.0"}
		apply := func() error {
			if err := f.store.Write("bin/cloudflared", append(oldBinary, []byte("updated")...)); err != nil {
				return err
			}
			f.manager.binary.Invalidate()
			return nil
		}
		rollback := func() error {
			if err := f.store.Write("bin/cloudflared", oldBinary); err != nil {
				return err
			}
			f.manager.binary.Invalidate()
			return nil
		}
		return f.manager.SwitchBinary(ctx, run, true, plan, apply, rollback)
	})
	if task.State != "succeeded" || systemd.active != "active" || !systemd.enabled {
		t.Fatalf("systemd binary switch did not restore runtime policy: task=%+v systemd=%+v", task, systemd)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.RuntimeState != "running" || !item.AutoStart || item.Revision != 2 {
		t.Fatalf("post-update tunnel state: %+v, %v", item, err)
	}
	if !hasSystemdCommand(systemd.commands, "stop") || !hasSystemdCommand(systemd.commands, "restart") {
		t.Fatalf("update did not coordinate systemd unit: %#v", systemd.commands)
	}
	currentBinary, err := f.store.Read("bin/cloudflared", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	stoppedUpdate := workTask(t, f, "cloudflared.install", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		plan := cloudflared.BinarySwitchPlan{TaskID: run.ID(), HadBinary: true, OldDigest: strings.Repeat("c", 64), NewDigest: strings.Repeat("d", 64), OldVersion: "2026.12.0", NewVersion: "2027.1.0"}
		apply := func() error {
			if err := f.store.Write("bin/cloudflared", append(currentBinary, []byte("again")...)); err != nil {
				return err
			}
			f.manager.binary.Invalidate()
			return nil
		}
		return f.manager.SwitchBinary(ctx, run, false, plan, apply, func() error {
			if err := f.store.Write("bin/cloudflared", currentBinary); err != nil {
				return err
			}
			f.manager.binary.Invalidate()
			return nil
		})
	})
	if stoppedUpdate.State != "succeeded" || systemd.active != "inactive" || !systemd.enabled {
		t.Fatalf("keep-stopped update changed the start policy: task=%+v systemd=%+v", stoppedUpdate, systemd)
	}
	item, err = f.manager.Get(testID)
	if err != nil || item.RuntimeState != "stopped" || !item.AutoStart || item.Revision != 2 {
		t.Fatalf("kept-stopped state: %+v, %v", item, err)
	}
}

func TestSystemdBinaryRecoveryRestoresUnitAfterInterruptedSwitch(t *testing.T) {
	f := newFixture(t)
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.Runtime.SystemdScope = "systemd", "user"
	configFn := func() config.Config { return cfg }
	f.manager.config, f.manager.binary.Config, f.manager.systemd.config = configFn, configFn, configFn
	systemd := &systemdFixture{status: "running", active: "inactive", linger: "yes", fail: map[string]error{}}
	f.manager.systemd.supported, f.manager.systemd.run, f.manager.systemd.loginctl = true, systemd.run, systemd.runLoginctl
	f.created = true
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	state := State{ID: testID, Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", Revision: 1, Ownership: "managed", ConfigState: "valid", RuntimeMode: "systemd", RuntimeState: "stopped", AutoStart: true}
	if err := f.store.Write(filepath.Join("tunnels", testID, "credentials.json"), credentialFixture()); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join("tunnels", testID, "config.yml"), f.manager.configYAML(testID, state.OriginURL, state.Protocol)); err != nil {
		t.Fatal(err)
	}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.start(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.systemd.SetEnabled(context.Background(), testID, f.manager.binary.Binary(), f.store.Path(filepath.Join("tunnels", testID, "runtime.yml")), f.store.Path("cloudflare/home"), true); err != nil {
		t.Fatal(err)
	}
	configuration, err := f.store.Read(filepath.Join("tunnels", testID, "runtime.yml"), 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	oldBinary, err := f.store.Read("bin/cloudflared", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	newBinary := append(append([]byte(nil), oldBinary...), []byte("updated")...)
	oldHash, newHash := sha256.Sum256(oldBinary), sha256.Sum256(newBinary)
	plan := cloudflared.BinarySwitchPlan{TaskID: "0123456789abcdef01234567", HadBinary: true, OldDigest: hex.EncodeToString(oldHash[:]), NewDigest: hex.EncodeToString(newHash[:]), OldVersion: "2026.11.2", NewVersion: "2026.12.0"}
	if err := f.manager.systemd.Stop(context.Background(), testID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("bin/cloudflared.previous", oldBinary); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write("bin/cloudflared", newBinary); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.manager.binary.Binary(), 0700); err != nil {
		t.Fatal(err)
	}
	f.tasks.Close()
	if err := f.store.WriteJSON("tasks/"+plan.TaskID+".json", tasks.Task{ID: plan.TaskID, Kind: "cloudflared.install", TargetID: "cloudflared", State: "interrupted", StartedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	tm, err := tasks.Open(f.store)
	if err != nil {
		t.Fatal(err)
	}
	f.tasks = tm
	t.Cleanup(tm.Close)
	record := binarySwitchRecord{Schema: 1, DataDir: f.store.Dir, Binary: plan, TaskID: plan.TaskID, Phase: "switching", Running: []runningTunnel{{Mode: "systemd", ID: testID, Binary: f.manager.binary.Binary(), Configuration: configuration}}, RestartRunning: true}
	if err := f.store.WriteJSON(switchJournal, record); err != nil {
		t.Fatal(err)
	}
	f.manager.binary.BeforeInstall = f.manager.CheckUpdateRecovery
	recovered, err := f.manager.Recover(context.Background(), f.tasks)
	if err != nil || !recovered {
		t.Fatalf("systemd recovery: recovered=%v err=%v", recovered, err)
	}
	data, err := f.store.Read("bin/cloudflared", 64<<10)
	if err != nil || string(data) != string(oldBinary) {
		t.Fatalf("binary was not rolled back: %v", err)
	}
	if systemd.active != "active" || !systemd.enabled {
		t.Fatalf("systemd state/policy not restored: %+v", systemd)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.RuntimeState != "running" || !item.AutoStart {
		t.Fatalf("recovered view: %+v, %v", item, err)
	}
	task, err := f.tasks.Get(plan.TaskID)
	if err != nil || task.State != "failed" || task.Result["runtimeRestored"] != true {
		t.Fatalf("recovery task was not acknowledged: %+v, %v", task, err)
	}
}
