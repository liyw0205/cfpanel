package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReleaseListPaginatesLargeMetadataWithOneDeadline(t *testing.T) {
	all := make([]Release, 50)
	for i := range all {
		all[i] = Release{Tag: fmt.Sprintf("2026.12.%d", i), Body: strings.Repeat("x", 50<<10)}
	}
	body, _ := json.Marshal(all)
	if len(body) <= 2<<20 {
		t.Fatal("fixture must exceed the metadata limit as one response")
	}
	requests := 0
	var deadline time.Time
	c := ReleaseClient{Client: &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Query().Get("per_page") == "50" {
			return probeResponse(r, 200, body), nil
		}
		if r.Method != http.MethodGet || r.URL.Path != "/repos/cloudflare/cloudflared/releases" || r.URL.Query().Get("per_page") != "10" || r.URL.Query().Get("page") != strconv.Itoa(requests) || requests > 5 {
			t.Fatalf("wrong page request: %s", r.URL)
		}
		d, ok := r.Context().Deadline()
		if !ok || time.Until(d) > 20*time.Second {
			t.Fatal("release list lacks a bounded deadline")
		}
		if requests == 1 {
			deadline = d
		} else if !d.Equal(deadline) {
			t.Fatal("pagination resets the total deadline")
		}
		page, _ := json.Marshal(all[(requests-1)*10 : requests*10])
		return probeResponse(r, 200, page), nil
	})}}
	for i := 0; i < 2; i++ {
		items, err := c.List(context.Background())
		if err != nil || len(items) != 50 || requests != 5 {
			t.Fatalf("large list/cache failed: items=%d requests=%d error=%v", len(items), requests, err)
		}
		for i, item := range items {
			if item.Tag != all[i].Tag {
				t.Fatalf("release order changed: %s", item.Tag)
			}
		}
	}
}

func TestReleaseListFiltersAndStopsAtShortPage(t *testing.T) {
	all := make([]Release, 13)
	for i := range all {
		all[i].Tag = fmt.Sprintf("2026.12.%d", i)
	}
	all[0].Tag, all[1].Draft, all[2].Prerelease = "invalid", true, true
	all[10].Tag = all[3].Tag
	requests := 0
	c := ReleaseClient{Client: &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if requests > 2 {
			t.Fatal("continued after a short page")
		}
		end := min(requests*10, len(all))
		body, _ := json.Marshal(all[(requests-1)*10 : end])
		return probeResponse(r, 200, body), nil
	})}}
	items, err := c.List(context.Background())
	if err != nil || requests != 2 || len(items) != 9 || items[0].Tag != all[3].Tag || items[8].Tag != all[12].Tag {
		t.Fatalf("filter/order/short page failed: %+v requests=%d error=%v", items, requests, err)
	}
}

func TestReleaseListRejectsFailedOrUnboundedPagesWithoutPartialResults(t *testing.T) {
	for _, fault := range []string{"forbidden", "rate limit", "missing", "invalid JSON", "oversized body", "too many items", "deadline"} {
		t.Run(fault, func(t *testing.T) {
			requests := 0
			c := ReleaseClient{Client: &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					all := make([]Release, 10)
					for i := range all {
						all[i].Tag = fmt.Sprintf("2026.12.%d", i)
					}
					body, _ := json.Marshal(all)
					return probeResponse(r, 200, body), nil
				}
				status, body := 200, []byte("not JSON")
				switch fault {
				case "forbidden":
					status = 403
				case "rate limit":
					status = 429
				case "missing":
					status = 404
				case "oversized body":
					body = []byte(strings.Repeat(" ", (2<<20)+1))
				case "too many items":
					body, _ = json.Marshal(make([]Release, 11))
				case "deadline":
					return nil, context.DeadlineExceeded
				}
				return probeResponse(r, status, body), nil
			})}}
			items, err := c.List(context.Background())
			if err == nil || items != nil || requests != 2 {
				t.Fatalf("failed page returned partial results: items=%d requests=%d error=%v", len(items), requests, err)
			}
			if fault == "missing" && !errors.Is(err, ErrNoRelease) {
				t.Fatal("no-release classification lost")
			}
		})
	}
}

func TestReleaseListEmptyAndCancelled(t *testing.T) {
	requests := 0
	c := ReleaseClient{Client: &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		return probeResponse(r, 200, []byte("[]")), nil
	})}}
	items, err := c.List(context.Background())
	if err != nil || items == nil || len(items) != 0 || requests != 1 {
		t.Fatalf("empty list failed: %+v requests=%d error=%v", items, requests, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.List(ctx); !errors.Is(err, context.Canceled) || requests != 1 {
		t.Fatalf("cancelled list reused cache or network: requests=%d error=%v", requests, err)
	}
}

func TestReleaseCacheIsBounded(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(Release{Tag: strings.TrimPrefix(r.URL.Path, "/releases/tags/")})
	}))
	defer fixture.Close()
	c := ReleaseClient{APIBase: fixture.URL, AllowURL: func(raw string) bool { return strings.HasPrefix(raw, fixture.URL+"/") }}
	for i := 0; i < 70; i++ {
		if _, err := c.Fetch(context.Background(), fmt.Sprintf("2026.11.%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.cache) > 64 {
		t.Fatalf("unbounded cache: %d", len(c.cache))
	}
}

func TestVersionAndFailedCheckStatus(t *testing.T) {
	if Compare("2026.9.1", "2026.11.2") >= 0 {
		t.Fatal("version comparison is lexical")
	}
	for _, tag := range []string{"../v1.0.0", "1.0", "v1.0.0/evil", "not-a-version"} {
		if ValidTag(tag) {
			t.Fatalf("invalid tag: %s", tag)
		}
	}
	a, _ := accountFixture(t)
	a.Binary.info = Info{Latest: "2026.11.2", CheckedAt: time.Now(), Error: "fixture network failure"}
	if !a.Binary.CachedInfo().Stale {
		t.Fatal("failed check reported fresh")
	}
}
