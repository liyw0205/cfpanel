package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestDiagnosticHTTPNoRedirectProxyOrSecretLogs(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodHead || r.Host != "app.internal" || r.URL.Query().Get("secret") != "fixture-secret" {
			t.Error("configured HTTP request not used")
		}
		w.Header().Set("Set-Cookie", "private-fixture")
		w.Header().Set("Location", "http://unused.invalid/private?token=fixture-secret")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	t.Setenv("HTTP_PROXY", "http://unused.invalid:1")
	result := DiagnosticResult{}
	err := probeOrigin(context.Background(), server.URL+"/health?secret=fixture-secret", OriginRequest{HTTPHostHeader: originText("app.internal")}, &result, func(string) error { return nil })
	if err != nil || !result.Reachable || calls.Load() != 1 || result.Steps[len(result.Steps)-1].StatusCode != 302 {
		t.Fatalf("diagnostic failed/redirected: %+v %v", result, err)
	}
	b, _ := json.Marshal(result)
	if bytes.Contains(b, []byte("fixture-secret")) || bytes.Contains(b, []byte("private-fixture")) || strings.Contains(result.Origin, "/health") {
		t.Fatal("diagnostic leaked query/response headers")
	}
}

func TestDiagnosticTLSVerificationAndSNI(t *testing.T) {
	var sni string
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sni = r.TLS.ServerName; w.WriteHeader(204) }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	result := DiagnosticResult{}
	if err := probeOrigin(context.Background(), server.URL, OriginRequest{}, &result, func(string) error { return nil }); err != nil || result.Reachable || result.Steps[len(result.Steps)-1].Layer != "tls" || result.Steps[len(result.Steps)-1].State != "failed" {
		t.Fatalf("untrusted certificate accepted: %+v %v", result, err)
	}
	result = DiagnosticResult{}
	if err := probeOrigin(context.Background(), server.URL, OriginRequest{OriginServerName: originText("origin.internal"), NoTLSVerify: originBool(true)}, &result, func(string) error { return nil }); err != nil || !result.Reachable || sni != "origin.internal" {
		t.Fatalf("configured SNI/skip verification failed: %+v %v", result, err)
	}
}

func TestDiagnosticRefusalTimeoutFallbackAndRuleSelection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	result := DiagnosticResult{}
	if err := probeOrigin(context.Background(), "http://"+address, OriginRequest{}, &result, func(string) error { return nil }); err != nil || result.Reachable || result.Steps[len(result.Steps)-1].Layer != "tcp" || result.Steps[len(result.Steps)-1].State != "failed" {
		t.Fatal(result, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	started := time.Now()
	result = DiagnosticResult{}
	if err := probeOrigin(ctx, server.URL, OriginRequest{}, &result, func(string) error { return nil }); err == nil || time.Since(started) > time.Second {
		t.Fatal("timeout not honored", err)
	}
	result = DiagnosticResult{}
	if err := probeOrigin(context.Background(), "http_status:404", OriginRequest{}, &result, func(string) error { t.Fatal("fixed status tried to probe"); return nil }); err != nil || result.Steps[0].State != "skipped" {
		t.Fatal(result, err)
	}
	r := ingressFixture()
	r.OriginRequest = &OriginRequest{NoTLSVerify: originBool(true)}
	r.Ingress.Rules[0].OriginRequest = &OriginRequest{NoTLSVerify: originBool(false)}
	service, options, err := diagnosticOrigin(r, "api")
	if err != nil || service != r.Ingress.Rules[0].Service || *options.NoTLSVerify {
		t.Fatal("diagnostic rule override lost")
	}
	if _, _, err := diagnosticOrigin(r, "unknown"); err == nil {
		t.Fatal("unknown diagnostic rule accepted")
	}
}

func TestDiagnosticTaskReadOnlyRevisionAndOwnership(t *testing.T) {
	f := newFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(405) }))
	defer server.Close()
	if task := createFixture(t, f, Input{Name: "fixture", OriginURL: server.URL, Protocol: "auto"}); task.State != "succeeded" {
		t.Fatal(task)
	}
	beforeState, _ := f.store.Read("tunnels/"+testID+"/state.json", RoutingLimit)
	beforeCred, _ := f.store.Read("tunnels/"+testID+"/credentials.json", RoutingLimit)
	reads := f.listReads
	diagnose := func(revision int64) tasks.Task {
		return workTask(t, f, "tunnel.diagnose", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return f.manager.Diagnose(ctx, run, testID, revision, "")
		})
	}
	task := diagnose(1)
	var result DiagnosticResult
	data, _ := json.Marshal(task.Result["diagnostic"])
	err := json.Unmarshal(data, &result)
	if task.State != "succeeded" || err != nil || !result.Reachable || result.Steps[len(result.Steps)-1].State != "warning" || task.Result["readOnly"] != true {
		t.Fatalf("task diagnostic failed: %+v", task)
	}
	afterState, _ := f.store.Read("tunnels/"+testID+"/state.json", RoutingLimit)
	afterCred, _ := f.store.Read("tunnels/"+testID+"/credentials.json", RoutingLimit)
	if !bytes.Equal(beforeState, afterState) || !bytes.Equal(beforeCred, afterCred) || f.listReads != reads || f.deletes != 0 || f.creates != 1 {
		t.Fatal("diagnosis changed tunnel, credentials or remote state")
	}
	if task := diagnose(2); task.State != "failed" {
		t.Fatal("stale revision diagnosed")
	}
	state, _ := readState(f.store, testID)
	state.Ownership = "remote_only"
	writeState(f.store, state)
	if task := diagnose(1); task.State != "failed" {
		t.Fatal("remote-only tunnel diagnosed")
	}
}
