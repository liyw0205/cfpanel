package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type workerRoutingFixture struct {
	reads, writes, addresses atomic.Int32
	denied                   atomic.Bool
	blocked                  chan struct{}
	release                  chan struct{}
}

func (f *workerRoutingFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.reads.Add(1)
	if r.Method != http.MethodGet {
		f.writes.Add(1)
		w.WriteHeader(400)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer routing-fixture-") {
		w.WriteHeader(403)
		return
	}
	if f.denied.Load() {
		w.WriteHeader(503)
		return
	}
	account, zone, name := strings.Repeat("a", 32), strings.Repeat("b", 32), "routing-worker"
	tag := strings.Repeat("c", 32)
	prefix := "/accounts/" + account + "/workers"
	send := func(value any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value})
	}
	switch r.URL.Path {
	case prefix + "/scripts":
		send([]any{map[string]any{"id": name, "tag": tag, "etag": "fixture-etag", "has_modules": true}})
	case prefix + "/scripts/" + name + "/settings":
		send(map[string]any{"bindings": []any{map[string]string{"name": "SECRET", "type": "secret_text", "text": "private-routing-fixture"}}})
	case prefix + "/services/" + name:
		send(map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": map[string]string{"id": name, "tag": tag, "etag": "fixture-etag"}}, "environments": []any{map[string]string{"environment": "production"}}})
	case prefix + "/services/" + name + "/environments/production/routes":
		send([]any{map[string]string{"id": strings.Repeat("d", 32), "pattern": "example.com/*", "script": name, "zone_id": zone, "zone_name": "example.com"}})
	case prefix + "/domains":
		send([]any{map[string]any{"id": strings.Repeat("e", 32), "hostname": "app.example.com", "service": name, "environment": "production", "zone_id": zone, "zone_name": "example.com", "enabled": true, "previews_enabled": false}})
	case "/zones/" + zone:
		send(map[string]any{"id": zone, "name": "example.com", "account": map[string]string{"id": account}})
	case "/zones/" + zone + "/workers/routes":
		send([]any{map[string]string{"id": strings.Repeat("d", 32), "pattern": "example.com/*", "script": name}})
	case prefix + "/scripts/" + name + "/subdomain":
		send(map[string]bool{"enabled": true, "previews_enabled": false})
	case prefix + "/subdomain":
		if f.addresses.Add(1) == 2 && f.blocked != nil {
			close(f.blocked)
			select {
			case <-f.release:
			case <-r.Context().Done():
				return
			}
		}
		send(map[string]string{"subdomain": "fixture"})
	default:
		w.WriteHeader(404)
	}
}

func TestWorkerRoutingReadOnlyCacheAndRefresh(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	fixture := &workerRoutingFixture{}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(fixture.serve))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	account, name, token := strings.Repeat("a", 32), "routing-worker", "routing-fixture-token"
	if err := a.Apps.Configure(context.Background(), "legacy", account, token, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	base := "/api/apps/accounts/legacy/workers/" + name + "/routing"
	read := func() apps.WorkerRoutingSnapshot {
		t.Helper()
		before := fixture.reads.Load()
		response := call(s, "GET", base, "", cookie, "", "")
		var snapshot apps.WorkerRoutingSnapshot
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil || fixture.reads.Load() != before || strings.Contains(response.Body.String(), token) || strings.Contains(response.Body.String(), "private-routing-fixture") {
			t.Fatalf("unsafe routing cache: %d %s", response.Code, response.Body)
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("routing cache permits browser caching")
		}
		return snapshot
	}
	refresh := func(automatic bool) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(map[string]bool{"automatic": automatic})
		response := call(s, "POST", base+"/refresh", string(data), cookie, csrf, "http://panel.test")
		var task tasks.Task
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatalf("routing refresh: %d %s", response.Code, response.Body)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	before := fixture.reads.Load()
	for _, request := range []struct {
		method, path, body, csrf, origin string
		cookie                           *http.Cookie
		status                           int
	}{
		{"GET", base, "", "", "", nil, 401},
		{"POST", base + "/refresh", `{}`, "", "http://panel.test", cookie, 403},
		{"POST", base + "/refresh", `{}`, csrf, "https://other.test", cookie, 403},
		{"POST", base + "/refresh", `{"automatic": "yes"}`, csrf, "http://panel.test", cookie, 400},
		{"POST", base + "/restore", `{}`, csrf, "http://panel.test", cookie, 404},
		{"GET", base + "/refresh", "", "", "", cookie, 404},
	} {
		response := call(s, request.method, request.path, request.body, request.cookie, request.csrf, request.origin)
		if response.Code != request.status {
			t.Fatalf("%s %s: %d %s", request.method, request.path, response.Code, response.Body)
		}
	}
	if fixture.reads.Load() != before || !read().CacheMiss || !read().Stale || read().State != nil {
		t.Fatal("unread/invalid requests accessed cloud or returned current state")
	}
	first := refresh(false)
	current := read()
	if first.State != "succeeded" || first.Kind != "apps.worker.routing.refresh" || first.Result["remoteChanged"] != false || first.Result["domainCount"] != float64(1) || first.Result["routeCount"] != float64(1) || current.CacheMiss || current.Stale || current.State == nil || current.CheckedAt.IsZero() || len(current.State.Domains) != 1 || len(current.State.Routes) != 1 {
		t.Fatal("routing baseline not available", first, current)
	}
	before = fixture.reads.Load()
	if task := refresh(true); task.State != "succeeded" || !task.Automatic || fixture.reads.Load() != before || !read().CheckedAt.Equal(current.CheckedAt) {
		t.Fatal("automatic refresh ignored minute cache", task)
	}
	fixture.denied.Store(true)
	if task := refresh(false); task.State != "failed" || read().State.Fingerprint != current.State.Fingerprint || !read().CheckedAt.Equal(current.CheckedAt) {
		t.Fatal("failed refresh erased prior baseline", task)
	}
	fixture.denied.Store(false)
	reloadIdentity := func(id string) {
		t.Helper()
		if err := a.Store.WriteJSON("cloudflare/accounts/registry.json", map[string]any{"schema": 1, "legacyAccountId": id, "profiles": []any{}}); err != nil {
			t.Fatal(err)
		}
		if err := a.Accounts.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	// Account identities are immutable during binding; a backup reload can replace them.
	reloadIdentity(strings.Repeat("f", 32))
	if snapshot := read(); !snapshot.CacheMiss || snapshot.State != nil {
		t.Fatal("account change exposed old routing baseline", snapshot)
	}
	reloadIdentity(account)
	a.Apps.Invalidate()
	if snapshot := read(); !snapshot.CacheMiss || snapshot.State != nil {
		t.Fatal("invalidate retained routing baseline", snapshot)
	}
	if task := refresh(false); task.State != "succeeded" {
		t.Fatal(task)
	}
	if err := a.Apps.Configure(context.Background(), "legacy", account, token, "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	if snapshot := read(); !snapshot.CacheMiss || snapshot.State != nil {
		t.Fatal("account token save did not clear Worker caches", snapshot)
	}
	if task := refresh(false); task.State != "succeeded" {
		t.Fatal(task)
	}
	if err := a.Apps.Configure(context.Background(), "legacy", account, "routing-fixture-replaced", "workers", 1, false); err != nil {
		t.Fatal(err)
	}
	if snapshot := read(); !snapshot.CacheMiss || snapshot.State != nil {
		t.Fatal("Token replacement exposed old baseline", snapshot)
	}
	for _, task := range a.Tasks.List() {
		data, _ := json.Marshal(task)
		if strings.Contains(string(data), token) || strings.Contains(string(data), "private-routing-fixture") {
			t.Fatal("routing task leaked private inputs")
		}
	}
	if fixture.writes.Load() != 0 {
		t.Fatal("routing baseline wrote to cloud")
	}
}

func TestWorkerRoutingRefreshCredentialChangeAndCancellation(t *testing.T) {
	for _, mode := range []string{"credential-change", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, s, cookie, csrf := testServer(t)
			fixture := &workerRoutingFixture{blocked: make(chan struct{}), release: make(chan struct{})}
			upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(fixture.serve))
			defer upstream.Close()
			defer close(fixture.release)
			a.Apps.Client.BaseURL = upstream.URL
			account := strings.Repeat("a", 32)
			if err := a.Apps.Configure(context.Background(), "legacy", account, "routing-fixture-token", "workers", 0, true); err != nil {
				t.Fatal(err)
			}
			base := "/api/apps/accounts/legacy/workers/routing-worker/routing"
			response := call(s, "POST", base+"/refresh", `{}`, cookie, csrf, "http://panel.test")
			var task tasks.Task
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatal("cannot start routing task", response.Code, response.Body)
			}
			select {
			case <-fixture.blocked:
			case <-time.After(3 * time.Second):
				t.Fatal("routing refresh did not reach second complete read")
			}
			expected := "failed"
			if mode == "cancel" {
				expected = "cancelled"
				if err := a.Tasks.Cancel(task.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := a.Apps.Configure(context.Background(), "legacy", account, "routing-fixture-replaced", "workers", 1, true); err != nil {
					t.Fatal(err)
				}
				fixture.release <- struct{}{}
			}
			finished := waitForTask(t, a.Tasks, task.ID)
			if finished.State != expected || finished.Result["remoteChanged"] != false {
				t.Fatal("routing task accepted obsolete/cancelled read", finished)
			}
			response = call(s, "GET", base, "", cookie, "", "")
			var snapshot apps.WorkerRoutingSnapshot
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil || !snapshot.CacheMiss || snapshot.State != nil || fixture.writes.Load() != 0 {
				t.Fatal("obsolete/cancelled baseline was saved", response.Code, response.Body)
			}
		})
	}
}
