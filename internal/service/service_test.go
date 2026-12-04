package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
