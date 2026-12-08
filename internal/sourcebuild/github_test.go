package sourcebuild

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/store"
)

type githubTransport func(*http.Request) (*http.Response, error)

func (f githubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGitHubRepositoryAndRefNormalization(t *testing.T) {
	for _, value := range []string{"owner/repo", "https://github.com/owner/repo", "https://github.com/owner/repo.git/"} {
		result, err := NormalizeGitHub(GitHubRequest{Repository: value, Ref: " feature/test "})
		if err != nil || result.Repository != "owner/repo" || result.Ref != "feature/test" {
			t.Fatal(result, err)
		}
	}
	for _, value := range []string{"http://github.com/owner/repo", "https://github.com.evil/owner/repo", "https://user@github.com/owner/repo", "https://github.com/owner/repo?ref=main", "https://github.com/owner/repo#main", "https://github.com/owner%2Frepo", "owner/..", "owner/.", "owner/repo/tree/main", "../repo"} {
		if _, err := NormalizeGitHub(GitHubRequest{Repository: value}); err == nil {
			t.Fatal("accepted repository", value)
		}
	}
	for _, ref := range []string{"-main", "../main", "main..test", "main\n", "main@{1}", "https://github.com", strings.Repeat("a", 257)} {
		if validRef(ref) {
			t.Fatal("accepted ref", ref)
		}
	}
}

func TestGitHubImportPinsCommitAndRetainsOrigin(t *testing.T) {
	for _, ref := range []string{"", "feature/test", "v1.2.3", strings.Repeat("b", 40)} {
		t.Run("ref="+ref, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m := New(s)
			sha, requests := strings.Repeat("b", 40), []string{}
			archive := sourceZIP(t, map[string]string{"repo/src/index.ts": "export default {}"})
			m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Method != "GET" {
					t.Fatal("credentials or mutation sent", r.URL)
				}
				requests = append(requests, r.URL.String())
				body := []byte(`{"full_name":"owner/repo","default_branch":"main","private":false}`)
				if len(requests) == 2 {
					if r.Header.Get("Accept") != "application/vnd.github.sha" {
						t.Fatal("commit not resolved as SHA")
					}
					body = []byte(sha + "\n")
				}
				if len(requests) == 3 {
					if r.URL.String() != "https://codeload.github.com/owner/repo/zip/"+sha {
						t.Fatal("mutable ref downloaded", r.URL)
					}
					body = archive
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
			})
			var phases []string
			result, err := m.ImportGitHub(context.Background(), GitHubRequest{Repository: "owner/repo", Ref: ref}, func(phase string) error { phases = append(phases, phase); return nil })
			wantRef := ref
			if wantRef == "" {
				wantRef = "main"
			}
			if err != nil || result.Origin == nil || result.Origin.Ref != wantRef || result.Origin.Commit != sha || len(requests) != 3 || len(phases) != 3 {
				t.Fatal(result, requests, phases, err)
			}
			origin, err := New(s).origin(result.ID)
			if err != nil || origin == nil || *origin != *result.Origin {
				t.Fatal("origin not durable", origin, err)
			}
		})
	}
}

func TestGitHubImportFailuresNeverFollowRedirectsOrCacheArtifacts(t *testing.T) {
	for _, mode := range []string{"redirect", "private", "limited", "invalid-sha", "wrong-sha", "invalid-zip", "unsafe-zip", "oversized", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m := New(s)
			count := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.HTTP.Transport = githubTransport(func(r *http.Request) (*http.Response, error) {
				count++
				status, length := 200, int64(-1)
				body := []byte(`{"full_name":"owner/repo","default_branch":"main","private":false}`)
				if mode == "redirect" {
					status = 302
				}
				if mode == "limited" {
					status = 429
				}
				if mode == "private" {
					body = []byte(`{"full_name":"owner/repo","default_branch":"main","private":true}`)
				}
				if count == 2 {
					body = []byte(strings.Repeat("b", 40))
					if mode == "invalid-sha" {
						body = []byte(`{"sha":"not-a-sha"}`)
					}
				}
				if count == 3 {
					body = []byte("not-a-zip")
					if mode == "unsafe-zip" {
						body = sourceZIP(t, map[string]string{"repo/.env": "secret"})
					}
					if mode == "oversized" {
						length = MaxArchive + 1
					}
				}
				if mode == "cancel" {
					cancel()
					return nil, ctx.Err()
				}
				return &http.Response{StatusCode: status, ContentLength: length, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{"Location": []string{"https://other.test/archive"}}}, nil
			})
			request := GitHubRequest{Repository: "owner/repo"}
			if mode == "wrong-sha" {
				request.Ref = strings.Repeat("c", 40)
			}
			_, err = m.ImportGitHub(ctx, request, func(string) error { return nil })
			if err == nil || mode == "cancel" && !errors.Is(err, context.Canceled) || mode == "redirect" && count != 1 {
				t.Fatal("failure accepted or redirect followed", count, err)
			}
			if entries, _ := os.ReadDir(s.Path("source-build/sources")); len(entries) != 0 {
				t.Fatal("failed source cached")
			}
		})
	}
}

func TestGitHubImportPublicSmoke(t *testing.T) {
	if os.Getenv("CFPANEL_TEST_GITHUB") != "1" {
		t.Skip("public read-only smoke test is opt-in")
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	result, err := New(s).ImportGitHub(context.Background(), GitHubRequest{Repository: "octocat/Hello-World"}, func(string) error { return nil })
	if err != nil || result.Origin == nil || result.Origin.Type != "github" || !commitPattern.MatchString(result.Origin.Commit) || result.Files < 1 {
		t.Fatal(result, err)
	}
	t.Logf("public source pinned to %s; %d files, %d bytes; no build/deployment", result.Origin.Commit, result.Files, result.Bytes)
}
