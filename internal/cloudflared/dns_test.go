package cloudflared

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDNSRoutesReadOnlyPaginationAndPreservation(t *testing.T) {
	a, _ := accountFixture(t)
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("private-fixture")); err != nil {
		t.Fatal(err)
	}
	denied := false
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer private-fixture" || r.URL.Path != "/zones/fixture-zone/dns_records" {
			t.Errorf("unexpected DNS request")
		}
		if denied {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"message":"private-fixture"}]}`))
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []map[string]string{{"name": "old.example.com", "type": "CNAME", "content": fixtureID + ".cfargotunnel.com."}, {"name": "other.example.com", "type": "CNAME", "content": "outside.example.com"}}, "result_info": map[string]int{"total_pages": 2}})
		} else {
			_, _ = w.Write([]byte(`{"success":true,"result":[],"result_info":{"total_pages":2}}`))
		}
	}))
	defer srv.Close()
	a.DNSClient, a.DNSAPIBase = srv.Client(), srv.URL
	if err := a.RefreshDNS(context.Background()); err != nil {
		t.Fatal(err)
	}
	routes, message := a.DNSRoutes()
	if calls != 2 || len(routes[fixtureID]) != 1 || routes[fixtureID][0] != "old.example.com" || message != "" {
		t.Fatalf("DNS result: %v %s calls=%d", routes, message, calls)
	}
	denied = true
	if err := a.RefreshDNS(context.Background()); err == nil {
		t.Fatal("permission failure accepted")
	}
	routes, message = a.DNSRoutes()
	if len(routes[fixtureID]) != 1 || message == "" || message == "private-fixture" {
		t.Fatal("failure lost cache or exposed response")
	}
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("changed")); err != nil {
		t.Fatal(err)
	}
	routes, _ = a.DNSRoutes()
	if len(routes) != 0 {
		t.Fatal("certificate change exposed old routes")
	}
}
