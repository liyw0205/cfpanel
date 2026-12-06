package cloudflared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type Info struct {
	Current        string    `json:"current"`
	Latest         string    `json:"latest"`
	Available      bool      `json:"available"`
	Installable    bool      `json:"installable"`
	Reason         string    `json:"reason,omitempty"`
	URL            string    `json:"url,omitempty"`
	CheckedAt      time.Time `json:"checkedAt"`
	Stale          bool      `json:"stale"`
	Error          string    `json:"error,omitempty"`
	Method         string    `json:"method,omitempty"`
	PackageVersion string    `json:"packageVersion,omitempty"`
}
type Manager struct {
	Store           *store.Store
	Config          func() config.Config
	Releases        ReleaseClient
	Inspect         func(context.Context, string) (string, Capabilities, error)
	Execute         ExecuteFunc
	AssetName       string
	Package         *PackageManager
	BeforeInstall   func() error
	RequiresIngress func() bool
	SwitchRuntime   func(context.Context, *tasks.Run, bool, BinarySwitchPlan, func() error, func() error) (map[string]any, error)
	mu              sync.Mutex
	status          Status
	statusAt        time.Time
	info            Info
}

func New(s *store.Store, cfg func() config.Config) (*Manager, error) {
	m := &Manager{Store: s, Config: cfg, Inspect: InspectBinary, Execute: Execute, AssetName: NativeAsset()}
	if runtime.GOOS == "android" && filepath.IsAbs(os.Getenv("PREFIX")) {
		m.Package = NewPackageManager(os.Getenv("PREFIX"))
	}
	if err := s.ReadJSON("updates/cloudflared/check.json", &m.info); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return m, nil
}
func (m *Manager) Binary() string {
	c := m.Config().Cloudflared
	if c.BinaryMode == "external" {
		return c.ExternalPath
	}
	if m.Package != nil {
		return m.Package.Binary()
	}
	return m.Store.Path(filepath.Join("bin", managedName()))
}
func (m *Manager) InstallMethod() string {
	if m.Config().Cloudflared.BinaryMode == "external" {
		return "external"
	}
	if m.Package != nil {
		return "pkg"
	}
	return "github"
}
func (m *Manager) CanManage() bool { return m.AssetName != "" || m.Package != nil }
func (m *Manager) Invalidate() {
	m.mu.Lock()
	m.statusAt = time.Time{}
	if m.info.Method == "pkg" {
		m.info.Stale = true
	}
	m.mu.Unlock()
}
func (m *Manager) Status(ctx context.Context) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.statusAt.IsZero() && time.Since(m.statusAt) < 5*time.Second {
		return m.status
	}
	s := Status{Platform: runtime.GOOS + "/" + runtime.GOARCH, BinaryMode: m.Config().Cloudflared.BinaryMode, InstallMethod: m.InstallMethod()}
	if _, err := os.Lstat(m.Binary()); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.Error = "cannot inspect cloudflared file"
		}
	} else {
		s.Installed = true
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		version, caps, err := m.Inspect(ctx, m.Binary())
		s.CurrentVersion = version
		s.Capabilities = caps
		s.Usable = err == nil
		if err != nil {
			s.Error = err.Error()
		}
	}
	m.status = s
	m.statusAt = time.Now()
	return s
}
func (m *Manager) CachedInfo() Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.info
	checkedCurrent := v.Current
	v.Current = m.status.CurrentVersion
	v.Stale = v.Stale || v.Error != "" || m.statusAt.IsZero() || v.CheckedAt.IsZero() || time.Since(v.CheckedAt) > time.Duration(m.Config().Cloudflared.CheckIntervalHours)*time.Hour
	if v.Method == "pkg" {
		v.Available = v.Available && v.Current == checkedCurrent
	} else {
		v.Available = ValidTag(v.Latest) && (v.Current == "" || Compare(v.Latest, v.Current) > 0)
	}
	methodMatches := (v.Method == "pkg") == (m.InstallMethod() == "pkg")
	v.Installable = v.Available && !v.Stale && v.Error == "" && v.Reason == "" && methodMatches && m.CanManage() && m.Config().Cloudflared.BinaryMode == "managed"
	return v
}
func selectAsset(r Release, name string) (Asset, error) {
	var found *Asset
	for _, a := range r.Assets {
		if a.Name == name {
			if found != nil {
				return Asset{}, errors.New("duplicate platform asset")
			}
			copy := a
			found = &copy
		}
	}
	if found == nil {
		return Asset{}, errors.New("no official binary for this platform")
	}
	if found.Size <= 0 || found.Size > MaxBinarySize {
		return Asset{}, errors.New("invalid asset size")
	}
	return *found, nil
}
func assetDigest(a Asset) (string, error) {
	if !strings.HasPrefix(a.Digest, "sha256:") {
		return "", errors.New("integrity_unavailable: official SHA-256 digest is missing")
	}
	h := strings.TrimPrefix(a.Digest, "sha256:")
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != sha256.Size {
		return "", errors.New("invalid official SHA-256 digest")
	}
	return strings.ToLower(h), nil
}

func (m *Manager) Check(ctx context.Context, tag string) (Info, error) {
	if m.InstallMethod() == "pkg" {
		return m.checkPackage(ctx, tag)
	}
	s := m.Status(ctx)
	r, err := m.Releases.Fetch(ctx, tag)
	if err != nil {
		m.mu.Lock()
		v := m.info
		v.Stale = true
		v.Error = err.Error()
		m.info = v
		m.mu.Unlock()
		return m.CachedInfo(), err
	}
	s = m.Status(ctx)
	v := Info{Current: s.CurrentVersion, Latest: r.Tag, Available: s.CurrentVersion == "" || Compare(r.Tag, s.CurrentVersion) > 0, URL: r.URL, CheckedAt: time.Now().UTC()}
	if m.AssetName == "" {
		v.Reason = "unsupported_platform: no official binary for this host"
	} else if s.BinaryMode == "external" {
		v.Reason = "external binary is read-only; switch to managed mode locally before installing"
	} else if a, err := selectAsset(r, m.AssetName); err != nil {
		v.Reason = err.Error()
	} else if _, err := assetDigest(a); err != nil {
		v.Reason = err.Error()
	} else {
		v.Installable = v.Available
	}
	if tag == "" {
		if err := m.Store.WriteJSON("updates/cloudflared/check.json", v); err != nil {
			return v, err
		}
		m.mu.Lock()
		m.info = v
		m.mu.Unlock()
	}
	return v, nil
}

func (m *Manager) TestSource(ctx context.Context, sourceID, tag string) (result SourceTest) {
	start := time.Now()
	defer func() { result.LatencyMs = time.Since(start).Milliseconds() }()
	result.ID = sourceID
	if result.ID == "" {
		result.ID = "direct"
	}
	if err := ValidateSource(sourceID); err != nil {
		result.Error = err.Error()
		return result
	}
	if tag != "" && !ValidTag(tag) {
		result.Error = "invalid release version"
		return result
	}
	if m.AssetName == "" {
		result.Error = "unsupported_platform: no official installable asset for this host"
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	release, err := m.Releases.Fetch(ctx, tag)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Version = release.Tag
	asset, err := selectAsset(release, m.AssetName)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Asset = asset.Name
	if _, err := assetDigest(asset); err != nil {
		result.Error = err.Error()
		return result
	}
	result = m.Releases.Test(ctx, sourceID, asset)
	result.Version = release.Tag
	return result
}

type progressWriter struct {
	run          *tasks.Run
	bytes, total int64
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.bytes += int64(len(p))
	w.run.Progress(w.bytes, w.total)
	return len(p), nil
}

func (m *Manager) Install(ctx context.Context, run *tasks.Run, tag, sourceID string, restartRunning bool) (map[string]any, error) {
	if m.BeforeInstall != nil {
		if err := m.BeforeInstall(); err != nil {
			return nil, err
		}
	}
	if m.InstallMethod() == "pkg" {
		return m.installPackage(ctx, run, tag, sourceID, restartRunning)
	}
	if m.AssetName == "" {
		return nil, errors.New("unsupported_platform: no official binary for this host")
	}
	if m.Config().Cloudflared.BinaryMode != "managed" {
		return nil, errors.New("external binary cannot be overwritten")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	r, err := m.Releases.Fetch(ctx, tag)
	if err != nil {
		return nil, err
	}
	a, err := selectAsset(r, m.AssetName)
	if err != nil {
		return nil, err
	}
	want, err := assetDigest(a)
	if err != nil {
		return nil, err
	}
	old := m.Status(ctx)
	if old.CurrentVersion != "" && Compare(r.Tag, old.CurrentVersion) <= 0 {
		return nil, errors.New("installation must select a newer version")
	}
	dir, err := m.Store.Mkdir("updates/cloudflared/" + run.ID())
	if err != nil {
		return nil, err
	}
	defer m.Store.RemoveTree("updates/cloudflared/" + run.ID())
	staged := filepath.Join(dir, "download")
	if runtime.GOOS == "windows" {
		staged += ".exe"
	}
	if err := run.Phase("downloading", true); err != nil {
		return nil, err
	}
	resp, err := m.Releases.request(ctx, "GET", a.URL, sourceID)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("binary download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxBinarySize {
		return nil, errors.New("binary download exceeds size limit")
	}
	f, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	p := &progressWriter{run: run, total: a.Size}
	n, copyErr := io.Copy(io.MultiWriter(f, h, p), io.LimitReader(resp.Body, MaxBinarySize+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("binary download interrupted")
	}
	if syncErr != nil {
		return nil, syncErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if n > MaxBinarySize || n != a.Size {
		return nil, errors.New("binary download size mismatch")
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return nil, errors.New("binary SHA-256 mismatch")
	}
	if err := run.Phase("verifying", true); err != nil {
		return nil, err
	}
	if err := os.Chmod(staged, 0755); err != nil {
		return nil, err
	}
	version, capabilities, err := m.Inspect(ctx, staged)
	if err != nil {
		return nil, err
	}
	if m.RequiresIngress != nil && m.RequiresIngress() && !capabilities.Ingress {
		return nil, errors.New("downloaded cloudflared does not support ingress required by a managed tunnel")
	}
	if Compare(version, r.Tag) != 0 {
		return nil, errors.New("downloaded binary version does not match release")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	binDir, err := m.Store.Mkdir("bin")
	if err != nil {
		return nil, err
	}
	target := filepath.Join(binDir, managedName())
	backup := filepath.Join(binDir, previousName())
	plan := BinarySwitchPlan{TaskID: run.ID(), HadBinary: old.Installed, OldVersion: old.CurrentVersion, NewVersion: r.Tag, NewDigest: want}
	if old.Installed {
		plan.OldDigest, err = binaryDigest(target)
		if err != nil {
			return nil, err
		}
		if err := m.Store.Remove(filepath.Join("bin", previousName())); err != nil {
			return nil, err
		}
		if err := copyBinary(target, backup); err != nil {
			return nil, err
		}
		digest, err := binaryDigest(backup)
		if err != nil {
			return nil, err
		}
		if digest != plan.OldDigest {
			return nil, errors.New("previous binary backup integrity mismatch")
		}
		if err := store.SyncDirectory(binDir); err != nil {
			return nil, err
		}
	}
	result := map[string]any{"oldVersion": old.CurrentVersion, "newVersion": r.Tag, "rolledBack": false}
	replaced := false
	apply := func() error {
		if err := replaceBinary(staged, target); err != nil {
			return err
		}
		replaced = true
		m.Invalidate()
		if err := store.SyncDirectory(binDir); err != nil {
			return err
		}
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		version, _, err := m.Inspect(checkCtx, target)
		if err != nil {
			return err
		}
		if Compare(version, r.Tag) != 0 {
			return errors.New("installed binary version mismatch")
		}
		return nil
	}
	rollback := func() error {
		if !replaced {
			return nil
		}
		if err := m.RollbackSwitch(plan); err != nil {
			return err
		}
		result["rolledBack"] = true
		return nil
	}
	if err := run.Phase("switching", false); err != nil {
		return nil, err
	}
	if m.SwitchRuntime != nil {
		changes, switchErr := m.SwitchRuntime(context.WithoutCancel(ctx), run, restartRunning, plan, apply, rollback)
		for key, value := range changes {
			result[key] = value
		}
		var partial *tasks.PartialError
		if errors.As(switchErr, &partial) {
			return result, tasks.Partial(switchErr, result)
		}
		return result, switchErr
	}
	if err := apply(); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			return result, tasks.Partial(errors.Join(err, rollbackErr), result)
		}
		return result, errors.New("new binary failed verification; previous state restored")
	}
	return result, nil
}

func copyBinary(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("refusing to back up a non-regular binary")
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if err := dst.Chmod(info.Mode().Perm()); err != nil {
		dst.Close()
		return err
	}
	n, err := io.Copy(dst, io.LimitReader(src, MaxBinarySize+1))
	if err == nil && n > MaxBinarySize {
		err = errors.New("old binary exceeds size limit")
	}
	if err == nil {
		err = dst.Sync()
	}
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	return closeErr
}
