package cloudflared

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

type PackageManager struct {
	Prefix string
	Run    func(context.Context, string, ...string) ([]byte, error)
	gate   chan struct{}
}

func NewPackageManager(prefix string) *PackageManager {
	return &PackageManager{Prefix: prefix, Run: packageCommand, gate: make(chan struct{}, 1)}
}

func (p *PackageManager) Binary() string { return filepath.Join(p.Prefix, "bin", "cloudflared") }

func packageCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	configurePackageCommand(cmd)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "APT_LISTCHANGES_FRONTEND=none")
	out := &boundedBuffer{Limit: 4 << 20}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("Termux package command failed; check pkg repositories and package-manager locks: %w", err)
	}
	return out.buffer.Bytes(), nil
}

func (p *PackageManager) locked(ctx context.Context, fn func() error) error {
	if !filepath.IsAbs(p.Prefix) {
		return errors.New("Termux requires an absolute PREFIX")
	}
	select {
	case p.gate <- struct{}{}:
		defer func() { <-p.gate }()
		return fn()
	case <-ctx.Done():
		return ctx.Err()
	}
}

var packageVersionPattern = regexp.MustCompile(`^(?:[0-9]+:)?(v?[0-9]+\.[0-9]+\.[0-9]+)(?:-[0-9A-Za-z.+~]+)?$`)

func packageVersion(raw string) (string, error) {
	parts := packageVersionPattern.FindStringSubmatch(raw)
	if len(raw) > 128 || len(parts) != 2 || !ValidTag(parts[1]) {
		return "", errors.New("unsupported Termux cloudflared package version")
	}
	return strings.TrimPrefix(parts[1], "v"), nil
}

func ValidPackageVersion(raw string) bool { _, err := packageVersion(raw); return err == nil }

func packageCandidate(data []byte) (string, error) {
	var candidate string
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Candidate:"); ok {
			if candidate != "" {
				return "", errors.New("ambiguous Termux package candidate")
			}
			candidate = strings.TrimSpace(value)
		}
	}
	if _, err := packageVersion(candidate); err != nil {
		return "", errors.New("cloudflared is unavailable in the configured Termux repositories")
	}
	return candidate, nil
}

func (p *PackageManager) Candidate(ctx context.Context) (candidate string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	err = p.locked(ctx, func() error {
		// Updating indexes never upgrades unrelated installed packages.
		if _, err := p.Run(ctx, filepath.Join(p.Prefix, "bin", "pkg"), "update", "-y"); err != nil {
			return err
		}
		data, err := p.Run(ctx, filepath.Join(p.Prefix, "bin", "apt-cache"), "policy", "cloudflared")
		if err != nil {
			return err
		}
		candidate, err = packageCandidate(data)
		return err
	})
	return
}

func (p *PackageManager) Install(ctx context.Context, candidate string) error {
	if _, err := packageVersion(candidate); err != nil {
		return err
	}
	return p.locked(ctx, func() error {
		_, err := p.Run(ctx, filepath.Join(p.Prefix, "bin", "pkg"), "install", "-y", "cloudflared="+candidate)
		return err
	})
}

func (p *PackageManager) Newer(ctx context.Context, candidate string, installed bool) (newer bool, err error) {
	if !installed {
		return true, nil
	}
	err = p.locked(ctx, func() error {
		current, err := p.InstalledVersion(ctx)
		if err != nil {
			return err
		}
		_, err = p.Run(ctx, filepath.Join(p.Prefix, "bin", "dpkg"), "--compare-versions", candidate, "gt", current)
		if err == nil {
			newer = true
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil
		}
		return err
	})
	return
}

func (p *PackageManager) InstalledVersion(ctx context.Context) (string, error) {
	data, err := p.Run(ctx, filepath.Join(p.Prefix, "bin", "dpkg-query"), "-W", "-f=${Version}", "cloudflared")
	if err != nil {
		return "", err
	}
	current := strings.TrimSpace(string(data))
	if !ValidPackageVersion(current) {
		return "", errors.New("cannot determine installed Termux package version")
	}
	return current, nil
}

func (m *Manager) checkPackage(ctx context.Context, tag string) (info Info, err error) {
	if tag != "" {
		return Info{}, errors.New("Termux uses the pkg candidate, not GitHub release versions")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	defer func() {
		if err != nil {
			m.mu.Lock()
			m.info.Stale, m.info.Error = true, err.Error()
			m.mu.Unlock()
			info = m.CachedInfo()
		}
	}()
	candidate, err := m.Package.Candidate(ctx)
	if err != nil {
		return Info{}, err
	}
	version, _ := packageVersion(candidate)
	s := m.Status(ctx)
	available, err := m.Package.Newer(ctx, candidate, s.Installed)
	if err != nil {
		return Info{}, err
	}
	v := Info{Current: s.CurrentVersion, Latest: version, Method: "pkg", PackageVersion: candidate, Available: available, CheckedAt: time.Now().UTC()}
	v.Installable = v.Available
	if err := m.Store.WriteJSON("updates/cloudflared/check.json", v); err != nil {
		return v, err
	}
	m.mu.Lock()
	m.info = v
	m.mu.Unlock()
	return v, nil
}

func (m *Manager) installPackage(ctx context.Context, run *tasks.Run, tag, source string, restart bool) (map[string]any, error) {
	if tag != "" && !ValidPackageVersion(tag) || source != "" && source != "direct" {
		return nil, errors.New("Termux uses pkg; GitHub version and download-source selection are unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := run.Phase("checking_package", true); err != nil {
		return nil, err
	}
	candidate, err := m.Package.Candidate(ctx)
	if err != nil {
		return nil, err
	}
	if tag != "" && candidate != tag {
		return nil, errors.New("Termux package candidate changed; check updates and confirm again")
	}
	version, _ := packageVersion(candidate)
	old := m.Status(ctx)
	newer, err := m.Package.Newer(ctx, candidate, old.Installed)
	if err != nil {
		return nil, err
	}
	if !newer {
		return nil, errors.New("installation must select a newer version")
	}
	oldPackage := ""
	if old.Installed {
		oldPackage, err = m.Package.InstalledVersion(ctx)
		if err != nil {
			return nil, err
		}
	}
	plan := BinarySwitchPlan{TaskID: run.ID(), Method: "pkg", PackageVersion: candidate, OldPackageVersion: oldPackage, HadBinary: old.Installed, OldVersion: old.CurrentVersion, NewVersion: version}
	apply := func() error {
		if err := run.Phase("installing_package", false); err != nil {
			return err
		}
		err := m.Package.Install(ctx, candidate)
		m.Invalidate()
		if err != nil {
			return err
		}
		return m.VerifySwitch(plan, true)
	}
	recoverUsable := func() error { m.Invalidate(); return m.VerifySwitch(plan, false) }
	if err := run.Phase("switching", false); err != nil {
		return nil, err
	}
	if m.SwitchRuntime != nil {
		return m.SwitchRuntime(context.WithoutCancel(ctx), run, restart, plan, apply, recoverUsable)
	}
	if err := apply(); err != nil {
		return nil, err
	}
	return map[string]any{"oldVersion": old.CurrentVersion, "newVersion": version, "installMethod": "pkg", "rolledBack": false}, nil
}
