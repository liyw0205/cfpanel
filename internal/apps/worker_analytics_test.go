package apps

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestWorkerAnalyticsCoalescingCredentialChangeAndQuota(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	registry, err := cloudflared.NewAccountRegistry(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("a", 32)
	if err := registry.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	m := New(s, registry)
	credential := Credential{Schema: 1, AccountID: account, Token: "fixture-analytics-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := s.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	var quota atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if call == 1 {
			started <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if quota.Load() {
			_, _ = w.Write([]byte(`{"errors":[{"message":"rate limiter budget depleted"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"accountTag": account, "summary": []any{}, "series": []any{}, "statuses": []any{}}}}}})
	}))
	defer upstream.Close()
	m.Client.BaseURL = upstream.URL
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := m.ReadWorkerAnalytics(ctx, "legacy", "example", "24h"); results <- err }()
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("query did not start")
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("concurrent reads duplicated analytics query")
	}
	// An in-flight query must not return data from a superseded credential.
	changed := false
	m.Client.HTTP = &http.Client{Transport: analyticsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if !changed {
			changed = true
			m.mu.Lock()
			credential.Token = "replacement-analytics-token"
			credential.Revision++
			err := s.WriteJSON(cloudflareapi.GlobalTokenPath, credential)
			m.mu.Unlock()
			if err != nil {
				return nil, err
			}
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	if _, err := m.ReadWorkerAnalytics(ctx, "legacy", "example", "1h"); !errors.Is(err, ErrRevision) {
		t.Fatal("late credential response accepted", err)
	}
	if result, err := m.ReadWorkerAnalytics(ctx, "legacy", "example", "1h"); err != nil || result.Cached {
		t.Fatal("credential change left an unusable cached result", err)
	}
	quota.Store(true)
	if _, err := m.ReadWorkerAnalytics(ctx, "legacy", "example", "7d"); err == nil {
		t.Fatal("quota failure ignored")
	}
	before := calls.Load()
	if _, err := m.ReadWorkerAnalytics(ctx, "legacy", "other", "24h"); !errors.Is(err, ErrAnalyticsBusy) || calls.Load() != before {
		t.Fatal("shared quota cooldown bypassed", err)
	}
}

type analyticsRoundTrip func(*http.Request) (*http.Response, error)

func (f analyticsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
