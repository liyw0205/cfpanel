package tunnel

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestConfigurationHistoryRollbackAndRetention(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	for i := 0; i < 12; i++ {
		state, _ := readState(f.store, testID)
		requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return f.manager.Patch(ctx, run, testID, Patch{Revision: state.Revision, OriginURL: "http://localhost:" + strconv.Itoa(8000+i), DisplayName: strings.Repeat("x", i+1)})
		}))
	}
	items, err := f.manager.ConfigurationHistory(testID)
	if err != nil || len(items) != HistoryLimit || items[0].Revision != 12 {
		t.Fatalf("history %v %v", items, err)
	}
	state, _ := readState(f.store, testID)
	preview, err := f.manager.PreviewConfigurationHistory(testID, items[0].ID, state.Revision)
	if err != nil || len(preview["changes"].([]ConfigurationChange)) == 0 {
		t.Fatal(preview, err)
	}
	if _, err := f.manager.PreviewConfigurationHistory(testID, items[0].ID, state.Revision-1); !errors.Is(err, config.ErrRevision) {
		t.Fatal("stale preview accepted")
	}
	requireSuccess(t, workTask(t, f, "tunnel.history.rollback", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.RollbackConfiguration(ctx, run, testID, items[0].ID, state.Revision)
	}))
	next, _ := readState(f.store, testID)
	if next.DisplayName != items[0].Configuration.DisplayName || next.Revision != state.Revision+1 {
		t.Fatal(next)
	}
	data, _ := f.store.Read(filepath.Join("tunnels", testID, "history.json"), HistoryFileLimit)
	if bytes.Contains(data, []byte("TunnelSecret")) || bytes.Contains(data, []byte("credentials.json")) {
		t.Fatal("history contains credentials")
	}
	items, _ = f.manager.history(testID)
	if items[0].Revision != state.Revision {
		t.Fatal("pre-rollback configuration lost")
	}
}

func TestConfigurationArchiveSelectiveRestoreAndIdentity(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	archive, err := f.manager.ExportConfiguration(testID, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	manifest, credentials, err := parseTunnelArchive(archive, testID)
	if err != nil || len(credentials) == 0 || manifest.Configuration.OriginURL != defaultInput().OriginURL {
		t.Fatal(manifest, err)
	}
	without, err := f.manager.ExportConfiguration(testID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, cred, err := parseTunnelArchive(without, testID); err != nil || cred != nil {
		t.Fatal("credential-free export failed", err)
	}
	requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Patch(ctx, run, testID, Patch{Revision: 1, OriginURL: "http://localhost:9090"})
	}))
	preview, err := f.manager.PreviewConfigurationArchive(testID, 2, archive)
	if err != nil || preview["hasCredentials"] != true {
		t.Fatal(preview, err)
	}
	requireSuccess(t, workTask(t, f, "tunnel.archive.restore", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.RestoreConfigurationArchive(ctx, run, testID, 2, archive, preview["archiveHash"].(string), true, false)
	}))
	state, _ := readState(f.store, testID)
	if state.OriginURL != defaultInput().OriginURL || state.Revision != 3 || state.AutoStart {
		t.Fatal(state)
	}
	if _, _, err := parseTunnelArchive(archive, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"); err == nil {
		t.Fatal("foreign tunnel archive accepted")
	}
	var forged bytes.Buffer
	w := zip.NewWriter(&forged)
	entry, _ := w.Create("../manifest.json")
	_, _ = entry.Write([]byte("{}"))
	_ = w.Close()
	if _, _, err := parseTunnelArchive(forged.Bytes(), testID); err == nil {
		t.Fatal("archive traversal accepted")
	}
	if task := workTask(t, f, "tunnel.archive.restore", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.RestoreConfigurationArchive(ctx, run, testID, 3, archive, "wrong", true, false)
	}); task.State != "failed" {
		t.Fatal("changed preview archive accepted")
	}
}

func TestCAAndNonHTTPRuntimeAndDiagnostics(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	r := Routing{ConfigMode: RoutingIngress, OriginRequest: &OriginRequest{CAPEM: &certificate}, Ingress: &Ingress{Rules: []IngressRule{{ID: "ssh", Hostname: "ssh.example.com", Service: "ssh://localhost:22"}, {ID: "tcp", Hostname: "tcp.example.com", Service: "tcp://localhost:5432"}, {ID: "unix", Hostname: "unix.example.com", Service: "unix:/tmp/app.sock"}}, Fallback: IngressService{Service: "http_status:404"}}}
	r, err := normalizeRouting(r)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	if err := prepareCA(f.store, testID, r); err != nil {
		t.Fatal(err)
	}
	credentials := f.store.Path(filepath.Join("tunnels", testID, "credentials.json"))
	data, err := routingYAML(testID, credentials, "auto", r)
	if err != nil || bytes.Contains(data, []byte("caPem")) || !bytes.Contains(data, []byte("caPool")) {
		t.Fatal(string(data), err)
	}
	parsed, _, err := runtimeRouting(data, testID, credentials)
	if err != nil || *parsed.OriginRequest.CAPEM != *r.OriginRequest.CAPEM {
		t.Fatal(parsed, err)
	}
	for _, invalid := range []string{"tcp://localhost", "ssh://user:pass@localhost:22", "tcp://localhost:70000", "unix:relative.sock", "unix:/tmp/../private.sock"} {
		if validService(invalid) {
			t.Fatal("invalid service accepted", invalid)
		}
	}
	if _, err := normalizeRouting(Routing{OriginURL: "https://localhost", OriginRequest: &OriginRequest{CAPEM: originText("private key")}}); err == nil {
		t.Fatal("invalid CA accepted")
	}
	var result DiagnosticResult
	if err := probeOrigin(context.Background(), server.URL, OriginRequest{CAPEM: &certificate}, &result, func(string) error { return nil }); err != nil || !result.Reachable {
		t.Fatal(result, err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result = DiagnosticResult{}
	if err := probeOrigin(context.Background(), "tcp://"+listener.Addr().String(), OriginRequest{}, &result, func(string) error { return nil }); err != nil || !result.Reachable {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(caPath(credentials, *r.OriginRequest.CAPEM)); err != nil {
		t.Fatal(err)
	}
}

func TestConfigurationSaveRollsBackAllFiles(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	base := filepath.Join("tunnels", testID)
	before, _ := f.store.Read(filepath.Join(base, "config.yml"), RoutingLimit)
	state, _ := readState(f.store, testID)
	if err := f.store.Remove(filepath.Join(base, "state.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Mkdir(filepath.Join(base, "state.json")); err != nil {
		t.Fatal(err)
	}
	next := state
	next.OriginURL = "http://localhost:9090"
	next.Revision++
	if err := f.manager.saveConfiguration(state, next, "configuration", nil); err == nil {
		t.Fatal("save to directory succeeded")
	}
	after, _ := f.store.Read(filepath.Join(base, "config.yml"), RoutingLimit)
	if !bytes.Equal(before, after) {
		t.Fatal("config changed after failed transaction")
	}
	if _, err := f.store.Stat(filepath.Join(base, "history.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed transaction left history", err)
	}
}
