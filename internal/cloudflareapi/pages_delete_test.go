package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestPagesDeletionPreviewIdentityAndProtocol(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	projectID, domainID, status := "project-1", "domain-1", "pending"
	readCount, writes, drift := 0, 0, false
	remote := "/accounts/" + accountID + "/pages/projects/fixture"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong token")
		}
		var result any
		switch {
		case r.Method == "GET" && r.URL.Path == remote:
			readCount++
			id := projectID
			if drift && readCount%2 == 0 {
				id = "replacement"
			}
			result = map[string]any{"id": id, "name": "fixture", "production_branch": "main", "created_on": "2026-01-01T00:00:00Z", "subdomain": "fixture.pages.dev", "domains": []string{"fixture.pages.dev"}, "uses_functions": true, "source": map[string]string{"type": "github"}, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
		case r.Method == "GET" && r.URL.Path == remote+"/domains":
			d := pagesDomainFixture(domainID, "site.example.com")
			d["status"] = status
			result = []any{d}
		case r.Method == "DELETE" && r.URL.Path == remote:
			writes++
			if r.URL.RawQuery != "" || r.ContentLength > 0 {
				t.Error("unexpected force/body")
			}
		default:
			t.Error("unexpected endpoint/method", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	read := func() PagesDeletePreview {
		t.Helper()
		p, err := client.ReadPagesDeletePreview(context.Background(), "fixture-token", accountID, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	initial := read()
	status = "active"
	if read().Fingerprint != initial.Fingerprint {
		t.Fatal("validation progress invalidated preview")
	}
	domainID = "replacement-domain"
	if read().Fingerprint == initial.Fingerprint {
		t.Fatal("domain replacement missed")
	}
	domainID = "domain-1"
	projectID = "replacement-project"
	if read().Fingerprint == initial.Fingerprint {
		t.Fatal("project replacement missed")
	}
	drift = true
	readCount = 0
	if _, err := client.ReadPagesDeletePreview(context.Background(), "fixture-token", accountID, "fixture"); err == nil {
		t.Fatal("in-flight project drift accepted")
	}
	if err := client.DeletePagesProject(context.Background(), "fixture-token", accountID, "fixture"); err != nil || writes != 1 {
		t.Fatal("official null delete response failed", err)
	}
	if err := client.DeletePagesProject(context.Background(), "fixture-token", accountID, "../fixture"); err == nil || writes != 1 {
		t.Fatal("unsafe project path")
	}
}

func TestPagesListWithoutMetadataRequiresLastPage(t *testing.T) {
	for _, mode := range []string{"complete", "second-page-fails", "duplicate", "null"} {
		t.Run(mode, func(t *testing.T) {
			pages := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				pages++
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if page == 2 && mode == "second-page-fails" {
					w.WriteHeader(403)
					return
				}
				var result any = []any{}
				if page == 1 {
					items := []any{}
					for i := 0; i < 100; i++ {
						items = append(items, map[string]string{"name": fmt.Sprintf("project-%d", i)})
					}
					result = items
				} else if mode == "duplicate" {
					result = []any{map[string]string{"name": "project-0"}}
				} else if mode == "null" {
					result = nil
				} else {
					result = []any{map[string]string{"name": "last-project"}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.ListApplications(context.Background(), "fixture-token", strings.Repeat("a", 32), "pages")
			if mode == "complete" {
				if err != nil || len(items) != 101 || pages != 2 {
					t.Fatal("second page missing", len(items), pages, err)
				}
			} else if err == nil || items != nil {
				t.Fatal("partial list accepted as complete", mode, len(items))
			}
		})
	}
}
