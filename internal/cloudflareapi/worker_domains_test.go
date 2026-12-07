package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestWorkerDomainListingNeverReturnsPartialOrMixedIdentity(t *testing.T) {
	accountID, zoneID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, scenario := range []string{"complete", "failed-second-page", "duplicate", "malformed-hostname", "foreign-zone"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if page == 2 && scenario == "failed-second-page" {
					w.WriteHeader(403)
					return
				}
				id := strings.Repeat("c", 32)
				if page == 2 && scenario != "duplicate" {
					id = strings.Repeat("d", 32)
				}
				hostname := "app.example.com"
				if scenario == "malformed-hostname" {
					hostname = "https://evil.example.com/path"
				}
				var items any = []map[string]any{{"id": id, "hostname": hostname, "zone_id": zoneID, "zone_name": "example.com", "service": "fixture-worker"}}
				if strings.HasPrefix(r.URL.Path, "/zones") {
					owner := accountID
					if scenario == "foreign-zone" {
						owner = strings.Repeat("f", 32)
					}
					items = []map[string]any{{"id": id, "name": "example.com", "account": map[string]string{"id": owner}}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": page, "total_pages": 2, "total_count": 2}})
			}))
			defer server.Close()
			client := New()
			client.BaseURL = server.URL
			if scenario == "foreign-zone" {
				if items, err := client.WorkerZones(context.Background(), "fixture", accountID); err == nil || len(items) != 0 {
					t.Fatalf("foreign account accepted: %+v %v", items, err)
				}
				return
			}
			items, err := client.WorkerDomains(context.Background(), "fixture", accountID)
			if scenario == "complete" {
				if err != nil || len(items) != 2 || items[0].Fingerprint == "" {
					t.Fatalf("complete domain list: %+v %v", items, err)
				}
			} else if err == nil || len(items) != 0 {
				t.Fatalf("unsafe partial list: %+v %v", items, err)
			}
		})
	}
}

func TestWorkerHostnameNormalization(t *testing.T) {
	for _, input := range []string{"https://app.example.com", "*.example.com", "app.example.com/path", "app..example.com", "-app.example.com", "app.example.com:443", "example.com.."} {
		if value, err := NormalizeWorkerHostname(input); err == nil {
			t.Fatalf("accepted hostname %q as %q", input, value)
		}
	}
	if value, err := NormalizeWorkerHostname(" App.Example.com. "); err != nil || value != "app.example.com" {
		t.Fatalf("hostname normalization: %q %v", value, err)
	}
}
