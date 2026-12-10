package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAPINeverFollowsCredentialRedirectOrEchoesErrors(t *testing.T) {
	var redirected atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer destination.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, destination.URL, 302)
			return
		}
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"fixture-secret echo"}]}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	for _, endpoint := range []string{"/redirect", "/forbidden"} {
		_, err := client.JSON(context.Background(), "fixture-secret", "GET", endpoint, nil, nil)
		var apiErr *Error
		if !errors.As(err, &apiErr) || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatalf("unsafe error: %v", err)
		}
		if endpoint == "/forbidden" && !strings.Contains(err.Error(), "账号资源范围") {
			t.Fatalf("permission denial lacks actionable scope guidance: %v", err)
		}
	}
	if redirected.Load() != 0 {
		t.Fatal("bearer request followed redirect")
	}
}

func TestDiscoveryReadsAllPagesAndRejectsPartialOrDuplicateResponses(t *testing.T) {
	account := strings.Repeat("a", 32)
	var duplicate, fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-token" || r.URL.Path != "/accounts/"+account+"/pages/projects" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		if r.URL.Query().Get("per_page") != "10" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000}]}`))
			return
		}
		page := 1
		if r.URL.Query().Get("page") == "2" {
			page = 2
		}
		if page == 2 && fail.Load() {
			w.WriteHeader(503)
			return
		}
		name := "first"
		if page == 2 && !duplicate.Load() {
			name = "second"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []any{map[string]any{"name": name, "canonical_deployment": map[string]string{"url": "javascript:alert(1)"}}}, "result_info": map[string]int{"page": page, "total_pages": 2, "total_count": 2}})
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	items, err := client.ListApplications(context.Background(), "fixture-token", account, "pages")
	if err != nil || len(items) != 2 || items[0].URL != "" {
		t.Fatalf("pagination: %+v %v", items, err)
	}
	duplicate.Store(true)
	if _, err := client.ListApplications(context.Background(), "fixture-token", account, "pages"); err == nil {
		t.Fatal("accepted repeated page")
	}
	duplicate.Store(false)
	fail.Store(true)
	if items, err := client.ListApplications(context.Background(), "fixture-token", account, "pages"); err == nil || items != nil {
		t.Fatal("returned incomplete list as success")
	}
}
