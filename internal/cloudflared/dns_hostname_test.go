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

func TestHostnameDNSPreviewAndWriteGuard(t *testing.T) {
	a, _ := dnsWriteFixture(t)
	preview, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, "site.example.com", "")
	if err != nil || len(preview.Zones) != 1 || preview.Zone == nil || preview.Zone.ID != dnsWriteFixtureZoneID || len(preview.Records) != 0 || !validDNSFingerprint(preview.Fingerprint) {
		t.Fatalf("invalid preview: %+v %v", preview, err)
	}
	request := DNSRecordWriteRequest{Input: DNSRecordInput{Type: "CNAME", Name: "site.example.com", Content: "fixture.pages.dev", TTL: 1, Proxied: true}, Page: 1, ExpectedPreview: strings.Repeat("0", 64)}
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("1", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", request); !errors.Is(err, ErrDNSWriteConflict) {
		t.Fatalf("stale preview allowed write: %v", err)
	}
	guardErr := errors.New("fixture project replaced")
	request.ExpectedPreview, request.BeforeWrite = preview.Fingerprint, func() error { return guardErr }
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("2", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", request); !errors.Is(err, guardErr) {
		t.Fatalf("identity guard ignored: %v", err)
	}
	if pending, err := a.PendingDNSWrites(""); err != nil || len(pending) != 0 {
		t.Fatalf("guard rejection created intent: %v %v", pending, err)
	}
	request.BeforeWrite = nil
	if result, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("3", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", request); err != nil || result["verified"] != true {
		t.Fatalf("valid preview failed: %v %v", result, err)
	}
	current, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, "site.example.com", preview.Zone.ID)
	if err != nil || len(current.Records) != 1 || current.Fingerprint == preview.Fingerprint {
		t.Fatalf("record drift missed: %+v %v", current, err)
	}
	outside, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, "site.other.test", "")
	if err != nil || outside.Zone != nil || len(outside.Zones) != 0 {
		t.Fatalf("external zone invented: %+v %v", outside, err)
	}
	if _, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, "site.example.com", strings.Repeat("f", 32)); !errors.Is(err, ErrDNSZoneNotFound) {
		t.Fatalf("unrelated zone accepted: %v", err)
	}
}

func TestHostnameDNSCompletePaginationAndZoneSelection(t *testing.T) {
	for _, mode := range []string{"complete", "short-zone-page", "zone-count-drift", "short-record-page", "duplicate-record", "invalid-page-count", "oversized-preview"} {
		t.Run(mode, func(t *testing.T) {
			a, _ := accountFixture(t)
			if err := a.Store.WriteJSON(a.path("dns-token.json"), DNSTokenCredential{Token: "fixture-dns-token", Revision: 1, CheckedAt: time.Now().UTC()}); err != nil {
				t.Fatal(err)
			}
			hostname, nestedID := "assets.site.example.com", strings.Repeat("d", 32)
			zones := make([]map[string]any, 21)
			for i := range zones {
				zones[i] = map[string]any{"id": fmt.Sprintf("%032x", i+1), "name": fmt.Sprintf("zone%d.test", i), "status": "active", "paused": false, "account": map[string]string{"id": dnsWriteFixtureAccountID}}
			}
			zones[0]["id"], zones[0]["name"] = dnsWriteFixtureZoneID, "example.com"
			zones[20]["id"], zones[20]["name"] = nestedID, "site.example.com"
			records := make([]dnsAPIRecord, 51)
			if mode == "oversized-preview" {
				records = make([]dnsAPIRecord, 160)
			}
			for i := range records {
				content := fmt.Sprintf("fixture-%d", i)
				if mode == "oversized-preview" {
					content = strings.Repeat("x", 4096)
				}
				records[i] = dnsAPIRecord{ID: fmt.Sprintf("%032x", i+1), Type: "TXT", Name: hostname, Content: content, TTL: 1}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-dns-token" {
					t.Error("preview sent an unexpected write or credential")
					http.Error(w, "invalid fixture request", 400)
					return
				}
				page, _ := strconv.Atoi(r.URL.Query().Get("page"))
				size, count, pages := DNSZonePageSize, len(zones), 2
				var items any
				switch {
				case r.URL.Path == "/zones":
					if r.URL.Query().Get("account.id") != dnsWriteFixtureAccountID {
						t.Error("zone query lost account scope")
					}
					if search := r.URL.Query().Get("name"); search != "" {
						filtered := []map[string]any{}
						for _, zone := range zones {
							if zone["name"] == search {
								filtered = append(filtered, zone)
							}
						}
						items, count, pages = filtered, len(filtered), 1
					} else {
						batch := zones[(page-1)*size : min(page*size, count)]
						if mode == "short-zone-page" && page == 1 {
							batch = batch[:len(batch)-1]
						}
						if mode == "zone-count-drift" && page == 2 {
							count = 20
						}
						items = batch
					}
				case strings.HasSuffix(r.URL.Path, "/dns_records"):
					if r.URL.Query().Get("name") != hostname {
						t.Error("record query lost exact hostname scope")
					}
					size, count = DNSRecordPageSize, len(records)
					pages = (count-1)/size + 1
					batch := append([]dnsAPIRecord(nil), records[(page-1)*size:min(page*size, count)]...)
					if mode == "short-record-page" && page == 1 {
						batch = batch[:len(batch)-1]
					}
					if mode == "duplicate-record" && page == 2 {
						batch[0].ID = records[0].ID
					}
					if mode == "invalid-page-count" {
						pages = 0
					}
					items = batch
				default:
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": page, "per_page": size, "total_pages": pages, "total_count": count}})
			}))
			t.Cleanup(server.Close)
			a.DNSAPIBase = server.URL
			preview, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, hostname, "")
			if mode != "complete" {
				if !errors.Is(err, ErrDNSInvalidResponse) || preview.Fingerprint != "" {
					t.Fatalf("incomplete preview became usable: %s %v", preview.Fingerprint, err)
				}
				return
			}
			if err != nil || len(preview.Zones) != 2 || preview.Zone == nil || preview.Zone.ID != nestedID || len(preview.Records) != len(records) {
				t.Fatalf("complete listing or longest matching zone lost: %+v %v", preview, err)
			}
			cached := a.CachedZones(dnsWriteFixtureAccountID, 1, "site.example.com")
			if cached.CacheMiss || len(cached.Items) != 1 || cached.Items[0].ID != nestedID {
				t.Fatalf("zone from later page not cached for writes: %+v", cached)
			}
			again, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, hostname, "")
			if err != nil || again.Fingerprint != preview.Fingerprint {
				t.Fatalf("unchanged preview fingerprint moved: %v", err)
			}
			parent, err := a.PreviewHostnameDNS(context.Background(), dnsWriteFixtureAccountID, hostname, dnsWriteFixtureZoneID)
			if err != nil || parent.Zone == nil || parent.Zone.ID != dnsWriteFixtureZoneID || parent.Fingerprint == preview.Fingerprint {
				t.Fatalf("explicit matching zone selection ignored: %+v %v", parent, err)
			}
		})
	}
}
