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
				}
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
