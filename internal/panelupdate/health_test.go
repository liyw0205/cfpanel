package panelupdate

import (
	"bytes"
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
	"testing/fstest"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/web"
)

type healthOptions struct {
	readyBody      string
	readyCode      int
	redirect       string
	status         map[string]any
	wrongConfig    bool
	versionScript  string
	readyDelay     time.Duration
	statusDelay    time.Duration
	uiFault        string
	uiRedirect     string
	uiDelay        time.Duration
	manifestScript string
}

func healthAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":     {Data: []byte(`<html><head><script type="module" src="/assets/app.js"></script><link rel="stylesheet" href="/assets/app.css"></head><body><div id="app"></div></body></html>`)},
		"assets/app.js":  {Data: []byte(`document.querySelector('#app').textContent='CFPanel';`)},
		"assets/app.css": {Data: []byte(`body { margin: 0; }`)},
	}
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
	assets := healthAssets()
	manifest, err := web.BuildAssetManifest(assets, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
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
			name := strings.TrimPrefix(r.URL.Path, "/")
			if name == "" {
				name = "index.html"
			}
			file := assets[name]
			if file == nil || options.uiFault == "missing entry" && name == "index.html" || options.uiFault == "missing script" && name == "assets/app.js" {
				http.NotFound(w, r)
				return
			}
			if options.uiDelay > 0 {
				select {
				case <-time.After(options.uiDelay):
				case <-r.Context().Done():
					return
				}
			}
			data := file.Data
			if name == "assets/app.js" {
				if options.uiRedirect != "" {
					http.Redirect(w, r, options.uiRedirect, http.StatusFound)
					return
				}
				switch options.uiFault {
				case "wrong MIME":
					w.Header().Set("Content-Type", "application/octet-stream")
				case "HTML script":
					w.Header().Set("Content-Type", "text/html")
					data = []byte("<html>fallback</html>")
				case "changed script":
					data = bytes.Repeat([]byte("x"), len(data))
				case "encoded script":
					w.Header().Set("Content-Encoding", "gzip")
				case "truncated script":
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
					data = data[:len(data)-1]
				case "oversized script":
					data = append(append([]byte(nil), data...), 'x')
				}
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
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
	manifestScript := options.manifestScript
	if manifestScript == "" {
		manifestScript = "printf '%s' '" + string(manifestJSON) + "'\n"
	}
	if err := os.WriteFile(executable, []byte("#!"+sh+"\ncase \"$1\" in\nversion)\n"+script+";;\n__web-manifest)\n"+manifestScript+";;\n*) exit 2;;\nesac\n"), 0700); err != nil {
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

func TestNewServiceHealthRejectsMissingStaticUI(t *testing.T) {
	client, plan := healthFixture(t, healthOptions{uiFault: "missing entry"})
	if err := verifyNewService(client, plan); err == nil {
		t.Fatal("API-only health accepted a service with no static UI")
	}
}

func TestNewServiceHealthRejectsBrokenStaticAssets(t *testing.T) {
	for _, fault := range []string{"missing script", "wrong MIME", "HTML script", "changed script", "encoded script", "truncated script", "oversized script"} {
		t.Run(fault, func(t *testing.T) {
			client, plan := healthFixture(t, healthOptions{uiFault: fault})
			if err := verifyNewService(client, plan); err == nil {
				t.Fatal("broken static asset accepted")
			}
		})
	}
}

func TestStaticHealthRejectsBadManifestAndSharesDeadline(t *testing.T) {
	for _, tc := range []struct {
		name     string
		options  healthOptions
		deadline bool
	}{
		{name: "bad JSON", options: healthOptions{manifestScript: "printf 'not-json'\n"}},
		{name: "wrong identity", options: healthOptions{manifestScript: "printf '%s' '{\"schema\":1,\"version\":\"v0.1.0\",\"files\":[]}'\n"}},
		{name: "oversized output", options: healthOptions{manifestScript: "printf '%40000s' ''\n"}},
		{name: "manifest command deadline", options: healthOptions{manifestScript: "exec sleep 60\n"}, deadline: true},
		{name: "asset deadline", options: healthOptions{uiDelay: time.Second}, deadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, plan := healthFixture(t, tc.options)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			start := time.Now()
			err := verifyNewServiceContext(ctx, client, plan)
			if err == nil || tc.deadline && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("invalid static manifest/response accepted or deadline lost: %v", err)
			}
			if time.Since(start) > time.Second {
				t.Fatal("static health exceeded the shared deadline")
			}
		})
	}
}

func TestStaticHealthDoesNotFollowRedirects(t *testing.T) {
	var requests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
	}))
	defer target.Close()
	client, plan := healthFixture(t, healthOptions{uiRedirect: target.URL})
	if err := verifyNewService(client, plan); err == nil {
		t.Fatal("redirected static resource accepted")
	}
	if requests.Load() != 0 {
		t.Fatal("static probe contacted an external redirect target")
	}
}

func TestFinishGateRejectsMissingUIWithoutCommitting(t *testing.T) {
	client, plan := healthFixture(t, healthOptions{uiFault: "missing entry"})
	s := &store.Store{Dir: client.Dir}
	id := strings.Repeat("f", 24)
	base, err := s.Mkdir(filepath.Join("updates", "cfpanel", id))
	if err != nil {
		t.Fatal(err)
	}
	plan.Schema, plan.ID, plan.Target = 1, id, "linux-arm64"
	plan.Helper, plan.Staged = filepath.Join(base, "helper"), filepath.Join(base, "new-cfpanel")
	plan.NewHash, err = hashFile(plan.Executable, maxBinarySize)
	if err != nil {
		t.Fatal(err)
	}
	plan.OldHash = strings.Repeat("a", 64)
	if err := writePlan(s, plan); err != nil {
		t.Fatal(err)
	}
	state := State{ID: id, Phase: "restarting", Version: plan.Version}
	if err := s.WriteJSON(statePath, state); err != nil {
		t.Fatal(err)
	}
	m := &Manager{store: s, state: state, executable: plan.Executable, current: plan.Version, target: plan.Target}
	if err := m.Finish(id, nil); err == nil || !strings.Contains(err.Error(), "UI asset") {
		t.Fatalf("commit gate did not reject missing UI before completion: %v", err)
	}
	if err := s.ReadJSON(statePath, &state); err != nil || state.Phase != "restarting" || m.State().Phase != "restarting" {
		t.Fatalf("failed UI health changed update state: %+v %v", state, err)
	}
}
