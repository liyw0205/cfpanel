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
	"sync/atomic"
	"testing"
	"time"
)

const scanFixtureTunnel = "11111111-2222-4333-8444-555555555555"

type scanFixture struct {
	account   *Account
	zones     []string
	mode      atomic.Value
	active    atomic.Int32
	maxActive atomic.Int32
	requests  atomic.Int32
}

func newScanFixture(t *testing.T, zones, pages int) *scanFixture {
	t.Helper()
	a, _ := accountFixture(t)
	f := &scanFixture{account: a}
	f.mode.Store("")
	zoneItems := []map[string]any{}
	for index := 0; index < zones; index++ {
		id := fmt.Sprintf("%032x", index+1)
		f.zones = append(f.zones, id)
		zoneItems = append(zoneItems, map[string]any{"id": id, "name": fmt.Sprintf("zone%d.example", index), "status": "active", "account": map[string]string{"id": dnsFixtureAccountID}})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("scan attempted %s", r.Method)
			w.WriteHeader(405)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-dns-token" {
			t.Error("unscoped scan request")
			w.WriteHeader(401)
			return
		}
		n := f.active.Add(1)
		defer f.active.Add(-1)
		for previous := f.maxActive.Load(); n > previous && !f.maxActive.CompareAndSwap(previous, n); previous = f.maxActive.Load() {
		}
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/client/v4/")
		if path == "user/tokens/verify" {
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"status": "active"}})
			return
		}
		if path == "zones" {
			if r.URL.Query().Get("account.id") != dnsFixtureAccountID {
				t.Error("missing account filter")
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			start := min(len(zoneItems), (page-1)*20)
			end := min(len(zoneItems), start+20)
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": zoneItems[start:end], "result_info": map[string]int{"page": page, "per_page": 20, "total_pages": (zones + 19) / 20, "total_count": zones}})
			return
		}
		parts := strings.Split(path, "/")
		if len(parts) < 2 {
			w.WriteHeader(404)
			return
		}
		index := -1
		for i, id := range f.zones {
			if id == parts[1] {
				index = i
			}
		}
		if index < 0 {
			w.WriteHeader(404)
			return
		}
		if len(parts) == 2 {
			if f.mode.Load() == "zone_changed" {
				w.WriteHeader(403)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": zoneItems[index]})
			return
		}
		if len(parts) == 4 {
			json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": parts[3], "type": "CNAME", "name": fmt.Sprintf("host50.zone%d.example", index), "content": scanFixtureTunnel + ".cfargotunnel.com", "ttl": 300, "proxied": false}})
			return
		}
		f.requests.Add(1)
		mode := f.mode.Load().(string)
		if mode == "limited" {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			return
		}
		if mode == "limited_once" && f.mode.CompareAndSwap("limited_once", "") {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		if r.URL.Query().Get("type") != "CNAME" || r.URL.Query().Get("per_page") != "50" {
			t.Error("unexpected scan filter")
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		totalPages := pages
		if mode == "changed" && page > 1 {
			totalPages++
		}
		items := make([]map[string]any, 0, 50)
		for offset := 0; offset < 50; offset++ {
			target := "unrelated.example.net"
			if offset == 0 {
				target = scanFixtureTunnel + ".cfargotunnel.com"
			}
			items = append(items, map[string]any{"id": fmt.Sprintf("%032x", page*50+offset), "type": "CNAME", "name": fmt.Sprintf("host%d.zone%d.example", page*50+offset, index), "content": target, "ttl": 300, "proxied": false})
		}
		json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": page, "per_page": 50, "total_pages": totalPages, "total_count": totalPages * 50}})
	}))
	t.Cleanup(server.Close)
	a.DNSAPIBase = server.URL + "/client/v4"
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestDNSScanExceedsLegacyLimitsAndPreservesExplicitScope(t *testing.T) {
	f := newScanFixture(t, 5, 25)
	result, err := f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Scope: "selected", ZoneIDs: f.zones[:4]}, nil)
	if err != nil || !result.Complete || result.Partial || result.Pages != 100 || result.CompletedZones != 4 || len(result.Items) != 100 || result.Cursor != "" {
		t.Fatalf("scan: %+v %v", result, err)
	}
	if f.maxActive.Load() > 3 {
		t.Fatalf("too many concurrent requests: %d", f.maxActive.Load())
	}
	for _, candidate := range result.Items {
		if candidate.ZoneID == f.zones[4] || candidate.AccountID != dnsFixtureAccountID {
			t.Fatal("scan exceeded selected scope")
		}
	}
}

func TestDNSScanRequestBudgetResumeAndSingleUseCursor(t *testing.T) {
	f := newScanFixture(t, 1, 205)
	result, err := f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Scope: "current", ZoneIDs: f.zones}, nil)
	if !errors.Is(err, ErrDNSScanPartial) || result.Complete || !result.Partial || result.Requests != 200 || result.Pages != 199 || result.Cursor == "" {
		t.Fatalf("bounded scan: %+v %v", result, err)
	}
	cursor := result.Cursor
	saved, err := f.account.DNSScanStatus(dnsFixtureAccountID, scanFixtureTunnel)
	if err != nil || saved.Cursor != cursor || len(saved.Items) != 199 {
		t.Fatalf("checkpoint: %+v %v", saved, err)
	}
	result, err = f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Cursor: cursor}, nil)
	if err != nil || !result.Complete || result.Pages != 205 || len(result.Items) != 6 || result.Requests != 7 {
		t.Fatalf("resume: %+v %v", result, err)
	}
	before := f.requests.Load()
	if _, err = f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Cursor: cursor}, nil); !errors.Is(err, ErrDNSScanCursor) {
		t.Fatalf("old cursor accepted: %v", err)
	}
	if f.requests.Load() != before {
		t.Fatal("replayed cursor reached upstream")
	}
}

func TestDNSScanInterruptionsNeverBecomeComplete(t *testing.T) {
	for _, mode := range []string{"changed", "limited", "cancelled", "identity_changed"} {
		t.Run(mode, func(t *testing.T) {
			f := newScanFixture(t, 1, 3)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "changed" || mode == "limited" {
				f.mode.Store(mode)
			}
			result, err := f.account.ScanTunnelDNS(ctx, dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Scope: "selected", ZoneIDs: f.zones}, func(progress DNSScanResult) error {
				if progress.Pages == 1 && mode == "cancelled" {
					cancel()
				}
				if progress.Pages == 1 && mode == "identity_changed" {
					credential, _, readErr := f.account.readDNSToken()
					if readErr != nil {
						return readErr
					}
					credential.Revision++
					return f.account.Store.WriteJSON(f.account.path("dns-token.json"), credential)
				}
				return nil
			})
			if err == nil || result.Complete || !result.Partial {
				t.Fatalf("partial scan became complete: %+v %v", result, err)
			}
			if (mode == "changed" || mode == "identity_changed") && result.Cursor != "" {
				t.Fatal("unsafe cursor remained resumable")
			}
			if mode == "limited" && (result.Reason != "rate_limited" || result.RetryAt == nil || result.Cursor == "") {
				t.Fatalf("rate limit was lost: %+v", result)
			}
			if mode == "cancelled" {
				if result.Cursor == "" || len(result.Items) != 1 {
					t.Fatal("cancelled scan lost checkpoint")
				}
				continued, err := f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Cursor: result.Cursor}, nil)
				if err != nil || !continued.Complete || continued.Pages != 3 {
					t.Fatalf("cancel resume: %+v %v", continued, err)
				}
			}
		})
	}
}

func TestDNSScanCursorBindsTokenProfileScopeAndExpiry(t *testing.T) {
	for _, change := range []string{"token", "profile", "tunnel", "expired", "zone_changed"} {
		t.Run(change, func(t *testing.T) {
			f := newScanFixture(t, 1, 2)
			ctx, cancel := context.WithCancel(context.Background())
			result, _ := f.account.ScanTunnelDNS(ctx, dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Scope: "selected", ZoneIDs: f.zones}, func(progress DNSScanResult) error {
				if progress.Pages == 1 {
					cancel()
				}
				return nil
			})
			cancel()
			var state dnsScanState
			if err := f.account.Store.ReadJSON(f.account.path(dnsScanStatePath), &state); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "token":
				credential, _, _ := f.account.readDNSToken()
				credential.Revision++
				f.account.Store.WriteJSON(f.account.path("dns-token.json"), credential)
			case "profile":
				state.Root = "cloudflare/accounts/" + strings.Repeat("f", 32)
			case "tunnel":
				state.TunnelID = "22222222-2222-4333-8444-555555555555"
			case "expired":
				state.Result.ExpiresAt = time.Now().Add(-time.Second)
			case "zone_changed":
				f.mode.Store("zone_changed")
			}
			if err := f.account.Store.WriteJSON(f.account.path(dnsScanStatePath), state); err != nil {
				t.Fatal(err)
			}
			continued, err := f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Cursor: result.Cursor}, nil)
			if err == nil || continued.Complete || continued.Cursor != "" {
				t.Fatalf("invalid continuation accepted: %+v %v", continued, err)
			}
		})
	}
}

func TestDNSScanAllScopeFreshZonesAndBoundedRetry(t *testing.T) {
	f := newScanFixture(t, 21, 1)
	f.mode.Store("limited_once")
	result, err := f.account.ScanTunnelDNS(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, DNSScanRequest{Scope: "all"}, nil)
	if err != nil || !result.Complete || result.ZoneCount != 21 || result.Pages != 21 || result.Requests != 45 {
		t.Fatalf("all accessible scan: %+v %v", result, err)
	}
	lastZone := f.zones[20]
	bound, err := f.account.VerifyTunnelDNSRecord(context.Background(), dnsFixtureAccountID, scanFixtureTunnel, lastZone, fmt.Sprintf("%032x", 50))
	if err != nil || bound.ZoneID != lastZone {
		t.Fatalf("uncached scanned zone cannot be verified for binding: %+v %v", bound, err)
	}
}
