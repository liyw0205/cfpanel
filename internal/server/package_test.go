package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestTermuxPackageAPIAuthenticationAndInstallation(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	p := cloudflared.NewPackageManager(t.TempDir())
	if err := os.Mkdir(filepath.Dir(p.Binary()), 0700); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Package, a.Cloudflared.AssetName = p, ""
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{}, nil
	}
	a.Cloudflared.Releases.Client = &http.Client{Transport: sourceTransport(func(*http.Request) (*http.Response, error) {
		t.Error("pkg mode reached GitHub")
		return nil, errors.New("unexpected GitHub request")
	})}
	p.Run = func(_ context.Context, path string, args ...string) ([]byte, error) {
		switch filepath.Base(path) {
		case "apt-cache":
			return []byte("Candidate: 2026.12.0-1"), nil
		case "dpkg-query":
			return []byte("2026.12.0-1"), nil
		case "pkg":
			if args[0] == "update" {
				return nil, nil
			}
			return nil, os.WriteFile(p.Binary(), []byte("fixture"), 0700)
		default:
			t.Error("unexpected command")
			return nil, errors.New("unexpected command")
		}
	}
	for _, test := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/cloudflared/releases", "", 422},
		{"POST", "/api/cloudflared/install", `{"version":"2026.12.0","source":"direct"}`, 400},
		{"POST", "/api/cloudflared/install", `{"source":"ghfast"}`, 400},
		{"POST", "/api/cloudflared/install", `{"packageVersion":"x;cmd"}`, 400},
	} {
		if w := call(s, test.method, test.path, test.body, cookie, csrf, ""); w.Code != test.want {
			t.Fatalf("pkg gate %s: %d %s", test.path, w.Code, w.Body)
		}
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("invalid pkg requests created tasks")
	}
	if w := call(s, "POST", "/api/cloudflared/install", `{}`, nil, "", ""); w.Code != 401 {
		t.Fatal("anonymous package installation accepted")
	}
	if w := call(s, "POST", "/api/cloudflared/install", `{}`, cookie, "", ""); w.Code != 403 {
		t.Fatal("package installation without CSRF accepted")
	}
	w := call(s, "GET", "/api/cloudflared/update", "", cookie, "", "")
	if w.Code != 200 {
		t.Fatalf("pkg update API: %d %s", w.Code, w.Body)
	}
	w = call(s, "POST", "/api/cloudflared/install", `{"source":"direct","packageVersion":"2026.12.0-1","restartRunning":true}`, cookie, csrf, "")
	var task tasks.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || w.Code != 202 {
		t.Fatalf("pkg task: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := a.Tasks.Get(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.State == "succeeded" {
			return
		}
		if current.State == "failed" || current.State == "partial" {
			t.Fatalf("pkg task failed: %+v", current)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pkg task did not finish")
}
