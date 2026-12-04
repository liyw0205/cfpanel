package panelupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/service"
)

type healthOptions struct {
	readyBody     string
	readyCode     int
	redirect      string
	status        map[string]any
	wrongConfig   bool
	versionScript string
	readyDelay    time.Duration
	statusDelay   time.Duration
}

func healthFixture(t *testing.T, options healthOptions) (*service.Client, Plan) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX executable script")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	s := identityStore(t)
	id := strings.Repeat("a", 64)
	var checking atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			if options.readyDelay > 0 {
				select {
				case <-time.After(options.readyDelay):
				case <-r.Context().Done():
					return
				}
			}
			if options.redirect != "" {
				http.Redirect(w, r, options.redirect, http.StatusFound)
				return
			}
			code := options.readyCode
			if code == 0 {
				code = http.StatusOK
			}
			body := options.readyBody
			if body == "" {
				body = `{"ready":true}`
			}
			w.WriteHeader(code)
			_, _ = fmt.Fprint(w, body)
		case "/api/status":
			if checking.Load() && options.statusDelay > 0 {
				select {
				case <-time.After(options.statusDelay):
				case <-r.Context().Done():
					return
				}
			}
			_, rawPort, _ := net.SplitHostPort(r.Host)
			port, _ := strconv.Atoi(rawPort)
			info := map[string]any{"version": "v0.2.0", "dataDir": s.Dir, "instanceId": id, "port": port}
			if checking.Load() {
				for name, value := range options.status {
					info[name] = value
				}
			}
			_ = json.NewEncoder(w).Encode(info)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	address := strings.TrimPrefix(server.URL, "http://")
	_, rawPort, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(rawPort)
	cfg := config.Default()
	cfg.Server.Port = port
	if options.wrongConfig {
		cfg.Server.Port = port%65535 + 1
	}
	if err := s.WriteJSON("config.json", cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("control.key", []byte(strings.Repeat("c", 64))); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON("instance.json", service.Instance{Address: address, ID: id}); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(s.Dir, "version-fixture")
	script := options.versionScript
	if script == "" {
		script = "printf 'v0.2.0\\n'\n"
	}
	if err := os.WriteFile(executable, []byte("#!"+sh+"\n[ \"$1\" = version ] || exit 2\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	critical, err := persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	client, err := service.Connect(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	checking.Store(true)
	return client, Plan{DataDir: s.Dir, Executable: executable, Version: "v0.2.0", Critical: critical}
}

func TestNewServiceHealthRequiresReadyAndMatchingIdentity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options healthOptions
		valid   bool
	}{
		{name: "valid", valid: true},
		{name: "full binary output capacity", valid: true, options: healthOptions{versionScript: "printf 'v0.2.0'; printf '%250s' ''\n"}},
		{name: "false readiness", options: healthOptions{readyBody: `{"ready":false}`}},
		{name: "missing readiness", options: healthOptions{readyBody: `{}`}},
		{name: "HTML readiness", options: healthOptions{readyBody: `<html>ready</html>`}},
		{name: "oversized readiness", options: healthOptions{readyBody: strings.Repeat(" ", 2048) + `{"ready":true}`}},
		{name: "unready HTTP", options: healthOptions{readyCode: http.StatusServiceUnavailable}},
		{name: "wrong listener port", options: healthOptions{status: map[string]any{"port": 1}}},
		{name: "wrong saved port", options: healthOptions{wrongConfig: true}},
		{name: "wrong version", options: healthOptions{status: map[string]any{"version": "v0.1.0"}}},
		{name: "wrong data directory", options: healthOptions{status: map[string]any{"dataDir": "/other"}}},
		{name: "wrong instance", options: healthOptions{status: map[string]any{"instanceId": strings.Repeat("b", 64)}}},
		{name: "different binary version", options: healthOptions{versionScript: "printf 'v0.1.0\\n'\n"}},
		{name: "oversized binary output", options: healthOptions{versionScript: "printf '%512s' ''; printf 'v0.2.0\\n'\n"}},
		{name: "binary output boundary plus one", options: healthOptions{versionScript: "printf 'v0.2.0'; printf '%251s' ''\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, plan := healthFixture(t, tc.options)
			err := verifyNewService(client, plan)
			if tc.valid && err != nil {
				t.Fatalf("valid service rejected: %v", err)
			}
			if !tc.valid && err == nil {
				t.Fatal("accepted an unhealthy or mismatched new service")
			}
		})
	}
}

func TestNewServiceReadinessNeverFollowsRedirects(t *testing.T) {
	var requests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = fmt.Fprint(w, `{"ready":true}`)
	}))
	defer target.Close()
	client, plan := healthFixture(t, healthOptions{redirect: target.URL})
	if err := verifyNewService(client, plan); err == nil {
		t.Error("accepted redirected readiness")
	}
	if requests.Load() != 0 {
		t.Fatal("readiness probe contacted the redirect target")
	}
}

func TestNewServiceHealthSharesOneDeadline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options healthOptions
	}{
		{name: "readiness", options: healthOptions{readyDelay: time.Second}},
		{name: "status", options: healthOptions{statusDelay: time.Second}},
		{name: "version command", options: healthOptions{versionScript: "exec sleep 60\n"}},
		{name: "readiness then version", options: healthOptions{readyDelay: 40 * time.Millisecond, versionScript: "exec sleep 60\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, plan := healthFixture(t, tc.options)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			started := time.Now()
			err := verifyNewServiceContext(ctx, client, plan)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("health did not honor its shared deadline: %v", err)
			}
			if elapsed := time.Since(started); elapsed > time.Second {
				t.Fatalf("health exceeded its deadline: %s", elapsed)
			}
		})
	}
}

func TestNewServiceHealthRejectsUnsafeControlBeforeNetwork(t *testing.T) {
	if err := verifyNewService(nil, Plan{}); err == nil {
		t.Fatal("accepted a missing service")
	}
	for _, address := range []string{"192.0.2.1:19119", "localhost:19119", "127.0.0.1:0", "127.0.0.1:65536"} {
		client := &service.Client{Dir: "/fixture", Instance: service.Instance{Address: address, ID: strings.Repeat("a", 64)}}
		if err := verifyNewService(client, Plan{DataDir: "/fixture"}); err == nil {
			t.Fatalf("accepted unsafe local control: %s", address)
		}
	}
}
