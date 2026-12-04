package cloudflared

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
