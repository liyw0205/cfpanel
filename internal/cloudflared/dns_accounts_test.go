package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const dnsFixtureAccountID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const dnsFixtureZoneID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const dnsFixtureRecordID = "cccccccccccccccccccccccccccccccc"

func dnsAPIFixture(t *testing.T, accountID string) (*Account, *httptest.Server, *atomic.Int32) {
	t.Helper()
	a, _ := accountFixture(t)
	recordRequests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/client/v4/user/tokens/verify":
			if r.Header.Get("Authorization") != "Bearer fixture-dns-token" && r.Header.Get("Authorization") != "Bearer replacement-token" {
				http.Error(w, "fixture rejected unexpected token", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{"status":"active"}}`))
		case r.URL.Path == "/client/v4/zones":
			if r.URL.Query().Get("account.id") != dnsFixtureAccountID || r.URL.Query().Get("per_page") != "20" {
				http.Error(w, "fixture received an unscoped zone request", http.StatusBadRequest)
				return
			}
			page := r.URL.Query().Get("page")
			name := "example.com"
			if r.URL.Query().Get("name") != "" {
				name = r.URL.Query().Get("name")
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + dnsFixtureZoneID + `","name":"` + name + `","status":"active","paused":false,"account":{"id":"` + accountID + `"}}],"result_info":{"page":` + page + `,"per_page":20,"total_pages":1,"total_count":1}}`))
		case r.URL.Path == "/client/v4/zones/"+dnsFixtureZoneID+"/dns_records":
			recordRequests.Add(1)
			if r.URL.Query().Get("per_page") != "50" {
				http.Error(w, "fixture received an unexpected record filter", http.StatusBadRequest)
				return
			}
			if r.URL.Query().Get("type") == "CNAME" {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + dnsFixtureRecordID + `","type":"CNAME","name":"old.example.com","content":"11111111-2222-4333-8444-555555555555.cfargotunnel.com","ttl":1,"proxied":true},{"id":"dddddddddddddddddddddddddddddddd","type":"CNAME","name":"other.example.com","content":"other-tunnel.cfargotunnel.com","ttl":1,"proxied":false}],"result_info":{"page":1,"per_page":50,"total_pages":1,"total_count":2}}`))
				return
			}
			if r.URL.Query().Get("type") != "TXT" {
				http.Error(w, "fixture received an unexpected record filter", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + dnsFixtureRecordID + `","type":"TXT","name":"_acme-challenge.example.com","content":"fixture text","ttl":1,"proxied":false}],"result_info":{"page":1,"per_page":50,"total_pages":1,"total_count":1}}`))
		case r.URL.Path == "/client/v4/zones/"+dnsFixtureZoneID+"/dns_records/"+dnsFixtureRecordID:
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"` + dnsFixtureRecordID + `","type":"CNAME","name":"old.example.com","content":"11111111-2222-4333-8444-555555555555.cfargotunnel.com","ttl":1,"proxied":true}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	a.DNSAPIBase = server.URL + "/client/v4"
	return a, server, recordRequests
}

func TestDNSTokenVerificationIsAccountScopedAndCachesFirstZonePage(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	status, count, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Configured || status.State != "verified" || status.Revision != 1 || count != 1 {
		t.Fatalf("unexpected token verification result: %+v count=%d", status, count)
	}
	page := a.CachedZones(dnsFixtureAccountID, 1, "")
	if page.CacheMiss || page.Stale || len(page.Items) != 1 || page.Items[0].ID != dnsFixtureZoneID || page.Items[0].AccountID != dnsFixtureAccountID {
		t.Fatalf("verified zone page was not cached: %+v", page)
	}
	data, err := json.Marshal(status)
	if err != nil || strings.Contains(string(data), "fixture-dns-token") {
		t.Fatalf("DNS token escaped through public status: %s %v", data, err)
	}
}

func TestDNSRejectsZoneIdentityFromAnotherAccount(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, strings.Repeat("d", 32))
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); !errors.Is(err, ErrDNSInvalidResponse) {
		t.Fatalf("zone from another account was accepted: %v", err)
	}
	if credential, _, err := a.readDNSToken(); err != nil || credential.Token != "" {
		t.Fatal("unverified token was persisted")
	}
}

func TestDNSRecordReadRequiresCachedAccountZoneAndCachesBoundedPage(t *testing.T) {
	a, _, requests := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	page, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT")
	if err != nil {
		t.Fatal(err)
	}
	if page.ZoneName != "example.com" || len(page.Items) != 1 || page.Items[0].Name != "_acme-challenge.example.com" || page.Items[0].Content != "fixture text" {
		t.Fatalf("unexpected record page: %+v", page)
	}
	cached, err := a.CachedRecords(dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT")
	if err != nil || cached.CacheMiss || cached.Stale || len(cached.Items) != 1 {
		t.Fatalf("record page not cached: %+v %v", cached, err)
	}
	if _, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, strings.Repeat("e", 32), 1, "", "TXT"); !errors.Is(err, ErrDNSZoneNotFound) {
		t.Fatalf("unlisted zone ID was accepted: %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("unlisted zone reached the upstream API: %d requests", requests.Load())
	}
}

func TestTunnelDNSDiscoveryScansOnlySelectedVerifiedZones(t *testing.T) {
	a, _, requests := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	tunnelID := "11111111-2222-4333-8444-555555555555"
	items, err := a.DiscoverTunnelDNS(context.Background(), dnsFixtureAccountID, tunnelID, []string{dnsFixtureZoneID})
	if err != nil || len(items) != 1 {
		t.Fatalf("selected zone scan failed: items=%+v err=%v", items, err)
	}
	if items[0].ZoneID != dnsFixtureZoneID || items[0].RecordID != dnsFixtureRecordID || items[0].Name != "old.example.com" || !items[0].Proxied {
		t.Fatalf("unexpected discovered tunnel record: %+v", items[0])
	}
	if _, err := a.DiscoverTunnelDNS(context.Background(), dnsFixtureAccountID, tunnelID, []string{strings.Repeat("e", 32)}); !errors.Is(err, ErrDNSZoneNotFound) {
		t.Fatalf("unverified zone scan was accepted: %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("unverified zone reached Cloudflare: %d requests", requests.Load())
	}
}

func TestTunnelDNSBindingVerificationRechecksCurrentRecord(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	candidate, err := a.VerifyTunnelDNSRecord(context.Background(), dnsFixtureAccountID, "11111111-2222-4333-8444-555555555555", dnsFixtureZoneID, dnsFixtureRecordID)
	if err != nil || candidate.Name != "old.example.com" || candidate.Target != "11111111-2222-4333-8444-555555555555.cfargotunnel.com" {
		t.Fatalf("valid tunnel DNS record was not verified: %+v %v", candidate, err)
	}
}

func TestDNSCacheIsBoundToTokenEvenWhenRevisionMatches(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	credential, _, err := a.readDNSToken()
	if err != nil {
		t.Fatal(err)
	}
	credential.Token = "replacement-token"
	credential.CheckedAt = time.Now().UTC()
	if err := a.Store.WriteJSON(a.path("dns-token.json"), credential); err != nil {
		t.Fatal(err)
	}
	page := a.CachedZones(dnsFixtureAccountID, 1, "")
	if !page.CacheMiss || len(page.Items) != 0 {
		t.Fatalf("cache from an earlier token leaked across a matching revision: %+v", page)
	}
}

func TestClearingDNSTokenRemovesZoneAndRecordCaches(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	status, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT"); err != nil {
		t.Fatal(err)
	}
	if err := a.ClearDNSToken(status.Revision); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dns/zones.json", "dns/records.json"} {
		if _, err := os.Stat(a.Store.Path(a.path(name))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DNS cache %s remained after clearing the token: %v", name, err)
		}
	}
}

func TestDNSQueryNormalizers(t *testing.T) {
	if got, err := NormalizeZoneSearch(" EXAMPLE.com "); err != nil || got != "example.com" {
		t.Fatalf("zone search normalization: %q %v", got, err)
	}
	for _, search := range []string{"example..com", "-example.com", "example.com.", "example.com/path", "例子.com"} {
		if _, err := NormalizeZoneSearch(search); err == nil {
			t.Fatalf("accepted invalid zone search %q", search)
		}
	}
	if got, err := NormalizeDNSRecordSearch("_dmarc.EXAMPLE.com", "example.com"); err != nil || got != "_dmarc.example.com" {
		t.Fatalf("record name normalization: %q %v", got, err)
	}
	if _, err := NormalizeDNSRecordSearch("example.com.evil.test", "example.com"); err == nil {
		t.Fatal("accepted record name outside selected zone")
	}
}
