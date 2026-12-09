package cloudflared

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDNSRefreshCacheReusesFreshPagesAndConcurrentReads(t *testing.T) {
	a, _, requests := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	// A fresh zone page must remain usable without contacting the configured upstream.
	base := a.DNSAPIBase
	a.DNSAPIBase = "http://127.0.0.1:1"
	if zones, err := a.refreshZones(context.Background(), dnsFixtureAccountID, 1, "", dnsRefreshMaxAge(true)); err != nil || zones.CacheMiss || len(zones.Items) != 1 {
		t.Fatalf("fresh zones were not reused: %+v %v", zones, err)
	}
	a.DNSAPIBase = base
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			page, err := a.refreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT", dnsRefreshMaxAge(true))
			if err != nil || len(page.Items) != 1 {
				t.Errorf("record refresh: %+v %v", page, err)
			}
		})
	}
	group.Wait()
	if requests.Load() != 1 {
		t.Fatalf("concurrent reads sent %d upstream requests", requests.Load())
	}
	if _, err := a.refreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT", dnsRefreshMaxAge(false)); err != nil || requests.Load() != 1 {
		t.Fatalf("immediate manual refresh did not reuse its page: %d %v", requests.Load(), err)
	}
	page, err := a.CachedRecords(dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT")
	if err != nil {
		t.Fatal(err)
	}
	credential, _, err := a.readDNSToken()
	if err != nil {
		t.Fatal(err)
	}
	page.CheckedAt = time.Now().Add(-2 * time.Minute)
	if err := a.saveRecordPage(credential, page); err != nil {
		t.Fatal(err)
	}
	if cached, err := a.CachedRecords(dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT"); err != nil || cached.Stale {
		t.Fatalf("two-minute-old records should still be fresh: %+v %v", cached, err)
	}
	if _, err := a.refreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT", dnsRefreshMaxAge(true)); err != nil || requests.Load() != 1 {
		t.Fatalf("automatic read ignored its cache: %d %v", requests.Load(), err)
	}
	if _, err := a.refreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT", dnsRefreshMaxAge(false)); err != nil || requests.Load() != 2 {
		t.Fatalf("manual refresh failed to fetch an older page: %d %v", requests.Load(), err)
	}
	if _, err := a.refreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "CNAME", dnsRefreshMaxAge(true)); err != nil || requests.Load() != 3 {
		t.Fatalf("different filters reused the wrong page: %d %v", requests.Load(), err)
	}
}

func TestDNSRateLimitCooldownPreservesCachedRecords(t *testing.T) {
	a, original, requests := dnsAPIFixture(t, dnsFixtureAccountID)
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	page, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT")
	if err != nil {
		t.Fatal(err)
	}
	var limitedRequests atomic.Int32
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitedRequests.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer limited.Close()
	a.DNSAPIBase = limited.URL + "/client/v4"
	for range 3 {
		if _, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT"); !errors.Is(err, ErrDNSRateLimited) {
			t.Fatalf("expected rate limit, got %v", err)
		}
	}
	if _, err := a.RefreshZones(context.Background(), dnsFixtureAccountID, 1, ""); !errors.Is(err, ErrDNSRateLimited) {
		t.Fatalf("zone refresh bypassed token cooldown: %v", err)
	}
	if limitedRequests.Load() != 1 {
		t.Fatalf("cooldown sent %d additional requests", limitedRequests.Load())
	}
	cached, err := a.CachedRecords(dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT")
	if err != nil || cached.CacheMiss || len(cached.Items) != 1 || !cached.CheckedAt.Equal(page.CheckedAt) {
		t.Fatalf("failed refresh discarded the previous page: %+v %v", cached, err)
	}
	if a.dnsRateDelay("Bearer different-fixture-token") != 0 {
		t.Fatal("cooldown leaked to a different token")
	}
	a.dnsRateMu.Lock()
	a.dnsRates[tokenFingerprint("Bearer fixture-dns-token")] = time.Now().Add(-time.Second)
	a.dnsRateMu.Unlock()
	a.DNSAPIBase = original.URL + "/client/v4"
	if _, err := a.RefreshRecords(context.Background(), dnsFixtureAccountID, dnsFixtureZoneID, 1, "", "TXT"); err != nil || requests.Load() != 2 {
		t.Fatalf("refresh did not recover after cooldown: %d %v", requests.Load(), err)
	}
}
