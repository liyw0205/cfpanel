package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerRoutePatterns(t *testing.T) {
	for _, item := range []struct{ input, pattern, host string }{
		{" HTTPS://*.Example.COM/API/* ", "https://*.example.com/API/*", "example.com"},
		{"*example.com/*", "*example.com/*", "example.com"},
		{"api.example.com/path", "api.example.com/path", "api.example.com"},
		{"example.com", "example.com", "example.com"},
		{"http://example.com/", "http://example.com/", "example.com"},
	} {
		pattern, host, err := NormalizeWorkerRoute(item.input)
		if err != nil || pattern != item.pattern || host != item.host {
			t.Fatalf("%q: %q %q %v", item.input, pattern, host, err)
		}
	}
	for _, input := range []string{"", "*/*", "*.com/*", "http://example.com:80/*", "ftp://example.com/*", "a.*.example.com/*", "example.com/a*b", "example.com/a**", "example.com/*?x=1", "example.com/#hash", ".example.com/*", "https://user@example.com/*", "example.com./*", "example.com/white space", "example.com/\x7f", "https://例子.com/*"} {
		if _, _, err := NormalizeWorkerRoute(input); err == nil {
			t.Fatalf("accepted invalid route %q", input)
		}
	}
}

func TestWorkerAccessRejectsIncompleteState(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	result, info := any([]any{}), map[string]any{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": info})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	ctx := context.Background()
	for _, data := range []any{nil, []any{map[string]any{"id": "bad", "pattern": "example.com/*"}}, []any{map[string]any{"id": accountID, "pattern": "example.com/*", "script": "../other"}}} {
		result = data
		if _, err := client.WorkerRoutes(ctx, "fixture", accountID); err == nil {
			t.Fatal("incomplete route list accepted")
		}
	}
	result = []any{}
	info = map[string]any{"total_count": 1}
	if _, err := client.WorkerRoutes(ctx, "fixture", accountID); err == nil {
		t.Fatal("partial route list accepted")
	}
	info = map[string]any{}
	result = []any{map[string]any{"id": accountID, "pattern": "example.com/*", "script": nil, "future_setting": true}}
	items, err := client.WorkerRoutes(ctx, "fixture", accountID)
	if err != nil || len(items) != 1 || items[0].Editable || items[0].Script != "" {
		t.Fatal("unknown route fields not read-only")
	}
	for _, data := range []any{map[string]any{}, map[string]any{"enabled": false}, map[string]any{"enabled": nil, "previews_enabled": false}} {
		result = data
		if _, err := client.ReadWorkerDev(ctx, "fixture", accountID, "fixture-worker"); err == nil {
			t.Fatal("missing boolean became disabled")
		}
	}
}
