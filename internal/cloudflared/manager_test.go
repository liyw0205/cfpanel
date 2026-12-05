package cloudflared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestBinaryInstallValidationAndRollback(t *testing.T) {
	for _, mode := range []string{"success", "wrong-digest", "no-digest", "wrong-size", "bad-platform", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			a, tm := accountFixture(t)
			m := a.Binary
			old := []byte("old binary")
			body := []byte("new binary")
			if err := m.Store.Write("bin/cloudflared", old); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(m.Binary(), 0751); err != nil {
				t.Fatal(err)
			}
			h := sha256.Sum256(body)
			digest := "sha256:" + hex.EncodeToString(h[:])
			size := int64(len(body))
			if mode == "wrong-digest" {
				digest = "sha256:" + strings.Repeat("0", 64)
			}
			if mode == "no-digest" {
				digest = ""
			}
			if mode == "wrong-size" {
				size++
			}
			var fixture *httptest.Server
			fixture = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/binary" {
					w.Write(body)
					return
				}
				json.NewEncoder(w).Encode(Release{Tag: "2026.11.2", Assets: []Asset{{Name: "fixture-binary", URL: fixture.URL + "/binary", Size: size, Digest: digest}}})
			}))
			defer fixture.Close()
			m.AssetName = "fixture-binary"
			m.Releases.APIBase = fixture.URL
			m.Releases.AllowURL = func(raw string) bool { return strings.HasPrefix(raw, fixture.URL+"/") }
			m.Inspect = func(ctx context.Context, p string) (string, Capabilities, error) {
				data, err := os.ReadFile(p)
				if err != nil {
					return "", Capabilities{}, err
				}
				if string(data) == string(old) {
					return "2026.10.0", Capabilities{}, nil
				}
				if mode == "bad-platform" || mode == "rollback" && filepath.Base(p) == "cloudflared" {
					return "", Capabilities{}, errors.New("fixture binary rejected")
				}
				return "2026.11.2", Capabilities{}, nil
			}
			m.Invalidate()
			if mode == "success" || mode == "rollback" {
				info, err := m.Check(context.Background(), "")
				if err != nil || info.Current != "2026.10.0" || !info.Installable {
					t.Fatalf("pre-install check failed: %+v error=%v", info, err)
				}
			}
			item, err := tm.Start("cloudflared.install", "cloudflared", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return m.Install(ctx, run, "", "direct", true)
			})
			if err != nil {
				t.Fatal(err)
			}
			result := awaitTask(t, tm, item.ID)
			data, err := os.ReadFile(m.Binary())
			if err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if result.State != "succeeded" || string(data) != string(body) {
					t.Fatalf("install: %+v", result)
				}
				m.Status(context.Background())
				if info := m.CachedInfo(); info.Current != "2026.11.2" || info.Available || info.Installable {
					t.Fatalf("completed install left an installable same-version cache: %+v", info)
				}
			} else {
				if result.State != "failed" || string(data) != string(old) {
					t.Fatalf("failed install changed original: %+v", result)
				}
				if mode == "rollback" {
					if result.Result["rolledBack"] != true {
						t.Fatal("rollback not recorded")
					}
					info, _ := os.Stat(m.Binary())
					if info.Mode().Perm() != 0751 {
						t.Fatal("backup permissions changed")
					}
					m.Status(context.Background())
					if info := m.CachedInfo(); info.Current != "2026.10.0" || !info.Available || !info.Installable {
						t.Fatalf("rollback cache did not reflect the restored binary: %+v", info)
					}
				}
			}
		})
	}
}

func TestCachedUpdateRequiresCurrentLocalState(t *testing.T) {
	a, _ := accountFixture(t)
	m := a.Binary
	info := Info{Current: "2026.10.0", Latest: "2026.11.2", Available: true, Installable: true, CheckedAt: time.Now()}
	if err := m.Store.WriteJSON("updates/cloudflared/check.json", info); err != nil {
		t.Fatal(err)
	}
	reloaded, err := New(m.Store, m.Config)
	if err != nil {
		t.Fatal(err)
	}
	if info := reloaded.CachedInfo(); !info.Stale || info.Installable {
		t.Fatalf("persisted update enabled installation before local inspection: %+v", info)
	}
	m.info = info
	m.Status(context.Background())
	if info := m.CachedInfo(); info.Current != "2026.11.2" || info.Available || info.Installable {
		t.Fatalf("cache did not reflect the inspected binary: %+v", info)
	}
	m.Invalidate()
	if info := m.CachedInfo(); !info.Stale || info.Installable {
		t.Fatalf("invalidated status still enables installation: %+v", info)
	}
	m.Status(context.Background())
	for _, reason := range []string{"expired", "failed", "external", "missing asset"} {
		m.info = Info{Latest: "2026.12.0", Available: true, Installable: true, CheckedAt: time.Now()}
		switch reason {
		case "expired":
			m.info.CheckedAt = time.Now().Add(-7 * 24 * time.Hour)
		case "failed":
			m.info.Error = "fixture metadata failure"
		case "external":
			m.Config = func() (c config.Config) { c = config.Default(); c.Cloudflared.BinaryMode = "external"; return }
		case "missing asset":
			m.AssetName = ""
		}
		if info := m.CachedInfo(); info.Installable {
			t.Fatalf("unusable %s check enables installation: %+v", reason, info)
		}
		m.Config = config.Default
	}
}

func TestCheckUsesLocalVersionAfterDelayedMetadata(t *testing.T) {
	for _, tag := range []string{"", "2026.12.0"} {
		t.Run("version="+tag, func(t *testing.T) {
			a, _ := accountFixture(t)
			m := a.Binary
			m.AssetName = "fixture-binary"
			m.Inspect = func(_ context.Context, p string) (string, Capabilities, error) {
				b, err := os.ReadFile(p)
				if string(b) == "new" {
					return "2026.12.0", Capabilities{}, err
				}
				return "2026.11.2", Capabilities{}, err
			}
			started, release := make(chan struct{}), make(chan struct{}, 1)
			m.Releases.Client = &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				body, _ := json.Marshal(Release{Tag: "2026.12.0", Assets: []Asset{{Name: m.AssetName, Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64)}}})
				return probeResponse(r, 200, body), nil
			})}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := make(chan Info, 1)
			go func() { info, _ := m.Check(ctx, tag); done <- info }()
			defer close(release)
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("metadata request did not start")
			}
			if err := m.Store.Write("bin/cloudflared", []byte("new")); err != nil {
				t.Fatal(err)
			}
			m.Invalidate()
			release <- struct{}{}
			select {
			case info := <-done:
				if info.Current != "2026.12.0" || info.Available || info.Installable {
					t.Fatalf("late metadata used the old local binary: %+v", info)
				}
			case <-ctx.Done():
				t.Fatal("version check did not finish")
			}
		})
	}
}

func TestDownloadCancellationPreservesBinary(t *testing.T) {
	a, tm := accountFixture(t)
	m := a.Binary
	started := make(chan struct{})
	var fixture *httptest.Server
	fixture = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/binary" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
			return
		}
		json.NewEncoder(w).Encode(Release{Tag: "2026.12.0", Assets: []Asset{{Name: "fixture", URL: fixture.URL + "/binary", Size: 100, Digest: "sha256:" + strings.Repeat("0", 64)}}})
	}))
	defer fixture.Close()
	m.AssetName = "fixture"
	m.Releases.APIBase = fixture.URL
	m.Releases.AllowURL = func(raw string) bool { return strings.HasPrefix(raw, fixture.URL+"/") }
	item, err := tm.Start("cloudflared.install", "cloudflared", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return m.Install(ctx, run, "", "direct", true)
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download not started")
	}
	if err := tm.Cancel(item.ID); err != nil {
		t.Fatal(err)
	}
	result := awaitTask(t, tm, item.ID)
	if result.State != "cancelled" {
		t.Fatalf("cancel became failure: %+v", result)
	}
	b, err := m.Store.Read("bin/cloudflared", 100)
	if err != nil || string(b) != "fixture" {
		t.Fatal("cancel changed installed binary")
	}
}
