package panelupdate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func channelFixture(t *testing.T) *Manager {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	m := &Manager{store: s, current: "v0.1.0", target: "linux-arm64", executable: filepath.Join(s.Dir, "cfpanel"), apiBase: "https://api.github.com/repos/" + Repository, Channel: "stable"}
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		asset := Asset{Name: "cfpanel-linux-arm64.zip", Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64)}
		release := Release{Tag: "v0.2.0", Assets: []Asset{asset}}
		var body []byte
		if r.URL.Path == "/repos/"+Repository+"/releases/latest" {
			body, _ = json.Marshal(release)
		} else if r.URL.Path == "/repos/"+Repository+"/releases" && r.URL.Query().Get("per_page") == "20" && r.URL.Query().Get("page") == "1" {
			release.Tag, release.Prerelease = "v0.3.0-rc.1", true
			body, _ = json.Marshal([]Release{release})
		} else {
			return response(r, 404, nil), nil
		}
		return response(r, 200, body), nil
	})}
	return m
}

func TestChangingChannelInvalidatesCacheAndUsesNewChannelImmediately(t *testing.T) {
	m := channelFixture(t)
	info, err := m.Check(context.Background(), "")
	if err != nil || info.Latest != "v0.2.0" || info.Channel != "stable" || m.CheckIntervalDue(24) {
		t.Fatalf("stable check %+v: %v", info, err)
	}
	m.SetChannel("prerelease")
	if info := m.CachedInfo(); !info.Stale || info.Installable || !m.CheckIntervalDue(24) {
		t.Fatalf("old channel cache remained usable: %+v", info)
	}
	info, err = m.Check(context.Background(), "")
	if err != nil || info.Latest != "v0.3.0-rc.1" || info.Channel != "prerelease" || info.Stale || m.CheckIntervalDue(24) {
		t.Fatalf("prerelease check %+v: %v", info, err)
	}
	var persisted Info
	if err := m.store.ReadJSON(checkPath, &persisted); err != nil || persisted.Channel != "prerelease" {
		t.Fatalf("channel not persisted in cache: %+v %v", persisted, err)
	}
	m.SetChannel("stable")
	if !m.CachedInfo().Stale || !m.CheckIntervalDue(24) {
		t.Fatal("persisted prerelease cache was accepted for stable channel")
	}
}

func TestOldChannelCheckCannotOverwriteCacheAfterConfigurationChange(t *testing.T) {
	for _, scenario := range []struct {
		name                   string
		returnToOriginal, fail bool
	}{{"changed", false, false}, {"round_trip", true, false}, {"failed_round_trip", true, true}} {
		t.Run(scenario.name, func(t *testing.T) {
			m := channelFixture(t)
			if _, err := m.Check(context.Background(), ""); err != nil {
				t.Fatal(err)
			}
			transport := m.client.Transport
			started, permit := make(chan struct{}), make(chan struct{})
			defer func() {
				select {
				case <-permit:
				default:
					close(permit)
				}
			}()
			m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				close(started)
				select {
				case <-permit:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				if scenario.fail {
					return response(r, 404, nil), nil
				}
				return transport.RoundTrip(r)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			finished := make(chan error, 1)
			go func() { _, err := m.Check(ctx, ""); finished <- err }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("check did not start")
			}
			m.SetChannel("prerelease")
			if scenario.returnToOriginal {
				m.SetChannel("stable")
			}
			close(permit)
			if err := <-finished; !errors.Is(err, ErrChannelChanged) {
				t.Fatalf("stale channel result accepted: %v", err)
			}
			if info := m.CachedInfo(); !info.Stale || info.Channel != "stable" || info.Installable {
				t.Fatalf("old request refreshed cache: %+v", info)
			}
			m.client.Transport = transport
			m.SetChannel("prerelease")
			if info, err := m.Check(context.Background(), ""); err != nil || info.Channel != "prerelease" {
				t.Fatalf("next check failed: %+v %v", info, err)
			}
		})
	}
}

func TestOpeningManagerKeepsMatchingPersistedChannelCache(t *testing.T) {
	for _, channel := range []string{"stable", "prerelease", "auto"} {
		t.Run(channel, func(t *testing.T) {
			m := channelFixture(t)
			cached := Info{Current: m.current, Target: m.target, Channel: channel, Latest: "v0.2.0", CheckedAt: time.Now().UTC(), Available: true, Installable: true}
			if err := m.store.WriteJSON(checkPath, cached); err != nil {
				t.Fatal(err)
			}
			opened, err := Open(m.store, m.current)
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			opened.SetChannel(channel)
			if info := opened.CachedInfo(); info.Stale || !info.Installable || opened.CheckIntervalDue(24) {
				t.Fatalf("matching persisted cache discarded: %+v", info)
			}
		})
	}
}

func TestExplicitVersionFailureDoesNotPoisonDefaultChannelCache(t *testing.T) {
	m := channelFixture(t)
	if _, err := m.Check(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	before := m.CachedInfo()
	if _, err := m.Check(context.Background(), "v99.0.0"); err == nil {
		t.Fatal("missing explicit release accepted")
	}
	if after := m.CachedInfo(); after != before {
		t.Fatalf("selected release failure changed default cache: before %+v, after %+v", before, after)
	}
}
