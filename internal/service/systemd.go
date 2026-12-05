package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

const panelUnit = "cfpanel.service"
const panelRecord = "panel-service.json"

type PanelServiceStatus struct {
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	BootReady bool   `json:"bootReady"`
	Scope     string `json:"scope,omitempty"`
	Unit      string `json:"unit,omitempty"`
	Error     string `json:"error,omitempty"`
}

type panelRegistration struct {
	Scope      string `json:"scope"`
	UnitPath   string `json:"unitPath"`
	Executable string `json:"executable"`
	DataDir    string `json:"dataDir"`
}

type PanelSystemd struct {
	mu        sync.Mutex
	dir       string
	supported bool
	scope     string
	unitPath  string
	uid       string
	run       func(context.Context, string, ...string) ([]byte, error)
}

func NewPanelSystemd(dir string) *PanelSystemd {
	m := &PanelSystemd{dir: filepath.Clean(dir), supported: runtime.GOOS == "linux", scope: "user", uid: strconv.Itoa(effectiveUID()), run: runServiceCommand}
	if effectiveUID() == 0 {
		m.scope, m.unitPath = "system", "/etc/systemd/system/"+panelUnit
	} else {
		base, err := os.UserConfigDir()
		if err == nil {
			m.unitPath = filepath.Join(base, "systemd", "user", panelUnit)
		}
		// The user manager need not inherit the installer's XDG_CONFIG_HOME.
		var saved panelRegistration
		if data, err := (&store.Store{Dir: m.dir}).Read(panelRecord, 16<<10); err == nil && json.Unmarshal(data, &saved) == nil && saved.Scope == "user" && saved.DataDir == m.dir && filepath.IsAbs(saved.UnitPath) && filepath.Base(saved.UnitPath) == panelUnit && filepath.Base(filepath.Dir(saved.UnitPath)) == "user" && filepath.Base(filepath.Dir(filepath.Dir(saved.UnitPath))) == "systemd" {
			m.unitPath = saved.UnitPath
		}
	}
	return m
}

func runServiceCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	binary, err := systemdCommandPath(name)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "SYSTEMD_PAGER=cat", "SYSTEMD_COLORS=0")
	return cmd.Output()
}

func systemdCommandPath(name string) (string, error) {
	if name != "systemctl" && name != "loginctl" {
		return "", errors.New("unsupported systemd command")
	}
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/run/current-system/sw/bin"} {
		path := filepath.Join(dir, name)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%s is unavailable in standard system paths", name)
}

func (m *PanelSystemd) command(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if name == "systemctl" {
		args = append([]string{"--no-pager", "--no-ask-password"}, args...)
		if m.scope == "user" {
			args = append([]string{"--user"}, args...)
		}
	}
	run := m.run
	if run == nil {
		run = runServiceCommand
	}
	data, err := run(ctx, name, args...)
	if err != nil {
		return data, fmt.Errorf("%s %s failed: %w", name, strings.Join(args, " "), err)
	}
	return data, nil
}

func (m *PanelSystemd) registration() (panelRegistration, error) {
	var r panelRegistration
	data, err := (&store.Store{Dir: m.dir}).Read(panelRecord, 16<<10)
	if err != nil {
		return r, err
	}
	if json.Unmarshal(data, &r) != nil || r.Scope != m.scope || r.UnitPath != m.unitPath || r.DataDir != m.dir || !filepath.IsAbs(r.Executable) {
		return r, errors.New("panel systemd registration identity mismatch")
	}
	return r, nil
}

func systemdQuote(value string) (string, error) {
	if !filepath.IsAbs(value) || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("systemd paths must be absolute and contain no control characters")
	}
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "$", "$$")
	return "\"" + value + "\"", nil
}

func panelUnitContent(r panelRegistration) ([]byte, error) {
	if r.Scope != "system" && r.Scope != "user" {
		return nil, errors.New("invalid panel systemd scope")
	}
	exe, err := systemdQuote(r.Executable)
	if err != nil {
		return nil, err
	}
	dir, err := systemdQuote(r.DataDir)
	if err != nil {
		return nil, err
	}
	target := "default.target"
	if r.Scope == "system" {
		target = "multi-user.target"
	}
	// The verified update helper owns restarts and must survive the panel exiting.
	return []byte("# Managed by CFPanel; panel service, not tunnel service\n[Unit]\nDescription=CFPanel Web Panel\nWants=network-online.target\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=" + exe + " --data-dir " + dir + " serve\nRestart=no\nKillMode=process\nTimeoutStopSec=30\nUMask=0077\n\n[Install]\nWantedBy=" + target + "\n"), nil
}

func (m *PanelSystemd) verify(r panelRegistration) error {
	want, err := panelUnitContent(r)
	if err != nil {
		return err
	}
	info, err := os.Lstat(r.UnitPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return errors.New("panel systemd unit is not a regular managed file")
	}
	data, err := os.ReadFile(r.UnitPath)
	if err != nil || !bytes.Equal(data, want) {
		return errors.New("panel systemd unit identity mismatch; refusing to modify it")
	}
	return nil
}

func (m *PanelSystemd) status(ctx context.Context) PanelServiceStatus {
	s := PanelServiceStatus{Supported: m.supported}
	if !m.supported {
		s.Error = "当前环境不支持面板 systemd 服务"
		return s
	}
	s.Scope, s.Unit = m.scope, panelUnit
	r, err := m.registration()
	if errors.Is(err, os.ErrNotExist) {
		s.Error = "尚未注册面板 systemd 服务"
		return s
	}
	if err == nil {
		err = m.verify(r)
	}
	if err != nil {
		s.Error = err.Error()
		return s
	}
	s.Installed = true
	data, err := m.command(ctx, "systemctl", "show", "--property=LoadState,UnitFileState,FragmentPath", panelUnit)
	if err != nil {
		s.Error = "无法连接 systemd 或权限不足：" + err.Error()
		return s
	}
	properties := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			properties[key] = value
		}
	}
	if properties["LoadState"] != "loaded" || properties["FragmentPath"] != m.unitPath {
		s.Error = "systemd 加载的面板服务与注册记录不一致"
		return s
	}
	s.Available = true
	s.Enabled = properties["UnitFileState"] == "enabled"
	s.BootReady = m.scope == "system"
	if m.scope == "user" {
		data, err = m.command(ctx, "loginctl", "show-user", m.uid, "--property=Linger", "--value")
		s.BootReady = err == nil && strings.TrimSpace(string(data)) == "yes"
		if !s.BootReady {
			s.Error = "用户级开机自启需要启用 linger"
		}
	}
	return s
}

func (m *PanelSystemd) Status(ctx context.Context) PanelServiceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status(ctx)
}

func (m *PanelSystemd) SetAutoStart(ctx context.Context, enabled bool) (PanelServiceStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status(ctx)
	if !s.Available {
		return s, errors.New(s.Error)
	}
	if enabled && !s.BootReady {
		if _, err := m.command(ctx, "loginctl", "--no-ask-password", "enable-linger", m.uid); err != nil {
			return s, fmt.Errorf("启用用户级开机自启失败，请在本机配置 linger：%w", err)
		}
	}
	action := "disable"
	if enabled {
		action = "enable"
	}
	if _, err := m.command(ctx, "systemctl", action, panelUnit); err != nil {
		return m.status(ctx), err
	}
	s = m.status(ctx)
	if !s.Available || s.Enabled != enabled || enabled && !s.BootReady {
		return s, errors.New("面板自启设置未通过 systemd 状态核验")
	}
	return s, nil
}

func (m *PanelSystemd) Register(ctx context.Context, executable string) error {
	if !m.supported || m.unitPath == "" {
		return errors.New("当前环境不支持面板 systemd 服务")
	}
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	r := panelRegistration{Scope: m.scope, UnitPath: m.unitPath, Executable: executable, DataDir: m.dir}
	content, err := panelUnitContent(r)
	if err != nil {
		return err
	}
	_, statErr := os.Lstat(m.unitPath)
	existing := statErr == nil
	if existing {
		if err := m.verify(r); err != nil {
			return err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if _, err := m.command(ctx, "systemctl", "show", "--property=Version"); err != nil {
		return err
	}
	s, err := store.Open(m.dir)
	if err != nil {
		return err
	}
	defer s.Close()
	if !existing {
		if err := os.MkdirAll(filepath.Dir(m.unitPath), 0755); err != nil {
			return err
		}
		f, err := os.OpenFile(m.unitPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(content)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			_ = os.Remove(m.unitPath)
			return err
		}
	}
	if err := s.WriteJSON(panelRecord, r); err != nil {
		if !existing {
			_ = os.Remove(m.unitPath)
		}
		return err
	}
	if _, err := m.command(ctx, "systemctl", "daemon-reload"); err != nil {
		if !existing {
			_ = os.Remove(m.unitPath)
			_ = s.Remove(panelRecord)
			_, _ = m.command(ctx, "systemctl", "daemon-reload")
		}
		return err
	}
	if !existing {
		_, err = m.SetAutoStart(ctx, true)
	}
	return err
}

func (m *PanelSystemd) Unregister(ctx context.Context) error {
	r, err := m.registration()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = m.verify(r)
	}
	if err != nil {
		return err
	}
	if status := m.status(ctx); !status.Available {
		return errors.New(status.Error)
	}
	if _, err := m.command(ctx, "systemctl", "disable", "--now", panelUnit); err != nil {
		return err
	}
	content, err := os.ReadFile(m.unitPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(m.unitPath)
	if err != nil {
		return err
	}
	if err := os.Remove(m.unitPath); err != nil {
		return err
	}
	if _, err := m.command(ctx, "systemctl", "daemon-reload"); err != nil {
		if restore, restoreErr := os.OpenFile(m.unitPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()); restoreErr == nil {
			_, _ = restore.Write(content)
			_ = restore.Close()
			_, _ = m.command(ctx, "systemctl", "daemon-reload")
		}
		return err
	}
	return (&store.Store{Dir: m.dir}).Remove(panelRecord)
}

func (m *PanelSystemd) control(ctx context.Context, executable, action string) (bool, error) {
	r, err := m.registration()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !m.supported {
		return true, errors.Join(err, errors.New("panel systemd registration is unavailable"))
	}
	if executable != "" {
		resolved, err := filepath.EvalSymlinks(executable)
		if err != nil || resolved != r.Executable {
			return true, errors.New("panel executable differs from its systemd registration")
		}
	}
	if err := m.verify(r); err != nil {
		return true, err
	}
	s := m.status(ctx)
	if !s.Available {
		return true, errors.New(s.Error)
	}
	_, err = m.command(ctx, "systemctl", action, panelUnit)
	return true, err
}
