package sourcebuild

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func updateOrigin() Origin {
	return Origin{Type: "github", Repository: "owner/repo", Ref: "main", Commit: strings.Repeat("a", 40)}
}

func updateResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func updateFixture(t *testing.T, mode string) *Manager {
	t.Helper()
	m := &Manager{HTTP: newGitHubClient()}
	m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.URL.Scheme != "https" || r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected access: %s %s", r.Method, r.URL)
		}
		switch {
		case r.URL.Path == "/repos/owner/repo":
			return updateResponse(200, `{"full_name":"owner/repo","default_branch":"main","private":false}`), nil
		case r.URL.Path == "/repos/owner/repo/releases/latest":
			if mode == "no-release" {
				return updateResponse(404, `{}`), nil
			}
			return updateResponse(200, `{"tag_name":"v2","name":"Version 2","body":"<script>not executable</script>","draft":false,"prerelease":false,"published_at":"2026-12-01T00:00:00Z"}`), nil
		case strings.Contains(r.URL.Path, "/commits/"):
			if r.Header.Get("Accept") != "application/vnd.github.sha" {
				t.Error("commit not resolved as SHA")
			}
			if mode == "missing-ref" && strings.HasSuffix(r.URL.Path, "/main") {
				return updateResponse(404, `{}`), nil
			}
			sha := strings.Repeat("b", 40)
			if mode == "identical" {
				sha = updateOrigin().Commit
			}
			if strings.Contains(r.URL.Path, "/refs/tags/") {
				sha = strings.Repeat("c", 40)
			}
			return updateResponse(200, sha), nil
		case strings.Contains(r.URL.Path, "/compare/"):
			if r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "1" {
				t.Error("patch download not bounded", r.URL)
			}
			if mode == "missing-base" {
				return updateResponse(404, `{}`), nil
			}
			status, ahead, behind := "ahead", 3, 0
			if mode == "behind" {
				status, ahead, behind = "behind", 0, 2
			}
			if mode == "diverged" {
				status, ahead, behind = "diverged", 3, 2
			}
			data, _ := json.Marshal(map[string]any{"status": status, "ahead_by": ahead, "behind_by": behind, "base_commit": map[string]string{"sha": updateOrigin().Commit}})
			return updateResponse(200, string(data)), nil
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			return updateResponse(500, `{}`), nil
		}
	})
	return m
}

func TestSourceUpdatesCompareFixedCommitAndRelease(t *testing.T) {
	for _, mode := range []string{"ahead", "behind", "diverged", "identical", "no-release", "missing-ref", "missing-base"} {
		t.Run(mode, func(t *testing.T) {
			m := updateFixture(t, mode)
			value, err := m.CheckUpdates(context.Background(), updateOrigin(), false)
			if err != nil || value.Error != "" || value.CheckedAt.IsZero() || len(value.Candidates) == 0 {
				t.Fatal(value, err)
			}
			ref := value.Candidates[0]
			if mode == "missing-ref" || mode == "missing-base" {
				if ref.Error == "" || ref.Comparison != "" {
					t.Fatal("unknown reported as current", ref)
				}
			} else if mode != "no-release" && ref.Comparison != mode {
				t.Fatal(ref)
			}
			if mode == "no-release" {
				if !value.NoRelease || len(value.Candidates) != 1 {
					t.Fatal(value)
				}
			} else {
				release := value.Candidates[1]
				if release.Kind != "release" || release.Ref != "v2" || release.Commit != strings.Repeat("c", 40) || release.Body != "<script>not executable</script>" {
					t.Fatal(release)
				}
			}
		})
	}
}

func TestSourceUpdatesPinnedSHAUsesDefaultBranchAndRejectsBadOrigins(t *testing.T) {
	m := updateFixture(t, "ahead")
	origin := updateOrigin()
	origin.Ref = origin.Commit
	value, err := m.CheckUpdates(context.Background(), origin, false)
	if err != nil || value.Origin != origin || !value.Candidates[0].DefaultBranch || value.Candidates[0].Ref != "main" {
		t.Fatal(value, err)
	}
	for _, bad := range []Origin{{Type: "zip"}, {Type: "github", Repository: "../repo", Ref: "main", Commit: origin.Commit}, {Type: "github", Repository: origin.Repository, Ref: "main", Commit: "main"}} {
		if _, err := m.CheckUpdates(context.Background(), bad, false); err != ErrInput {
			t.Fatal(bad, err)
		}
	}
}

func TestSourceUpdateCacheAndFailureRetainLastResult(t *testing.T) {
	m := updateFixture(t, "ahead")
	origin := updateOrigin()
	previous, _ := m.CheckUpdates(context.Background(), origin, false)
	var calls int
	m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) { calls++; return updateResponse(500, `{}`), nil })
	for _, force := range []bool{false, true} {
		value, _ := m.CheckUpdates(context.Background(), origin, force)
		if calls != 0 || !value.CheckedAt.Equal(previous.CheckedAt) {
			t.Fatal("cache not used", value, calls)
		}
	}
	m.updates.entries[origin].result.RetryAfter = time.Now().Add(-time.Minute)
	value, _ := m.CheckUpdates(context.Background(), origin, true)
	if calls != 1 || value.Error == "" || !value.CheckedAt.Equal(previous.CheckedAt) || value.Candidates[0].Commit != previous.Candidates[0].Commit || !value.RetryAfter.After(time.Now()) {
		t.Fatal(value, calls)
	}
	_, _ = m.CheckUpdates(context.Background(), origin, true)
	if calls != 1 {
		t.Fatal("failure backoff ignored")
	}
}

func TestSourceUpdateRateLimitSharedAcrossRepositories(t *testing.T) {
	m := updateFixture(t, "ahead")
	calls := 0
	m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		response := updateResponse(429, `{}`)
		response.Header.Set("Retry-After", "900")
		return response, nil
	})
	first, _ := m.CheckUpdates(context.Background(), updateOrigin(), false)
	origin := updateOrigin()
	origin.Repository = "other/repo"
	second, _ := m.CheckUpdates(context.Background(), origin, false)
	if calls != 1 || first.Error == "" || second.Error == "" || !second.CheckedAt.IsZero() || first.RetryAfter != second.RetryAfter {
		t.Fatal(first, second, calls)
	}
	if first.RetryAfter.Before(time.Now().Add(14 * time.Minute)) {
		t.Fatal(first.RetryAfter)
	}
}

func TestSourceUpdatesSingleFlightAndCanceledWaiter(t *testing.T) {
	m := updateFixture(t, "ahead")
	transport := m.HTTP.Transport
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		once.Do(func() { close(entered); <-proceed })
		return transport.RoundTrip(r)
	})
	done := make(chan UpdateCheck, 2)
	go func() { value, _ := m.CheckUpdates(context.Background(), updateOrigin(), false); done <- value }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.CheckUpdates(ctx, updateOrigin(), true); err != context.Canceled {
		t.Fatal(err)
	}
	go func() { value, _ := m.CheckUpdates(context.Background(), updateOrigin(), true); done <- value }()
	close(proceed)
	a, b := <-done, <-done
	if calls.Load() != 6 || a.CheckedAt != b.CheckedAt || a.Error != "" || b.Error != "" {
		t.Fatal(a, b, calls.Load())
	}
}

func TestSourceUpdateRedirectAndPrivateRepositoryRejected(t *testing.T) {
	for _, status := range []int{200, 302} {
		m := updateFixture(t, "ahead")
		calls := 0
		m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			response := updateResponse(status, `{"full_name":"owner/repo","default_branch":"main","private":true}`)
			response.Header.Set("Location", "https://elsewhere.test/secret")
			return response, nil
		})
		value, _ := m.CheckUpdates(context.Background(), updateOrigin(), false)
		if calls != 1 || value.Error == "" || !value.CheckedAt.IsZero() {
			t.Fatal(value, calls)
		}
	}
}
