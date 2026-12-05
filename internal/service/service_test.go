package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func requestClient(server *httptest.Server) *Client {
	return &Client{Instance: Instance{Address: strings.TrimPrefix(server.URL, "http://")}, key: "fixture-control", http: &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func TestRequestContextPreservesPayloadAndLegacyRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CFPanel-Control") != "fixture-control" || r.Header.Get("Content-Type") != "application/json" || r.Method != "POST" {
			t.Error("local control request lost authentication or payload headers")
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["id"] != "fixture" {
			t.Errorf("request payload changed: %v %v", body, err)
		}
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	client := requestClient(server)
	defer client.http.CloseIdleConnections()
	for _, legacy := range []bool{false, true} {
		var data []byte
		var err error
		if legacy {
			data, err = client.Request("POST", "/fixture", map[string]string{"id": "fixture"})
		} else {
			data, err = client.RequestContext(context.Background(), "POST", "/fixture", map[string]string{"id": "fixture"})
		}
		if err != nil || string(data) != `{"ok":true}` {
			t.Fatalf("request compatibility: %q %v", data, err)
		}
	}
}

func TestRequestContextCancelsSlowAndExtendedTimeoutPaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	client := requestClient(server)
	defer client.http.CloseIdleConnections()
	for _, path := range []string{"/api/status", "/api/update?version=v1.0.0", "/api/update/sources/test", "/api/fixture/refresh"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		started := time.Now()
		_, err := client.RequestContext(ctx, "GET", path, nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
			t.Fatalf("request ignored caller deadline for %s: %v", path, err)
		}
	}
}

func TestRequestRejectsRedirectWithoutLeakingControlKey(t *testing.T) {
	var requests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client := requestClient(server)
	defer client.http.CloseIdleConnections()
	if _, err := client.Request("GET", "/api/status", nil); err == nil {
		t.Error("accepted a redirected control response")
	}
	if requests.Load() != 0 {
		t.Fatal("redirect target received a local control request")
	}
}

func TestRequestRejectsOversizedResponseInsteadOfTruncating(t *testing.T) {
	for _, size := range []int{32 << 20, (32 << 20) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, strings.Repeat(" ", size))
			}))
			defer server.Close()
			client := requestClient(server)
			defer client.http.CloseIdleConnections()
			data, err := client.Request("GET", "/fixture", nil)
			if size == 32<<20 && (err != nil || len(data) != size) {
				t.Fatalf("supported response size rejected: %d %v", len(data), err)
			}
			if size > 32<<20 && (err == nil || data != nil) {
				t.Fatalf("oversized response returned a truncated success: %d %v", len(data), err)
			}
		})
	}
}

func TestStopWaitsForDataLockAfterInstanceRecordIsRemoved(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	id := strings.Repeat("a", 64)
	removed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CFPanel-Control") != "fixture-control" {
			t.Error("shutdown lost its local control authentication")
		}
		if r.URL.Path == "/api/status" {
			_ = json.NewEncoder(w).Encode(map[string]string{"instanceId": id})
			return
		}
		if r.Method != "POST" || r.URL.Path != "/api/control/shutdown" {
			t.Error("unexpected shutdown request")
		}
		if err := RemoveInstance(s.Dir); err != nil {
			t.Error(err)
		}
		close(removed)
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	if err := s.Write("control.key", []byte("fixture-control")); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON("instance.json", Instance{Address: strings.TrimPrefix(server.URL, "http://"), ID: id, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Stop(s.Dir) }()
	select {
	case <-removed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not remove its instance record")
	}
	early := false
	select {
	case err := <-done:
		early = true
		t.Errorf("Stop returned before the data lock was released: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !early {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Stop did not observe the released data lock")
		}
	}
	probe, err := store.Open(s.Dir)
	if err != nil {
		t.Fatalf("Stop left the data lock unavailable: %v", err)
	}
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
}
