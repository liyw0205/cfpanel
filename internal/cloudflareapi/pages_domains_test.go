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

func pagesDomainFixture(id, name string) map[string]any {
	return map[string]any{"id": id, "domain_id": "domain-" + id, "name": name, "status": "pending", "created_on": "2026-01-01T00:00:00Z", "zone_tag": "", "certificate_authority": "google", "validation_data": map[string]string{"status": "pending", "method": "txt", "txt_name": "_cf-custom-hostname." + name, "txt_value": "public-verification-value", "error_message": "must-not-leak"}, "verification_data": map[string]string{"status": "pending", "error_message": "must-not-leak"}, "unknown_secret": "must-not-leak"}
}

func TestPagesDomainProtocolAndCompleteLists(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	for _, scenario := range []string{"complete", "second-page-fails", "duplicate-name", "duplicate-id", "invalid-name", "missing-id", "null-list"} {
		t.Run(scenario, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-token" || r.URL.Path != "/accounts/"+accountID+"/pages/projects/fixture/domains" {
					t.Error("incorrect account, endpoint or token")
				}
				if r.URL.Query().Get("per_page") != "25" {
					w.WriteHeader(400)
					_, _ = w.Write([]byte(`{"success":false,"errors":[]}`))
					return
				}
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if page == 2 && scenario == "second-page-fails" {
					w.WriteHeader(403)
					return
				}
				name, id := "first.example.com", "first"
				if page == 2 {
					if scenario != "duplicate-name" {
						name = "second.example.com"
					}
					if scenario != "duplicate-id" {
						id = "second"
					}
				}
				item := pagesDomainFixture(id, name)
				if scenario == "invalid-name" {
					item["name"] = "https://example.com/path"
				}
				if scenario == "missing-id" {
					delete(item, "domain_id")
				}
				var result any = []any{item}
				if scenario == "null-list" {
					result = nil
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]int{"page": page, "total_pages": 2, "total_count": 2}})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.PagesDomains(context.Background(), "fixture-token", accountID, "fixture")
			if scenario != "complete" {
				if err == nil || len(items) != 0 {
					t.Fatalf("unsafe partial result: %+v %v", items, err)
				}
				return
			}
			if err != nil || len(items) != 2 || items[0].TXTValue == "" || items[0].Fingerprint == "" {
				t.Fatalf("list: %+v %v", items, err)
			}
			data, _ := json.Marshal(items)
			if strings.Contains(string(data), "must-not-leak") {
				t.Fatal("upstream diagnostics leaked")
			}
		})
	}
}

func TestPagesDomainsWithoutMetadataReadBeyondOfficialPageSize(t *testing.T) {
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Query().Get("per_page") != "25" {
			t.Error("wrong domain page size or remote mutation")
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		items := []any{}
		for i := (page - 1) * 25; i < page*25 && i < 26; i++ {
			items = append(items, pagesDomainFixture(fmt.Sprintf("id-%d", i), fmt.Sprintf("domain-%d.example.com", i)))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	items, err := client.PagesDomains(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
	if err != nil || reads != 2 || len(items) != 26 {
		t.Fatal("domain list stopped at the first page", len(items), reads, err)
	}
}

func TestPagesDomainMutationsAndIdentity(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/accounts/" + accountID + "/pages/projects/fixture/domains"
		if r.Method == "POST" {
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["name"] != "site.example.com" || r.URL.Path != base {
				t.Error("unexpected create payload")
			}
		} else if (r.Method != "DELETE" && r.Method != "PATCH") || r.URL.Path != base+"/site.example.com" {
			t.Error("unexpected hostname operation")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": pagesDomainFixture("identity", "site.example.com")})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	for _, action := range []string{"attach", "retry", "detach"} {
		if _, err := client.ChangePagesDomain(context.Background(), "fixture", accountID, "fixture", "site.example.com", action); err != nil {
			t.Fatal(action, err)
		}
	}
	for _, hostname := range []string{"fixture.pages.dev", "pages.dev", "*.example.com", "site.example.com/path", "site.example.com?x=1"} {
		if _, err := client.ChangePagesDomain(context.Background(), "fixture", accountID, "fixture", hostname, "detach"); err == nil {
			t.Fatal("unsafe hostname", hostname)
		}
	}
	raw := pagesDomainFixture("identity", "site.example.com")
	data, _ := json.Marshal(raw)
	before, _ := parsePagesDomain(data)
	raw["status"] = "active"
	raw["validation_data"] = map[string]string{"status": "active"}
	data, _ = json.Marshal(raw)
	after, _ := parsePagesDomain(data)
	if before.Fingerprint != after.Fingerprint {
		t.Fatal("validation progress changed binding identity")
	}
	raw["domain_id"] = "replacement"
	data, _ = json.Marshal(raw)
	after, _ = parsePagesDomain(data)
	if before.Fingerprint == after.Fingerprint {
		t.Fatal("replacement failed to change identity")
	}
}
