package panelupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/downloadprobe"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tunnel"
	"golang.org/x/mod/semver"
)

const Repository = "liyw0205/cfpanel"
const maxPackageSize int64 = 128 << 20
const maxBinarySize int64 = 64 << 20
const statePath = "updates/cfpanel/state.json"
const checkPath = "updates/cfpanel/check.json"

var ErrChannelChanged = errors.New("CFPanel update channel changed; check the selected version again")

type State struct {
	ID              string     `json:"id"`
	Phase           string     `json:"phase"`
	Version         string     `json:"version,omitempty"`
	Error           string     `json:"error,omitempty"`
	StartedAt       time.Time  `json:"startedAt"`
	ChangedAt       time.Time  `json:"changedAt"`
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
	Bytes           int64      `json:"bytes"`
	Total           int64      `json:"total"`
	RecoveryPending bool       `json:"recoveryPending,omitempty"`
}

type Info struct {
	Current     string    `json:"current"`
	Latest      string    `json:"latest,omitempty"`
	Target      string    `json:"target"`
	Channel     string    `json:"channel"`
	Available   bool      `json:"available"`
	Installable bool      `json:"installable"`
	Reason      string    `json:"reason,omitempty"`
	Error       string    `json:"error,omitempty"`
	Stale       bool      `json:"stale"`
	CheckedAt   time.Time `json:"checkedAt"`
	URL         string    `json:"url,omitempty"`
}

type Asset = cloudflared.Asset
type Release = cloudflared.Release

type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"-"`
	Base string `json:"-"`
}

var sources = []Source{
	{ID: "direct", Name: "GitHub 直连"},
	{ID: "gh-proxy", Name: "gh-proxy.com", Host: "gh-proxy.com", Base: "https://gh-proxy.com/"},
	{ID: "ghfast", Name: "ghfast.top", Host: "ghfast.top", Base: "https://ghfast.top/"},
	{ID: "ghproxy-net", Name: "ghproxy.net", Host: "ghproxy.net", Base: "https://ghproxy.net/"},
	{ID: "ghproxy-icu", Name: "ghproxy.icu", Host: "ghproxy.icu", Base: "https://ghproxy.icu/"},
	{ID: "ghproxy-imciel", Name: "ghproxy.imciel.com", Host: "ghproxy.imciel.com", Base: "https://ghproxy.imciel.com/"},
}

type SnapshotFunc func() ([]tunnel.PanelRuntimeSnapshot, error)
type BusyFunc func() error

type Plan struct {
	Schema     int                           `json:"schema"`
	ID         string                        `json:"id"`
	DataDir    string                        `json:"dataDir"`
	Executable string                        `json:"executable"`
	Helper     string                        `json:"helper"`
	Staged     string                        `json:"staged"`
	OldHash    string                        `json:"oldHash"`
	NewHash    string                        `json:"newHash"`
	Version    string                        `json:"version"`
	Target     string                        `json:"target"`
	Critical   map[string]string             `json:"critical"`
	Running    []tunnel.PanelRuntimeSnapshot `json:"running"`
	DataBackup *DataBackup                   `json:"dataBackup,omitempty"`
}

type Manager struct {
	mu                sync.Mutex
	store             *store.Store
	current           string
	target            string
	executable        string
	client            *http.Client
	apiBase           string
	state             State
	info              Info
	Channel           string
	channelGeneration uint64
	Snapshot          SnapshotFunc
	CanStart          BusyFunc
	Shutdown          func()
	closing           bool
	recovering        bool
	cancel            context.CancelFunc
	wg                sync.WaitGroup
}

func Target() string {
	if runtime.GOOS == "linux" {
		return runtime.GOOS + "-" + runtime.GOARCH
	}
	return runtime.GOOS + "-" + runtime.GOARCH
}

func SupportedTarget(target string) bool { return target == "linux-amd64" || target == "linux-arm64" }
func assetName(target string) string     { return "cfpanel-" + target + ".zip" }

func Open(s *store.Store, current string) (*Manager, error) {
	if current == "" {
		return nil, errors.New("current CFPanel version is required")
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, err
	}
	m := &Manager{store: s, current: current, target: Target(), executable: executable, client: &http.Client{Timeout: 3 * time.Minute}, apiBase: "https://api.github.com/repos/" + Repository, Channel: "stable"}
	if err := s.ReadJSON(statePath, &m.state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := s.ReadJSON(checkPath, &m.info); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if m.state.Phase == "downloading" || m.state.Phase == "verifying" ||
		m.state.Phase == "restarting" && time.Since(m.state.ChangedAt) > 2*time.Minute {
		if err := m.finishLocked("interrupted", errors.New("service stopped while CFPanel update was in progress")); err != nil {
			return nil, err
		}
	}
	if m.state.Phase == "interrupted" && updateIDPattern.MatchString(m.state.ID) {
		info, err := s.Stat(filepath.Join("updates", "cfpanel", m.state.ID, "plan.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				return nil, errors.New("unsafe interrupted CFPanel update plan")
			}
			m.recovering = true
		}
	}
	return m, nil
}

func Sources() []Source { return append([]Source(nil), sources...) }

func (m *Manager) updateChannelLocked() string {
	if m.Channel == "" {
		return "auto"
	}
	return m.Channel
}

func (m *Manager) UpdateChannel() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateChannelLocked()
}

func (m *Manager) SetChannel(channel string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if channel == "" {
		channel = "auto"
	}
	if m.updateChannelLocked() != channel {
		m.channelGeneration++
		if m.info.Channel != channel {
			m.info.Stale, m.info.Installable = true, false
			m.info.CheckedAt = time.Time{}
		}
	}
	m.Channel = channel
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.state
	state.RecoveryPending = m.recovering
	return state
}
func (m *Manager) Busy() bool {
	phase := m.State().Phase
	return m.BusyPhase(phase)
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func (m *Manager) persistLocked() error { return m.store.WriteJSON(statePath, m.state) }

func (m *Manager) downloadProgress(id string, bytes, total int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.ID != id || m.state.Phase != "downloading" {
		return
	}
	// Live counters stay in memory; phase transitions persist them without per-chunk disk writes.
	m.state.Bytes, m.state.Total = max(m.state.Bytes, bytes), max(0, total)
}

type progressWriter struct {
	manager *Manager
	id      string
	bytes   int64
	total   int64
}

func (p *progressWriter) Write(data []byte) (int, error) {
	p.bytes += int64(len(data))
	p.manager.downloadProgress(p.id, p.bytes, p.total)
	return len(data), nil
}

func (m *Manager) setPhase(phase string, version string, cause error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.state
	m.state.Phase, m.state.ChangedAt = phase, time.Now().UTC()
	if version != "" {
		m.state.Version = version
	}
	m.state.Error = ""
	if cause != nil {
		m.state.Error = cause.Error()
	}
	if !m.BusyPhase(phase) {
		now := time.Now().UTC()
		m.state.FinishedAt = &now
	}
	if err := m.persistLocked(); err != nil {
		m.state = old
		return err
	}
	return nil
}

func (m *Manager) finishLocked(phase string, cause error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.state
	m.state.Phase, m.state.ChangedAt = phase, time.Now().UTC()
	m.state.Error = ""
	if cause != nil {
		m.state.Error = cause.Error()
	}
	now := time.Now().UTC()
	m.state.FinishedAt = &now
	if err := m.persistLocked(); err != nil {
		m.state = old
		return err
	}
	return nil
}

func (m *Manager) BusyPhase(phase string) bool {
	return phase == "downloading" || phase == "verifying" || phase == "restarting" || phase == "rollback" || phase == "interrupted" && m.recovering
}

func (m *Manager) Check(ctx context.Context, tag string) (Info, error) {
	m.mu.Lock()
	channel, generation := m.updateChannelLocked(), m.channelGeneration
	m.mu.Unlock()
	info := Info{Current: m.current, Target: m.target, Channel: channel, CheckedAt: time.Now().UTC()}
	if !SupportedTarget(m.target) {
		info.Reason = "CFPanel 自动更新仅提供 Linux amd64/arm64 包"
		return info, nil
	}
	release, err := m.fetchReleaseForChannel(ctx, tag, channel)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.channelGeneration != generation {
		info.Stale, info.Installable = true, false
		return info, ErrChannelChanged
	}
	if err != nil {
		if tag != "" {
			info.Error, info.Stale = err.Error(), true
			return info, err
		}
		if m.info.Channel == channel {
			info = m.info
		}
		info.Stale, info.Installable, info.Error = true, false, err.Error()
		if info.Current == "" {
			info.Current, info.Target, info.Channel, info.CheckedAt = m.current, m.target, channel, time.Now().UTC()
		}
		m.info = info
		if persistErr := m.store.WriteJSON(checkPath, info); persistErr != nil {
			return info, errors.Join(err, fmt.Errorf("persist CFPanel release check: %w", persistErr))
		}
		return info, err
	}
	info.Latest, info.URL = release.Tag, release.URL
	info.Available = !semver.IsValid(normalizeVersion(m.current)) || semver.Compare(normalizeVersion(release.Tag), normalizeVersion(m.current)) > 0
	asset, assetErr := selectAsset(release.Assets, assetName(m.target))
	if assetErr != nil {
		info.Reason = assetErr.Error()
	} else if _, err := parseDigest(asset.Digest); err != nil {
		info.Reason = err.Error()
	} else if _, err := os.Stat(filepath.Dir(m.executable)); err != nil {
		info.Reason = "当前程序目录不可访问"
	} else {
		info.Installable = info.Available
	}
	if tag == "" {
		if err := m.store.WriteJSON(checkPath, info); err != nil {
			return info, err
		}
		m.info = info
	}
	return info, nil
}

func (m *Manager) Releases(ctx context.Context) ([]Release, error) {
	return m.listReleases(ctx)
}

func (m *Manager) Install(tag, sourceID string) (State, error) {
	if tag != "" && !validVersion(tag) {
		return State{}, errors.New("invalid CFPanel release version")
	}
	if !SupportedTarget(m.target) {
		return State{}, errors.New("unsupported CFPanel update platform")
	}
	selected := "direct"
	if sourceID != "" {
		selected = sourceID
	}
	if _, err := source(selected); err != nil {
		return State{}, err
	}
	if m.CanStart != nil {
		if err := m.CanStart(); err != nil {
			return State{}, err
		}
	}
	m.mu.Lock()
	if m.closing || m.BusyPhase(m.state.Phase) {
		state := m.state
		m.mu.Unlock()
		return state, errors.New("a CFPanel update is already running or the service is shutting down")
	}
	old := m.state
	if err := m.archiveStateLocked(); err != nil {
		m.mu.Unlock()
		return old, fmt.Errorf("save CFPanel update history: %w", err)
	}
	now := time.Now().UTC()
	m.state = State{ID: store.Secret()[:24], Phase: "downloading", StartedAt: now, ChangedAt: now}
	if err := m.persistLocked(); err != nil {
		m.state = old
		m.mu.Unlock()
		return old, err
	}
	state := m.state
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		defer cancel()
		if err := m.prepare(ctx, state.ID, tag, selected); err != nil {
			_ = m.setPhase("failed", "", err)
		}
	}()
	return state, nil
}

func (m *Manager) prepare(ctx context.Context, id, tag, sourceID string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	release, err := m.fetchRelease(ctx, tag)
	if err != nil {
		return err
	}
	if semver.IsValid(normalizeVersion(m.current)) && semver.Compare(normalizeVersion(release.Tag), normalizeVersion(m.current)) <= 0 {
		return errors.New("CFPanel update does not accept the current or an older version")
	}
	if err := m.setPhase("downloading", release.Tag, nil); err != nil {
		return err
	}
	asset, err := selectAsset(release.Assets, assetName(m.target))
	if err != nil {
		return err
	}
	wantDigest, err := parseDigest(asset.Digest)
	if err != nil {
		return err
	}
	dir, err := m.store.Mkdir("updates/cfpanel/" + id)
	if err != nil {
		return err
	}
	archivePath := filepath.Join(dir, "release.zip")
	resp, err := m.request(ctx, http.MethodGet, asset.URL, sourceID)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxPackageSize {
		return fmt.Errorf("CFPanel package download returned HTTP %d or exceeded its limit", resp.StatusCode)
	}
	f, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	total := asset.Size
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	m.downloadProgress(id, 0, total)
	progress := &progressWriter{manager: m, id: id, total: total}
	n, copyErr := io.Copy(io.MultiWriter(f, h, progress), io.LimitReader(resp.Body, maxPackageSize+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || n > maxPackageSize {
		return errors.Join(copyErr, syncErr, closeErr, errors.New("CFPanel package download was incomplete or too large"))
	}
	if hex.EncodeToString(h.Sum(nil)) != wantDigest {
		return errors.New("CFPanel package SHA-256 digest mismatch")
	}
	if err := m.setPhase("verifying", release.Tag, nil); err != nil {
		return err
	}
	staged, err := extractPackage(archivePath, dir, release.Tag)
	if err != nil {
		return err
	}
	oldHash, err := hashFile(m.executable, maxBinarySize)
	if err != nil {
		return err
	}
	newHash, err := hashFile(staged, maxBinarySize)
	if err != nil {
		return err
	}
	running := []tunnel.PanelRuntimeSnapshot{}
	if m.Snapshot != nil {
		running, err = m.Snapshot()
		if err != nil {
			return err
		}
	}
	critical, err := persistentIdentity(m.store)
	if err != nil {
		return err
	}
	helper := filepath.Join(dir, "helper")
	if err := copyFile(m.executable, helper, 0700); err != nil {
		return err
	}
	plan := Plan{Schema: 2, ID: id, DataDir: m.store.Dir, Executable: m.executable, Helper: helper, Staged: staged, OldHash: oldHash, NewHash: newHash, Version: release.Tag, Target: m.target, Critical: critical, Running: running}
	if err := writePlan(m.store, plan); err != nil {
		return err
	}
	if err := m.setPhase("restarting", release.Tag, nil); err != nil {
		return err
	}
	cmd := exec.Command(helper, "__update-helper", id)
	cmd.Env = append(os.Environ(), "CFPANEL_UPDATE_DIR="+m.store.Dir)
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = detachedAttributes()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	if m.Shutdown != nil {
		m.Shutdown()
	}
	return nil
}

func (m *Manager) Finish(id string, tunnels *tunnel.Manager) error {
	m.mu.Lock()
	if m.state.ID != id || m.state.Phase != "restarting" && m.state.Phase != "interrupted" {
		m.mu.Unlock()
		return errors.New("CFPanel update identity or state changed")
	}
	m.mu.Unlock()
	plan, err := readPlanForTarget(m.store.Dir, id, m.target)
	if err != nil {
		return err
	}
	currentHash, err := hashFile(m.executable, maxBinarySize)
	if err != nil || currentHash != plan.NewHash || m.current != plan.Version {
		return errors.New("running CFPanel binary does not match the verified update plan")
	}
	if err := criticalMatches(plan.Critical, m.store); err != nil {
		return err
	}
	if plan.Schema == 2 {
		if err := verifyData(m.store, plan); err != nil {
			return err
		}
	}
	// Older helpers may only probe API health; enforce UI health at the commit gate too.
	client, err := service.Connect(m.store.Dir)
	if err != nil {
		return err
	}
	if err := verifyNewService(client, plan); err != nil {
		return err
	}
	if err := tunnels.CompletePanelUpdateRestore(id); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return m.setPhase("succeeded", "", nil)
}

func startupAction(state State, plan Plan, currentHash, currentVersion string) (string, error) {
	if state.ID != plan.ID {
		return "", errors.New("CFPanel update recovery identity changed during startup")
	}
	if state.Phase != "restarting" && state.Phase != "interrupted" && state.Phase != "rollback" && state.Phase != "rolled_back" {
		return "", errors.New("CFPanel update is not awaiting startup recovery")
	}
	if currentHash == plan.NewHash && currentVersion == plan.Version {
		if state.Phase == "restarting" || state.Phase == "interrupted" {
			return "commit", nil
		}
		return "", errors.New("CFPanel update rollback is pending; refusing to confirm the new binary")
	}
	if currentHash == plan.OldHash {
		return "rollback", nil
	}
	return "", errors.New("running CFPanel binary matches neither side of the update plan")
}

func dispatchInterruptedRollback(s *store.Store, state State, plan Plan, currentHash, currentVersion string, start func(string, string, string) error, shutdown func()) (bool, error) {
	if state.Phase != "rollback" || currentHash == plan.OldHash {
		return false, nil
	}
	if state.ID != plan.ID {
		return false, errors.New("CFPanel rollback recovery identity changed during startup")
	}
	if currentHash != plan.NewHash || currentVersion != plan.Version {
		return false, errors.New("CFPanel rollback intent does not match the running executable")
	}
	if shutdown == nil {
		return false, errors.New("CFPanel rollback recovery cannot stop the current service")
	}
	helper := plan.Executable
	if plan.Schema == 2 {
		if err := verifyData(s, plan); err != nil {
			return false, err
		}
		if err := verifyHelperIdentityAt(plan.Helper, plan); err != nil {
			return false, err
		}
		helper = plan.Helper
	} else if err := criticalMatches(plan.Critical, s); err != nil {
		return false, err
	}
	backupHash, err := hashFile(plan.Executable+".previous-"+plan.ID, maxBinarySize)
	if err != nil || backupHash != plan.OldHash {
		return false, errors.New("verified previous CFPanel executable is unavailable for rollback")
	}
	if start == nil {
		return false, errors.New("CFPanel rollback helper launcher is unavailable")
	}
	if err := start(helper, s.Dir, plan.ID); err != nil {
		return false, fmt.Errorf("start CFPanel rollback recovery helper: %w", err)
	}
	shutdown()
	return true, nil
}

func launchRollbackHelper(executable, dataDir, id string) error {
	cmd := exec.Command(executable, "__update-rollback", id)
	cmd.Env = append(os.Environ(), "CFPANEL_UPDATE_DIR="+dataDir)
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = detachedAttributes()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func (m *Manager) ServiceStarted(id string, tunnels *tunnel.Manager) error {
	if id == "" {
		return nil
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if client, err := service.Connect(m.store.Dir); err == nil {
			transport := &http.Transport{Proxy: nil}
			health := &http.Client{Timeout: time.Second, Transport: transport}
			resp, readyErr := health.Get("http://" + client.Instance.Address + "/readyz")
			if readyErr == nil {
				resp.Body.Close()
				transport.CloseIdleConnections()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			transport.CloseIdleConnections()
		}
		if time.Now().After(deadline) {
			err := errors.New("local status and readiness endpoints did not respond")
			return fmt.Errorf("CFPanel did not become locally reachable after update recovery: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	state := m.State()
	if state.ID != id {
		return errors.New("CFPanel update recovery identity changed during startup")
	}
	if state.Phase == "succeeded" {
		return nil
	}
	plan, err := readPlan(m.store.Dir, id)
	if err != nil {
		return err
	}
	if plan.Schema == 2 {
		stopping, err := waitForReplacementHelper(m.store, plan)
		if err != nil {
			return err
		}
		if stopping {
			return nil
		}
		m.mu.Lock()
		err = m.store.ReadJSON(statePath, &state)
		if err == nil {
			m.state = state
		}
		m.mu.Unlock()
		if err != nil {
			return err
		}
		if state.ID != id {
			return errors.New("CFPanel update state changed while waiting for its helper")
		}
		if state.Phase == "succeeded" {
			return nil
		}
	}
	currentHash, err := hashFile(m.executable, maxBinarySize)
	if err != nil {
		return err
	}
	dispatched, err := dispatchInterruptedRollback(m.store, state, plan, currentHash, m.current, launchRollbackHelper, m.Shutdown)
	if err != nil {
		return err
	}
	if dispatched {
		return nil
	}
	action, err := startupAction(state, plan, currentHash, m.current)
	if err != nil {
		return err
	}
	if action == "commit" {
		client, err := service.Connect(m.store.Dir)
		if err != nil {
			return err
		}
		if err := verifyNewService(client, plan); err != nil {
			return err
		}
		return m.Finish(id, tunnels)
	}
	if err := criticalMatches(plan.Critical, m.store); err != nil {
		return err
	}
	if state.Phase != "rolled_back" {
		if err := m.finishLocked("rolled_back", errors.New("helper did not complete the binary switch; old CFPanel remains installed")); err != nil {
			return err
		}
	}
	if err := tunnels.CompletePanelUpdateRestore(id); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (m *Manager) PendingRuntime() (string, []tunnel.PanelRuntimeSnapshot, bool, error) {
	state := m.State()
	if state.Phase != "restarting" && state.Phase != "interrupted" && state.Phase != "rollback" && state.Phase != "rolled_back" {
		return "", nil, false, nil
	}
	if state.Phase == "rolled_back" {
		pending, err := pendingRollbackRuntime(m.store, state)
		if err != nil || !pending {
			return "", nil, false, err
		}
	}
	plan, err := readPlan(m.store.Dir, state.ID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, false, nil
		}
		return "", nil, false, err
	}
	if err := validateRuntimeRecoveryPlan(m.store, plan, m.executable, m.current); err != nil {
		return "", nil, false, err
	}
	return plan.ID, plan.Running, true, nil
}

func validateRuntimeRecoveryPlan(s *store.Store, plan Plan, executable, version string) error {
	if executable != plan.Executable {
		return errors.New("CFPanel runtime recovery executable path does not match its update plan")
	}
	currentHash, err := hashFile(executable, maxBinarySize)
	if err != nil {
		return err
	}
	if currentHash != plan.OldHash && (currentHash != plan.NewHash || version != plan.Version) {
		return errors.New("CFPanel runtime recovery binary matches neither verified side of its update plan")
	}
	return criticalMatches(plan.Critical, s)
}

func (m *Manager) Request(ctx context.Context, method, raw, sourceID string) (*http.Response, error) {
	return m.request(ctx, method, raw, sourceID)
}

func (m *Manager) TestSource(ctx context.Context, sourceID, tag string) (result cloudflared.SourceTest) {
	start := time.Now()
	defer func() { result.LatencyMs = time.Since(start).Milliseconds() }()
	result.ID = sourceID
	if err := ValidateSource(sourceID); err != nil {
		result.Error = err.Error()
		return result
	}
	if result.ID == "" {
		result.ID = "direct"
	}
	if tag != "" && !validVersion(tag) {
		result.Error = "invalid CFPanel release version"
		return result
	}
	if !SupportedTarget(m.target) {
		result.Error = "unsupported_platform: CFPanel automatic updates require Linux amd64/arm64"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	release, err := m.fetchRelease(ctx, tag)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Version = release.Tag
	asset, err := selectAsset(release.Assets, assetName(m.target))
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Asset = asset.Name
	if _, err := parseDigest(asset.Digest); err != nil {
		result.Error = err.Error()
		return result
	}
	resp, err := m.requestWithHeaders(ctx, http.MethodGet, asset.URL, sourceID, downloadprobe.Headers(asset.Size))
	if err == nil {
		result.Bytes, err = downloadprobe.Read(resp, asset.Size, "zip")
	}
	result.OK = err == nil
	if err != nil {
		result.Error = err.Error()
	}
	return result
}

func (m *Manager) CheckIntervalDue(hours int) bool {
	if hours < 1 {
		hours = 24
	}
	m.mu.Lock()
	checked := m.info.CheckedAt
	channelChanged := m.info.Channel != m.updateChannelLocked()
	m.mu.Unlock()
	return channelChanged || checked.IsZero() || time.Since(checked) > time.Duration(hours)*time.Hour
}

func (m *Manager) CachedInfo() Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.info
	if info.Channel != m.updateChannelLocked() || info.CheckedAt.IsZero() || time.Since(info.CheckedAt) > 24*time.Hour {
		info.Stale = true
	}
	if info.Stale {
		info.Installable = false
	}
	return info
}

func (m *Manager) ReleasesForUI(ctx context.Context) ([]map[string]any, error) {
	releases, err := m.Releases(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(releases))
	for _, release := range releases {
		items = append(items, map[string]any{"tag_name": release.Tag, "html_url": release.URL, "body": release.Body, "published_at": release.PublishedAt})
	}
	return items, nil
}
