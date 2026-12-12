package tunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

const systemdUnitPrefix = "cfpanel-tunnel-"
const maxJournalOutput = 2 << 20
const emptyJournalCursor = "journal:empty"

var errSystemdIdentityMismatch = errors.New("systemd unit identity does not match CFPanel")

type systemdCommand func(context.Context, ...string) ([]byte, error)

type systemdInfo struct {
	State   string
	Enabled bool
	Present bool
}

type systemdCacheEntry struct {
	info systemdInfo
	err  error
	at   time.Time
}

type systemdDriver struct {
	store     *store.Store
	config    func() config.Config
	supported bool
	run       systemdCommand
	loginctl  systemdCommand
	journal   systemdCommand
	mu        sync.Mutex
	cache     map[string]systemdCacheEntry
}

func newSystemdDriver(s *store.Store, cfg func() config.Config) *systemdDriver {
	return &systemdDriver{
		store: s, config: cfg, supported: runtime.GOOS == "linux",
		run: runSystemdCommand, loginctl: runLoginctlCommand, journal: runJournalctlCommand, cache: map[string]systemdCacheEntry{},
	}
}

func runSystemdCommand(ctx context.Context, args ...string) ([]byte, error) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return nil, errors.New("systemctl is not installed")
	}
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	return cmd.Output()
}

func runLoginctlCommand(ctx context.Context, args ...string) ([]byte, error) {
	if _, err := exec.LookPath("loginctl"); err != nil {
		return nil, errors.New("loginctl is not installed")
	}
	return exec.CommandContext(ctx, "loginctl", args...).Output()
}

type boundedOutput struct {
	bytes.Buffer
	limit int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	remaining := b.limit - b.Len()
	if len(p) > remaining {
		if remaining > 0 {
			_, _ = b.Buffer.Write(p[:remaining])
		}
		return remaining, errors.New("command output exceeds limit")
	}
	return b.Buffer.Write(p)
}

func runJournalctlCommand(ctx context.Context, args ...string) ([]byte, error) {
	if _, err := exec.LookPath("journalctl"); err != nil {
		return nil, errors.New("journalctl is not installed")
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	output := &boundedOutput{limit: maxJournalOutput}
	cmd.Stdout, cmd.Stderr = output, io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot read systemd journal")
	}
	return output.Bytes(), nil
}

func systemdUnitName(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("invalid tunnel UUID")
	}
	return systemdUnitPrefix + id + ".service", nil
}

func systemdUnitPath(s *store.Store, scope, id string) (string, error) {
	unit, err := systemdUnitName(id)
	if err != nil {
		return "", err
	}
	if scope != "user" && scope != "system" {
		return "", errors.New("invalid systemd scope")
	}
	return s.Path(filepath.Join("systemd", scope, unit)), nil
}

func systemdMarker(dataDir string) string {
	digest := sha256.Sum256([]byte(dataDir))
	return "# Managed by CFPanel v1\n# DataDir-SHA256=" + hex.EncodeToString(digest[:]) + "\n"
}

func quoteSystemdWord(value string) (string, error) {
	if strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", errors.New("systemd unit value contains a control character")
	}
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`, nil
}

func renderSystemdUnit(dataDir, id, binary, runtimeConfig, home, scope string, uid, gid int) ([]byte, error) {
	if _, err := systemdUnitName(id); err != nil {
		return nil, err
	}
	if scope != "user" && scope != "system" {
		return nil, errors.New("invalid systemd scope")
	}
	for _, path := range []string{binary, runtimeConfig, home} {
		if !filepath.IsAbs(path) {
			return nil, errors.New("systemd paths must be absolute")
		}
	}
	words := []string{binary, "--no-autoupdate", "tunnel", "--config", runtimeConfig, "run", id}
	quoted := make([]string, len(words))
	var err error
	for i, word := range words {
		quoted[i], err = quoteSystemdWord(strings.ReplaceAll(word, "$", "$$"))
		if err != nil {
			return nil, err
		}
	}
	quotedHome, err := quoteSystemdWord("HOME=" + home)
	if err != nil {
		return nil, err
	}
	// WorkingDirectory takes a literal path, not a shell-quoted argument.
	workdir := strings.ReplaceAll(home, "%", "%%")
	serviceIdentity := ""
	if scope == "system" {
		serviceIdentity = "User=" + strconv.Itoa(uid) + "\nGroup=" + strconv.Itoa(gid) + "\n"
	}
	wantedBy := "default.target"
	if scope == "system" {
		wantedBy = "multi-user.target"
	}
	content := systemdMarker(dataDir) +
		"[Unit]\n" +
		"Description=CFPanel Cloudflare Tunnel " + id + "\n" +
		"StartLimitIntervalSec=300\n" +
		"StartLimitBurst=5\n\n" +
		"[Service]\n" +
		"Type=simple\n" +
		"WorkingDirectory=" + workdir + "\n" +
		"Environment=" + quotedHome + "\n" +
		serviceIdentity +
		"ExecStart=" + strings.Join(quoted, " ") + "\n" +
		"Restart=on-failure\n" +
		"RestartSec=2s\n" +
		"KillMode=control-group\n" +
		"TimeoutStopSec=15s\n" +
		"UMask=0077\n" +
		"NoNewPrivileges=true\n" +
		"StandardOutput=journal\n" +
		"StandardError=journal\n\n" +
		"[Install]\n" +
		"WantedBy=" + wantedBy + "\n"
	return []byte(content), nil
}

func (d *systemdDriver) unitPath(id string) (string, error) {
	return systemdUnitPath(d.store, d.config().Runtime.SystemdScope, id)
}

func (d *systemdDriver) invalidate(id string) {
	d.mu.Lock()
	delete(d.cache, "user:"+id)
	delete(d.cache, "system:"+id)
	d.mu.Unlock()
}

func (d *systemdDriver) command(ctx context.Context, args ...string) ([]byte, error) {
	if !d.supported {
		return nil, errors.New("systemd runtime is supported only on Linux")
	}
	if d.run == nil {
		return nil, errors.New("systemd command runner is unavailable")
	}
	scope := d.config().Runtime.SystemdScope
	if scope != "user" && scope != "system" {
		return nil, errors.New("invalid systemd scope")
	}
	argv := make([]string, 0, len(args)+1)
	if scope == "user" {
		argv = append(argv, "--user")
	}
	argv = append(argv, args...)
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return d.run(commandCtx, argv...)
}

func (d *systemdDriver) available(ctx context.Context) error {
	out, _ := d.command(ctx, "is-system-running")
	status := strings.TrimSpace(string(out))
	if status == "running" || status == "degraded" {
		return nil
	}
	if status == "" {
		status = "unavailable"
	}
	return fmt.Errorf("systemd %s manager is %s", d.config().Runtime.SystemdScope, status)
}

func parseSystemdProperties(data []byte) (map[string]string, error) {
	properties := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" {
			return nil, errors.New("invalid systemd status response")
		}
		if _, exists := properties[key]; exists {
			return nil, errors.New("duplicate systemd status property")
		}
		properties[key] = value
	}
	return properties, nil
}

func (d *systemdDriver) inspect(ctx context.Context, id string) (systemdInfo, error) {
	unit, err := systemdUnitName(id)
	if err != nil {
		return systemdInfo{}, err
	}
	path, err := d.unitPath(id)
	if err != nil {
		return systemdInfo{}, err
	}
	if err := d.available(ctx); err != nil {
		return systemdInfo{State: "unknown"}, err
	}
	out, err := d.command(ctx, "show", "--no-pager", "--property=LoadState", "--property=ActiveState", "--property=SubState", "--property=UnitFileState", "--property=FragmentPath", unit)
	if err != nil {
		return systemdInfo{State: "unknown"}, errors.New("cannot inspect managed systemd unit")
	}
	properties, err := parseSystemdProperties(out)
	if err != nil {
		return systemdInfo{State: "unknown"}, err
	}
	if properties["LoadState"] == "not-found" {
		return systemdInfo{State: "stopped"}, nil
	}
	for _, key := range []string{"ActiveState", "SubState", "UnitFileState", "FragmentPath"} {
		if _, ok := properties[key]; !ok {
			return systemdInfo{State: "unknown"}, errors.New("incomplete systemd status response")
		}
	}
	if properties["LoadState"] != "loaded" {
		return systemdInfo{State: "unknown"}, errSystemdIdentityMismatch
	}
	fragment := filepath.Clean(properties["FragmentPath"])
	if fragment != filepath.Clean(path) {
		fragment, err = filepath.EvalSymlinks(fragment)
		if err != nil {
			return systemdInfo{State: "unknown"}, errSystemdIdentityMismatch
		}
	}
	if filepath.Clean(fragment) != filepath.Clean(path) {
		return systemdInfo{State: "unknown"}, errSystemdIdentityMismatch
	}
	unitPath := filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path))
	unitFile, err := d.store.Read(unitPath, 32<<10)
	if err != nil || !strings.HasPrefix(string(unitFile), systemdMarker(d.store.Dir)) {
		return systemdInfo{State: "unknown"}, errSystemdIdentityMismatch
	}
	state := "unknown"
	switch properties["ActiveState"] {
	case "active":
		state = "running"
	case "inactive":
		state = "stopped"
	case "failed":
		state = "failed"
	case "activating":
		state = "starting"
		if properties["SubState"] == "auto-restart" {
			state = "backoff"
		}
	case "deactivating":
		state = "stopping"
	}
	enabled := properties["UnitFileState"] == "enabled" || properties["UnitFileState"] == "enabled-runtime"
	return systemdInfo{State: state, Enabled: enabled, Present: true}, nil
}

func (d *systemdDriver) Inspect(ctx context.Context, id string) (systemdInfo, error) {
	if !validID(id) {
		return systemdInfo{}, errors.New("invalid tunnel UUID")
	}
	key := d.config().Runtime.SystemdScope + ":" + id
	d.mu.Lock()
	if cached, ok := d.cache[key]; ok && time.Since(cached.at) < time.Second {
		d.mu.Unlock()
		return cached.info, cached.err
	}
	d.mu.Unlock()
	info, err := d.inspect(ctx, id)
	d.mu.Lock()
	d.cache[key] = systemdCacheEntry{info: info, err: err, at: time.Now()}
	d.mu.Unlock()
	return info, err
}

func (d *systemdDriver) unitContents(id, binary, runtimeConfig, home string) ([]byte, string, error) {
	if _, err := os.Stat(binary); err != nil {
		return nil, "", err
	}
	if _, err := os.Stat(runtimeConfig); err != nil {
		return nil, "", err
	}
	if _, err := d.store.Mkdir("cloudflare/home"); err != nil {
		return nil, "", err
	}
	if filepath.Clean(home) != d.store.Path("cloudflare/home") {
		return nil, "", errors.New("invalid systemd HOME path")
	}
	scope := d.config().Runtime.SystemdScope
	contents, err := renderSystemdUnit(d.store.Dir, id, binary, runtimeConfig, home, scope, os.Getuid(), os.Getgid())
	if err != nil {
		return nil, "", err
	}
	unit, err := systemdUnitPath(d.store, scope, id)
	if err != nil {
		return nil, "", err
	}
	return contents, unit, nil
}

func (d *systemdDriver) ensureUnit(ctx context.Context, id, binary, runtimeConfig, home string) error {
	if !validID(id) {
		return errors.New("invalid tunnel UUID")
	}
	if err := d.available(ctx); err != nil {
		return err
	}
	want, path, err := d.unitContents(id, binary, runtimeConfig, home)
	if err != nil {
		return err
	}
	info, inspectErr := d.inspect(ctx, id)
	if inspectErr != nil {
		return inspectErr
	}
	if info.Present {
		current, err := d.store.Read(filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path)), 32<<10)
		if err != nil {
			return err
		}
		if string(current) != string(want) {
			if info.State != "stopped" || !strings.HasPrefix(string(current), systemdMarker(d.store.Dir)) {
				return errors.New("refusing to replace an active or unmanaged systemd unit")
			}
			if err := d.store.Write(filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path)), want); err != nil {
				return err
			}
			if _, err := d.command(ctx, "daemon-reload"); err != nil {
				return errors.New("systemd unit reload failed")
			}
		}
		d.invalidate(id)
		return nil
	}
	unitRel := filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path))
	current, readErr := d.store.Read(unitRel, 32<<10)
	if readErr == nil {
		if string(current) != string(want) && !strings.HasPrefix(string(current), systemdMarker(d.store.Dir)) {
			return errors.New("refusing to take over an unmanaged systemd unit file")
		}
		if string(current) != string(want) {
			if err := d.store.Write(unitRel, want); err != nil {
				return err
			}
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	} else {
		if _, err := d.store.Mkdir(filepath.Join("systemd", d.config().Runtime.SystemdScope)); err != nil {
			return err
		}
		if err := d.store.Write(unitRel, want); err != nil {
			return err
		}
	}
	if _, err := d.command(ctx, "link", path); err != nil {
		return errors.New("systemd unit link failed")
	}
	if _, err := d.command(ctx, "daemon-reload"); err != nil {
		return errors.New("systemd unit reload failed")
	}
	d.invalidate(id)
	info, err = d.inspect(ctx, id)
	if err != nil || !info.Present {
		return errors.New("systemd did not load the managed unit")
	}
	return nil
}

func (d *systemdDriver) ValidateUnit(ctx context.Context, id, binary, runtimeConfig, home string) error {
	want, path, err := d.unitContents(id, binary, runtimeConfig, home)
	if err != nil {
		return err
	}
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if !info.Present {
		return errors.New("systemd unit is not loaded")
	}
	current, err := d.store.Read(filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path)), 32<<10)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, want) {
		return errors.New("systemd unit does not match the expected binary and configuration paths")
	}
	return nil
}

func (d *systemdDriver) Start(ctx context.Context, id, binary, runtimeConfig, home string) error {
	if err := d.ensureUnit(ctx, id, binary, runtimeConfig, home); err != nil {
		return err
	}
	unit, _ := systemdUnitName(id)
	if _, err := d.command(ctx, "start", unit); err != nil {
		d.invalidate(id)
		return errors.New("systemd failed to start the tunnel")
	}
	d.invalidate(id)
	return nil
}

func (d *systemdDriver) Stop(ctx context.Context, id string) error {
	info, err := d.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if !info.Present || info.State == "stopped" {
		return nil
	}
	unit, _ := systemdUnitName(id)
	if _, err := d.command(ctx, "stop", unit); err != nil {
		return errors.New("systemd failed to stop the tunnel")
	}
	d.invalidate(id)
	return nil
}

func (d *systemdDriver) Restart(ctx context.Context, id, binary, runtimeConfig, home string) error {
	if err := d.ensureUnit(ctx, id, binary, runtimeConfig, home); err != nil {
		return err
	}
	unit, _ := systemdUnitName(id)
	if _, err := d.command(ctx, "restart", unit); err != nil {
		d.invalidate(id)
		return errors.New("systemd failed to restart the tunnel")
	}
	d.invalidate(id)
	return nil
}

func (d *systemdDriver) SetEnabled(ctx context.Context, id, binary, runtimeConfig, home string, enabled bool) error {
	if enabled {
		if d.config().Runtime.SystemdScope == "user" {
			if err := d.requireUserLinger(ctx); err != nil {
				return err
			}
		}
		if err := d.ensureUnit(ctx, id, binary, runtimeConfig, home); err != nil {
			return err
		}
	} else {
		info, err := d.Inspect(ctx, id)
		if err != nil {
			return err
		}
		if !info.Present || !info.Enabled {
			return nil
		}
	}
	unit, _ := systemdUnitName(id)
	verb := "disable"
	if enabled {
		verb = "enable"
	}
	if _, err := d.command(ctx, verb, unit); err != nil {
		return fmt.Errorf("systemd failed to %s the tunnel", verb)
	}
	d.invalidate(id)
	return nil
}

func (d *systemdDriver) requireUserLinger(ctx context.Context) error {
	if d.loginctl == nil {
		return errors.New("loginctl runner is unavailable")
	}
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := d.loginctl(commandCtx, "show-user", strconv.Itoa(os.Getuid()), "--property=Linger", "--value")
	if err != nil || strings.TrimSpace(string(out)) != "yes" {
		return errors.New("user systemd auto-start requires lingering; configure it locally or use system scope")
	}
	return nil
}

type journalEntry struct {
	Cursor  string `json:"__CURSOR"`
	Message string `json:"MESSAGE"`
}

func validJournalCursor(cursor string) bool {
	if len(cursor) == 0 || len(cursor) > 480 {
		return false
	}
	return strings.IndexFunc(cursor, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("=,;:_-.+", r))
	}) < 0
}

func journalCursor(raw string) (string, bool) {
	if raw == emptyJournalCursor {
		return "", true
	}
	cursor, ok := strings.CutPrefix(raw, "journal:")
	return cursor, ok && validJournalCursor(cursor)
}

func parseJournalEntries(data []byte) ([]journalEntry, error) {
	entries := make([]journalEntry, 0)
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var entry journalEntry
		if err := json.Unmarshal(line, &entry); err != nil || !validJournalCursor(entry.Cursor) {
			return nil, errors.New("invalid systemd journal response")
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (d *systemdDriver) journalCommand(ctx context.Context, id string, args ...string) ([]byte, error) {
	if !d.supported {
		return nil, errors.New("systemd journal is supported only on Linux")
	}
	if d.journal == nil {
		return nil, errors.New("systemd journal reader is unavailable")
	}
	unit, err := systemdUnitName(id)
	if err != nil {
		return nil, err
	}
	scope := d.config().Runtime.SystemdScope
	unitArg := "--unit=" + unit
	if scope == "user" {
		unitArg = "--user-unit=" + unit
	} else if scope != "system" {
		return nil, errors.New("invalid systemd scope")
	}
	argv := []string{"--no-pager", "--quiet", "--output=json", unitArg}
	argv = append(argv, args...)
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return d.journal(commandCtx, argv...)
}

func (d *systemdDriver) journalSnapshot(ctx context.Context, id string, limit int, secrets []string) ([]string, string, error) {
	data, err := d.journalCommand(ctx, id, "--lines="+strconv.Itoa(limit+1))
	if err != nil {
		return nil, "", err
	}
	entries, err := parseJournalEntries(data)
	if err != nil {
		return nil, "", err
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	lines := make([]string, len(entries))
	cursor := emptyJournalCursor
	for i, entry := range entries {
		lines[i] = redactLog(entry.Message, secrets)
		cursor = "journal:" + entry.Cursor
	}
	return lines, cursor, nil
}

func (d *systemdDriver) Logs(ctx context.Context, id string, limit int, secrets []string) ([]string, string, error) {
	if limit < 1 || limit > 1000 {
		return nil, "", errors.New("log limit must be between 1 and 1000")
	}
	if !validID(id) {
		return nil, "", errors.New("invalid tunnel UUID")
	}
	return d.journalSnapshot(ctx, id, limit, secrets)
}

func (d *systemdDriver) LogsSince(ctx context.Context, id, raw string, limit int, secrets []string) ([]string, string, bool, error) {
	if limit < 1 || limit > 1000 {
		return nil, "", false, errors.New("log limit must be between 1 and 1000")
	}
	if !validID(id) {
		return nil, "", false, errors.New("invalid tunnel UUID")
	}
	cursor, valid := journalCursor(raw)
	if !valid {
		lines, next, err := d.journalSnapshot(ctx, id, limit, secrets)
		return lines, next, true, err
	}
	if cursor == "" {
		lines, next, err := d.journalSnapshot(ctx, id, limit, secrets)
		if err == nil && next == emptyJournalCursor {
			return []string{}, emptyJournalCursor, false, nil
		}
		return lines, next, true, err
	}
	data, err := d.journalCommand(ctx, id, "--after-cursor="+cursor, "--lines="+strconv.Itoa(limit+1))
	if err != nil {
		lines, next, snapshotErr := d.journalSnapshot(ctx, id, limit, secrets)
		return lines, next, true, snapshotErr
	}
	entries, err := parseJournalEntries(data)
	if err != nil {
		return nil, "", false, err
	}
	if len(entries) > limit {
		lines, next, err := d.journalSnapshot(ctx, id, limit, secrets)
		return lines, next, true, err
	}
	lines := make([]string, len(entries))
	next := raw
	for i, entry := range entries {
		lines[i] = redactLog(entry.Message, secrets)
		next = "journal:" + entry.Cursor
	}
	return lines, next, false, nil
}

func (d *systemdDriver) Remove(ctx context.Context, id string) error {
	defer d.invalidate(id)
	info, err := d.inspect(ctx, id)
	if err != nil {
		return err
	}
	path, err := d.unitPath(id)
	if err != nil {
		return err
	}
	unitRel := filepath.Join("systemd", d.config().Runtime.SystemdScope, filepath.Base(path))
	current, readErr := d.store.Read(unitRel, 32<<10)
	if errors.Is(readErr, os.ErrNotExist) {
		if info.Present {
			return errors.New("managed systemd unit file is missing")
		}
		if _, err := d.command(ctx, "daemon-reload"); err != nil {
			return errors.New("systemd reload failed after unit removal")
		}
		return nil
	}
	if readErr != nil {
		return readErr
	}
	if !strings.HasPrefix(string(current), systemdMarker(d.store.Dir)) {
		return errors.New("refusing to remove an unmanaged systemd unit file")
	}
	unit, _ := systemdUnitName(id)
	if info.Present && info.State != "stopped" {
		if _, err := d.command(ctx, "stop", unit); err != nil {
			return errors.New("systemd failed to stop the tunnel before removal")
		}
	}
	// disable also removes links created by systemctl link, even for non-enabled units.
	if info.Present {
		if _, err := d.command(ctx, "disable", unit); err != nil {
			return errors.New("systemd failed to disable the tunnel before removal")
		}
	}
	if err := d.store.Remove(unitRel); err != nil {
		return err
	}
	if _, err := d.command(ctx, "daemon-reload"); err != nil {
		return errors.New("systemd reload failed after unit removal")
	}
	return nil
}
