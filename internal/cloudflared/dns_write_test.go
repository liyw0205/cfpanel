package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

const dnsWriteFixtureAccountID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const dnsWriteFixtureZoneID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const dnsWriteFixtureRecordID = "cccccccccccccccccccccccccccccccc"

func dnsWriteFixture(t *testing.T) (*Account, func(bool, bool)) {
	t.Helper()
	a, _ := accountFixture(t)
	var mu sync.Mutex
	var records []dnsAPIRecord
	failCreate := false
	forbidWrite := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("CF-Ray", "fixture-ray-1")
		switch {
		case r.URL.Path == "/client/v4/user/tokens/verify":
			_, _ = w.Write([]byte(`{"success":true,"result":{"status":"active"}}`))
		case r.URL.Path == "/client/v4/zones":
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + dnsWriteFixtureZoneID + `","name":"example.com","status":"active","paused":false,"account":{"id":"` + dnsWriteFixtureAccountID + `"}}],"result_info":{"page":1,"per_page":20,"total_pages":1,"total_count":1}}`))
		case r.URL.Path == "/client/v4/zones/"+dnsWriteFixtureZoneID+"/dns_records":
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodGet:
				items := make([]dnsAPIRecord, 0, len(records))
				for _, record := range records {
					if search := r.URL.Query().Get("name"); search != "" && record.Name != search {
						continue
					}
					items = append(items, record)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": 1, "per_page": 50, "total_pages": 1, "total_count": len(items)}})
			case http.MethodPost:
				if forbidWrite {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				if failCreate {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				var input DNSRecordInput
				if json.NewDecoder(r.Body).Decode(&input) != nil {
					http.Error(w, "invalid fixture input", http.StatusBadRequest)
					return
				}
				record := dnsAPIRecord{ID: dnsWriteFixtureRecordID, Type: input.Type, Name: input.Name, Content: input.Content, TTL: input.TTL, Proxied: input.Proxied, Priority: input.Priority}
				records = append(records, record)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": record})
			default:
				http.NotFound(w, r)
			}
		case strings.HasPrefix(r.URL.Path, "/client/v4/zones/"+dnsWriteFixtureZoneID+"/dns_records/"):
			mu.Lock()
			defer mu.Unlock()
			id := strings.TrimPrefix(r.URL.Path, "/client/v4/zones/"+dnsWriteFixtureZoneID+"/dns_records/")
			index := -1
			for i, record := range records {
				if record.ID == id {
					index = i
					break
				}
			}
			if index < 0 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			switch r.Method {
			case http.MethodGet:
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": records[index]})
			case http.MethodPatch:
				if forbidWrite {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				var input DNSRecordInput
				if json.NewDecoder(r.Body).Decode(&input) != nil {
					http.Error(w, "invalid fixture input", http.StatusBadRequest)
					return
				}
				records[index] = dnsAPIRecord{ID: id, Type: input.Type, Name: input.Name, Content: input.Content, TTL: input.TTL, Proxied: input.Proxied, Priority: input.Priority}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": records[index]})
			case http.MethodDelete:
				if forbidWrite {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				records = append(records[:index], records[index+1:]...)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{}})
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	a.DNSAPIBase = server.URL + "/client/v4"
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsWriteFixtureAccountID, "fixture-dns-token", 0); err != nil {
		t.Fatal(err)
	}
	return a, func(fail, forbidden bool) {
		mu.Lock()
		failCreate = fail
		forbidWrite = forbidden
		mu.Unlock()
	}
}

func TestDNSWriteCreateUpdateDeleteAndVerifyWithoutReturningContent(t *testing.T) {
	a, _ := dnsWriteFixture(t)
	input := DNSRecordInput{Type: "A", Name: "www", Content: "203.0.113.10", TTL: 1}
	result, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("1", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
	if err != nil || result["verified"] != true {
		t.Fatalf("create was not verified: %#v %v", result, err)
	}
	if result["writeRequestId"] != "fixture-ray-1" || result["verificationRequestId"] != "fixture-ray-1" {
		t.Fatalf("Cloudflare request IDs were not recorded: %#v", result)
	}
	if status := a.DNSTokenStatus(); status.WriteState != "verified" || status.WriteCheckedAt == nil {
		t.Fatalf("successful DNS write did not update edit capability: %+v", status)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), input.Content) {
		t.Fatalf("write summary includes record content: %s", encoded)
	}
	page, err := a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Fingerprint == "" {
		t.Fatalf("verified create was not cached with a fingerprint: %+v %v", page, err)
	}
	input.Content = "203.0.113.11"
	result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("2", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "update", dnsWriteFixtureRecordID, DNSRecordWriteRequest{Input: input, ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1})
	if err != nil || result["verified"] != true {
		t.Fatalf("update was not verified: %#v %v", result, err)
	}
	page, err = a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Content != input.Content {
		t.Fatalf("updated record was not cached: %+v %v", page, err)
	}
	result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("3", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "delete", dnsWriteFixtureRecordID, DNSRecordWriteRequest{ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1, Confirm: true})
	if err != nil || result["verified"] != true {
		t.Fatalf("delete was not verified: %#v %v", result, err)
	}
	if pending, err := a.HasPendingDNSWrites(); err != nil || pending {
		t.Fatalf("completed writes remain pending: %v %v", pending, err)
	}
}

func TestUncertainDNSWriteBlocksMutationTokenChangesAndAccountRemoval(t *testing.T) {
	a, setFailure := dnsWriteFixture(t)
	setFailure(true, false)
	input := DNSRecordInput{Type: "A", Name: "api", Content: "203.0.113.20", TTL: 1}
	_, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("4", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
	var partial *tasks.PartialError
	if !errors.As(err, &partial) || !errors.Is(err, ErrDNSWriteUncertain) {
		t.Fatalf("uncertain write did not require review: %v", err)
	}
	if _, _, err := a.ConfigureDNSToken(context.Background(), dnsWriteFixtureAccountID, "replacement-token", 1); !errors.Is(err, ErrDNSWriteReviewRequired) {
		t.Fatalf("token replacement bypassed pending write: %v", err)
	}
	if err := a.ClearDNSToken(1); !errors.Is(err, ErrDNSWriteReviewRequired) {
		t.Fatalf("token removal bypassed pending write: %v", err)
	}
	_, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("5", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
	if !errors.Is(err, ErrDNSWriteReviewRequired) {
		t.Fatalf("same-name retry bypassed pending write: %v", err)
	}
	if err := a.DismissPendingDNSWrite(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, strings.Repeat("4", 24)); err != nil {
		t.Fatal(err)
	}
	if pending, err := a.HasPendingDNSWrites(); err != nil || pending {
		t.Fatalf("manual dismissal did not release pending write: %v %v", pending, err)
	}
}

func TestDNSWriteForbiddenPersistsCapabilityState(t *testing.T) {
	a, setFailure := dnsWriteFixture(t)
	setFailure(false, true)
	input := DNSRecordInput{Type: "A", Name: "blocked", Content: "203.0.113.30", TTL: 1}
	_, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("7", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
	if !errors.Is(err, ErrDNSWriteForbidden) {
		t.Fatalf("write permission rejection was misclassified: %v", err)
	}
	status := a.DNSTokenStatus()
	if status.WriteState != "forbidden" || status.WriteCheckedAt == nil {
		t.Fatalf("forbidden DNS edit capability was not recorded: %+v", status)
	}
}

func TestDNSWriteInputAndMetadataSafety(t *testing.T) {
	for _, tc := range []struct{ name, expected string }{{"@", "example.com"}, {"www", "www.example.com"}, {"*.api", "*.api.example.com"}, {"_dmarc.example.com.", "_dmarc.example.com"}} {
		got, err := NormalizeDNSRecordNameInput(tc.name, "example.com")
		if err != nil || got != tc.expected {
			t.Fatalf("name %q normalized to %q: %v", tc.name, got, err)
		}
	}
	if _, err := NormalizeDNSRecordNameInput("foreign.example.net.", "example.com"); err == nil {
		t.Fatal("an absolute name outside the zone was accepted")
	}
	for _, tc := range []struct{ name, expected string }{{"app", "app.example.com"}, {"*.api.example.com", "*.api.example.com"}} {
		got, err := NormalizeTunnelDNSNameInput(tc.name, "example.com")
		if err != nil || got != tc.expected {
			t.Fatalf("tunnel hostname %q normalized to %q: %v", tc.name, got, err)
		}
	}
	if _, err := NormalizeTunnelDNSNameInput("app.other.test", "example.com"); !errors.Is(err, ErrDNSInvalidSearch) {
		t.Fatalf("ingress hostname outside the selected zone was silently rewritten: %v", err)
	}
	priority := 10
	for _, input := range []DNSRecordInput{
		{Type: "A", Name: "www", Content: "203.0.113.10", TTL: 300},
		{Type: "AAAA", Name: "www", Content: "2001:db8::10", TTL: 1},
		{Type: "CNAME", Name: "www", Content: "Target.example.net.", TTL: 1, Proxied: true},
		{Type: "TXT", Name: "_test", Content: "  fixture text \"quoted\"  ", TTL: 120},
		{Type: "MX", Name: "@", Content: "mail.example.net", TTL: 3600, Priority: &priority},
	} {
		normalized, err := NormalizeDNSRecordInput(input, "example.com")
		if err != nil || input.Type == "TXT" && normalized.Content != input.Content {
			t.Fatalf("valid %s input rejected or text changed: %+v %v", input.Type, normalized, err)
		}
	}
	a, _ := dnsWriteFixture(t)
	input := DNSRecordInput{Type: "A", Name: "www", Content: "203.0.113.10", TTL: 1}
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("8", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("9", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1}); !errors.Is(err, ErrDNSRecordExists) {
		t.Fatalf("identical record was not rejected: %v", err)
	}
	input.Type, input.Content = "CNAME", "target.example.net"
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("a", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1}); !errors.Is(err, ErrDNSWriteConflict) {
		t.Fatalf("CNAME/A conflict was not rejected: %v", err)
	}
	if _, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("b", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "delete", dnsWriteFixtureRecordID, DNSRecordWriteRequest{ExpectedFingerprint: strings.Repeat("0", 64), Page: 1}); !errors.Is(err, ErrDNSWriteConflict) {
		t.Fatalf("stale fingerprint was accepted: %v", err)
	}
	record, err := normalizeDNSAPIRecord(dnsAPIRecord{ID: dnsWriteFixtureRecordID, Type: "A", Name: "www.example.com", Content: "203.0.113.10", TTL: 1, Settings: map[string]json.RawMessage{"ipv6_only": json.RawMessage("true")}}, DNSZone{Name: "example.com"})
	if err != nil || !record.ReadOnly {
		t.Fatalf("advanced settings were not marked read-only: %+v %v", record, err)
	}
}

func TestAccountRemovalIsBlockedByPendingDNSWrite(t *testing.T) {
	a, _ := accountFixture(t)
	registry, err := NewAccountRegistry(a.Store, a.Binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := registry.Create("Fixture DNS account")
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.SetIdentity(profile.ID, dnsWriteFixtureAccountID); err != nil {
		t.Fatal(err)
	}
	profile, _ = registry.Profile(profile.ID)
	account := registry.Account(profile.ID)
	intent := dnsWriteIntent{ID: strings.Repeat("6", 24), AccountID: dnsWriteFixtureAccountID, ZoneID: dnsWriteFixtureZoneID, ZoneName: "example.com", Operation: "create", Name: "api.example.com", RecordType: "A", Desired: &DNSRecordInput{Type: "A", Name: "api.example.com", Content: "203.0.113.20", TTL: 1}, CreatedAt: time.Now().UTC(), State: "needs_review"}
	if err := account.Store.WriteJSON(account.path(dnsWriteIntentPath), dnsWriteIntentFile{Schema: 1, Items: []dnsWriteIntent{intent}}); err != nil {
		t.Fatal(err)
	}
	if err := registry.DeleteAt(profile.ID, profile.Revision); !errors.Is(err, ErrDNSWriteReviewRequired) {
		t.Fatalf("account removal ignored pending DNS write: %v", err)
	}
	if _, ok := registry.Profile(profile.ID); !ok {
		t.Fatal("blocked account removal deleted the profile")
	}
}
