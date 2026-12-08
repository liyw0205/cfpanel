package cloudflareapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResourceCreationRejectsInvalidNamesBeforeRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; w.WriteHeader(500) }))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	for _, item := range []struct{ kind, name, jurisdiction string }{
		{"kv_namespace", "", ""}, {"kv_namespace", " padded ", ""}, {"kv_namespace", "line\nfeed", ""},
		{"kv_namespace", strings.Repeat("a", 257), ""}, {"d1", "bad/name", ""}, {"d1", "valid", "eu"},
		{"r2_bucket", "UPPER", ""}, {"r2_bucket", "a", ""}, {"r2_bucket", "bucket-", ""}, {"r2_bucket", "bucket", "invalid"},
	} {
		if _, err := client.CreateWorkerResource(context.Background(), "token", strings.Repeat("a", 32), item.kind, item.name, item.jurisdiction); err == nil {
			t.Errorf("accepted %+v", item)
		}
	}
	if requests != 0 {
		t.Fatal("invalid inputs reached Cloudflare")
	}
}

func TestResourceCreationDoesNotRetryOrTrustMismatchedResponse(t *testing.T) {
	for _, response := range []string{
		`{"success":true,"result":{"id":"11111111111111111111111111111111","title":"other"}}`,
		`{"success":true,"result":{}}`, `{"success":`,
	} {
		requests := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++; _, _ = w.Write([]byte(response)) }))
		client := New()
		client.BaseURL = server.URL
		if _, err := client.CreateWorkerResource(context.Background(), "token", strings.Repeat("a", 32), "kv_namespace", "requested", ""); err == nil {
			t.Fatal("mismatched creation accepted")
		}
		server.Close()
		if requests != 1 {
			t.Fatal("create retried")
		}
	}
}
