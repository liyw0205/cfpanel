package cloudflared

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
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
	return dnsWriteFixtureWithRecords(t, nil)
}

func dnsWriteFixtureWithRecords(t *testing.T, initial []dnsAPIRecord) (*Account, func(bool, bool)) {
	t.Helper()
	a, _ := accountFixture(t)
	var mu sync.Mutex
	records := append([]dnsAPIRecord(nil), initial...)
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
				id := dnsWriteFixtureRecordID
				if len(records) > 0 {
					id = fmt.Sprintf("%032x", len(records)+1)
				}
				record := dnsAPIRecord{ID: id, Type: input.Type, Name: input.Name, Content: input.Content, Data: bytes.Clone(input.Data), TTL: input.TTL, Proxied: input.Proxied, Priority: input.Priority}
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
				record := records[index]
				record.Type, record.Name, record.Content, record.Data = input.Type, input.Name, input.Content, bytes.Clone(input.Data)
				record.TTL, record.Proxied, record.Priority = input.TTL, input.Proxied, input.Priority
				records[index] = record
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
	record, err := normalizeDNSAPIRecord(dnsAPIRecord{ID: dnsWriteFixtureRecordID, Type: "A", Name: "www.example.com", Content: "203.0.113.10", TTL: 1, Settings: json.RawMessage(`{"ipv6_only":true}`)}, DNSZone{Name: "example.com"})
	if err != nil || !record.ReadOnly {
		t.Fatalf("advanced settings were not marked read-only: %+v %v", record, err)
	}
}

func TestDNSWriteStructuredCAAAndSRVAndSubdomainNS(t *testing.T) {
	a, _ := dnsWriteFixture(t)
	cases := []struct {
		name  string
		input DNSRecordInput
		edit  DNSRecordInput
	}{
		{
			name:  "CAA",
			input: DNSRecordInput{Type: "CAA", Name: "@", Data: json.RawMessage(`{"flags":0,"tag":"issue","value":"letsencrypt.org"}`), TTL: 300},
			edit:  DNSRecordInput{Type: "CAA", Name: "@", Data: json.RawMessage(`{"flags":128,"tag":"issuewild","value":""}`), TTL: 300},
		},
		{
			name:  "SRV",
			input: DNSRecordInput{Type: "SRV", Name: "_sip._tcp", Data: json.RawMessage(`{"priority":10,"weight":5,"port":5060,"target":"sip.example.net."}`), TTL: 300},
			edit:  DNSRecordInput{Type: "SRV", Name: "_sip._tcp", Data: json.RawMessage(`{"priority":20,"weight":7,"port":5061,"target":"sip2.example.net"}`), TTL: 600},
		},
		{
			name:  "NS",
			input: DNSRecordInput{Type: "NS", Name: "delegated", Content: "ns1.example.net.", TTL: 3600},
			edit:  DNSRecordInput{Type: "NS", Name: "delegated", Content: "ns2.example.net", TTL: 3600},
		},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			taskID := strings.Repeat(string(rune('a'+index)), 24)
			name, err := NormalizeDNSRecordNameInput(tc.input.Name, "example.com")
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.MutateDNSRecord(context.Background(), nil, taskID, dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: tc.input, Page: 1, Search: name})
			if err != nil || result["verified"] != true {
				t.Fatalf("structured create was not verified: %#v %v", result, err)
			}
			page, err := a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, name, "")
			if err != nil || len(page.Items) != 1 || page.Items[0].ReadOnly {
				t.Fatalf("structured record did not round-trip as writable: result=%#v page=%+v err=%v", result, page, err)
			}
			if tc.input.Type != "NS" {
				normalized, normalizeErr := NormalizeDNSRecordInput(tc.input, "example.com")
				var actualData, expectedData any
				actualErr := json.Unmarshal(page.Items[0].Data, &actualData)
				expectedErr := json.Unmarshal(normalized.Data, &expectedData)
				if normalizeErr != nil || actualErr != nil || expectedErr != nil || !reflect.DeepEqual(actualData, expectedData) {
					t.Fatalf("structured data changed on round-trip: %s want %s (%v)", page.Items[0].Data, normalized.Data, normalizeErr)
				}
			}
			recordID := page.Items[0].ID
			result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat(string(rune('d'+index)), 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "update", recordID, DNSRecordWriteRequest{Input: tc.edit, ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1, Search: name})
			if err != nil || result["verified"] != true {
				t.Fatalf("structured update was not verified: %#v %v", result, err)
			}
			page, err = a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, name, "")
			if err != nil || len(page.Items) != 1 || page.Items[0].Fingerprint == "" {
				t.Fatalf("updated structured record was not cached: %+v %v", page, err)
			}
			result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat(string(rune('1'+index)), 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "delete", recordID, DNSRecordWriteRequest{ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1, Search: name, Confirm: true})
			if err != nil || result["verified"] != true {
				t.Fatalf("structured delete was not verified: %#v %v", result, err)
			}
		})
	}
}

func TestDNSUnknownAndZoneApexNSRecordsAreReadOnly(t *testing.T) {
	a, _ := dnsWriteFixtureWithRecords(t, []dnsAPIRecord{
		{ID: dnsWriteFixtureRecordID, Type: "TYPE123", Name: "future.example.com", Content: "future payload", TTL: 300, Data: json.RawMessage(`{"future":"value"}`)},
		{ID: strings.Repeat("d", 32), Type: "NS", Name: "example.com", Content: "ns1.example.net", TTL: 86400},
		{ID: strings.Repeat("e", 32), Type: "TYPE124", Name: "large.example.com", Content: "future payload", TTL: 300, Data: json.RawMessage(`{"future":"` + strings.Repeat("x", 17<<10) + `"}`)},
	})
	page, err := a.RefreshRecords(context.Background(), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("unknown or apex NS records broke the page: %+v %v", page, err)
	}
	if !page.Items[0].ReadOnly || page.Items[0].ReadOnlyReason != "unsupported_record_type" || !bytes.Equal(page.Items[0].Data, json.RawMessage(`{"future":"value"}`)) {
		t.Fatalf("unknown type was not preserved read-only: %+v", page.Items[0])
	}
	apex := page.Items[1]
	if !apex.ReadOnly || apex.ReadOnlyReason != "zone_apex_nameserver_managed_by_cloudflare" {
		t.Fatalf("zone apex NS was not marked read-only: %+v", apex)
	}
	large := page.Items[2]
	if !large.ReadOnly || large.ReadOnlyReason != "record_fields_exceed_limit" || large.OpaqueFingerprint == "" || len(large.Data) != 0 {
		t.Fatalf("oversized record fields were not bounded and preserved in the fingerprint: %+v", large)
	}
	_, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("e", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "delete", apex.ID, DNSRecordWriteRequest{ExpectedFingerprint: apex.Fingerprint, Page: 1, Confirm: true})
	if !errors.Is(err, ErrDNSWriteUnsupported) {
		t.Fatalf("zone apex NS deletion was not rejected: %v", err)
	}
	if _, err := NormalizeDNSRecordInput(DNSRecordInput{Type: "NS", Name: "@", Content: "ns1.example.net", TTL: 3600}, "example.com"); !errors.Is(err, ErrDNSWriteUnsupported) {
		t.Fatalf("zone apex NS creation was not rejected: %v", err)
	}
}

func TestDNSFingerprintIncludesStructuredDataAndSettings(t *testing.T) {
	base := DNSRecord{ID: dnsWriteFixtureRecordID, Type: "CAA", Name: "example.com", Data: json.RawMessage(`{"flags":0,"tag":"issue","value":"ca.example"}`), TTL: 300}
	reordered := base
	reordered.Data = json.RawMessage(`{ "value": "ca.example", "tag": "issue", "flags": 0 }`)
	if DNSRecordFingerprint(base) != DNSRecordFingerprint(reordered) {
		t.Fatal("JSON formatting changed the DNS fingerprint")
	}
	changedData := base
	changedData.Data = json.RawMessage(`{"flags":128,"tag":"issue","value":"ca.example"}`)
	changedSetting := base
	changedSetting.Settings = json.RawMessage(`{"flatten_cname":true}`)
	if DNSRecordFingerprint(base) == DNSRecordFingerprint(changedData) || DNSRecordFingerprint(base) == DNSRecordFingerprint(changedSetting) {
		t.Fatal("structured data or settings changes did not change the DNS fingerprint")
	}
}

func TestDNSC1FixtureReadAndMetadataPreservation(t *testing.T) {
	raw, err := os.ReadFile("testdata/dns-c1-records.json")
	if err != nil {
		t.Fatal(err)
	}
	var initial []dnsAPIRecord
	if err := json.Unmarshal(raw, &initial); err != nil {
		t.Fatal(err)
	}
	a, _ := dnsWriteFixtureWithRecords(t, initial)
	page, err := a.RefreshRecords(context.Background(), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("C1 fixture listing: %+v %v", page, err)
	}
	for _, record := range page.Items {
		if record.ReadOnly {
			t.Fatalf("modeled fixture became read-only: %+v", record)
		}
	}
	caa := page.Items[0]
	input := DNSRecordInput{Type: "CAA", Name: caa.Name, TTL: 600, Data: json.RawMessage(`{"flags":0,"tag":"issue","value":"ca.example.net"}`)}
	result, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("a", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "update", caa.ID, DNSRecordWriteRequest{Input: input, ExpectedFingerprint: caa.Fingerprint, Page: 1})
	if err != nil || result["verified"] != true {
		t.Fatalf("C1 fixture update: %#v %v", result, err)
	}
	updated, _, err := a.fetchRecord(context.Background(), "fixture-dns-token", DNSZone{ID: dnsWriteFixtureZoneID, Name: "example.com"}, caa.ID)
	if err != nil || updated.Comment == nil || *updated.Comment != *caa.Comment || !slices.Equal(updated.Tags, caa.Tags) || !equalDNSJSON(updated.Settings, caa.Settings) {
		t.Fatalf("PATCH lost untouched fields: %+v %v", updated, err)
	}
}

func TestDNSC1RejectsInvalidFieldsBeforeRemoteWrite(t *testing.T) {
	a, _ := dnsWriteFixture(t)
	for index, input := range []DNSRecordInput{
		{Type: "CAA", Name: "@", TTL: 300, Data: json.RawMessage(`{"flags":256,"tag":"issue","value":"ca.example"}`)},
		{Type: "CAA", Name: "@", TTL: 300, Data: json.RawMessage(`{"flags":0,"tag":"future","value":"ca.example"}`)},
		{Type: "CAA", Name: "@", TTL: 300, Data: json.RawMessage(`{"flags":0,"tag":"issue"}`)},
		{Type: "CAA", Name: "@", TTL: 300, Data: json.RawMessage(`{"flags":0,"tag":"issue","value":"ca.example","future":true}`)},
		{Type: "SRV", Name: "sip._tcp", TTL: 300, Data: json.RawMessage(`{"priority":0,"weight":0,"port":5060,"target":"sip.example.net"}`)},
		{Type: "SRV", Name: "_sip._tcp", TTL: 300, Data: json.RawMessage(`{"priority":0,"weight":0,"port":65536,"target":"sip.example.net"}`)},
		{Type: "SRV", Name: "_sip._tcp", TTL: 300, Data: json.RawMessage(`{"priority":0,"weight":0,"port":5060,"target":"bad host"}`)},
		{Type: "NS", Name: "@", TTL: 300, Content: "ns1.example.net"},
		{Type: "NS", Name: "delegated", TTL: 300, Content: "ns1.example.net", Proxied: true},
	} {
		_, err := a.MutateDNSRecord(context.Background(), nil, fmt.Sprintf("%024x", index+1), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
		if !errors.Is(err, ErrDNSWriteUnsupported) {
			t.Fatalf("invalid C1 fields accepted: %+v (%v)", input, err)
		}
	}
	page, err := a.RefreshRecords(context.Background(), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("invalid fields reached remote writes: %+v %v", page, err)
	}
}

func TestDNSC1PendingIntentJSONRoundTrip(t *testing.T) {
	input, err := NormalizeDNSRecordInput(DNSRecordInput{Type: "SRV", Name: "_sip._tcp", TTL: 300, Data: json.RawMessage(`{"priority":0,"weight":0,"port":0,"target":"."}`)}, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	file := dnsWriteIntentFile{Schema: 1, Items: []dnsWriteIntent{{ID: strings.Repeat("a", 24), AccountID: dnsWriteFixtureAccountID, ZoneID: dnsWriteFixtureZoneID, ZoneName: "example.com", Operation: "create", Name: input.Name, RecordType: input.Type, Desired: &input, CreatedAt: time.Now().UTC(), State: "needs_review"}}}
	pretty, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateDNSWriteIntentFile(pretty); err != nil {
		t.Fatalf("formatted structured intent was rejected: %v", err)
	}
	var readOnly DNSRecord
	readOnly = DNSRecord{Type: input.Type, Name: input.Name, Data: input.Data, TTL: input.TTL, ReadOnly: true}
	if dnsRecordMatchesInput(readOnly, input) {
		t.Fatal("write verification accepted unsupported fields")
	}
}

func TestDNSC1UnknownFieldsAndWriteVerificationRemainReadOnly(t *testing.T) {
	var item dnsAPIRecord
	raw := `{"id":"cccccccccccccccccccccccccccccccc","type":"CAA","name":"example.com","data":{"flags":0,"tag":"issue","value":"ca.example"},"content":"0 issue ca.example","ttl":300,"proxied":false,"future_setting":{"active":true}}`
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	record, err := normalizeDNSAPIRecord(item, DNSZone{Name: "example.com"})
	if err != nil || !record.ReadOnly || record.ReadOnlyReason != "unknown_record_fields" || len(record.Extra) == 0 {
		t.Fatalf("unknown API fields were silently dropped: %+v %v", record, err)
	}
	input, err := NormalizeDNSRecordInput(DNSRecordInput{Type: "CAA", Name: "@", TTL: 300, Data: item.Data}, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	item.UnknownFields = nil
	item.Settings = json.RawMessage(`{"flatten_cname":true}`)
	a, _ := dnsWriteFixtureWithRecords(t, []dnsAPIRecord{item})
	confirmed, _, _, err := a.verifyDNSWrite(context.Background(), "fixture-dns-token", DNSZone{ID: dnsWriteFixtureZoneID, Name: "example.com"}, dnsWriteIntent{Operation: "update", RecordID: item.ID, Desired: &input})
	if err != nil || confirmed {
		t.Fatalf("read-only remote state was accepted as verified: %v %v", confirmed, err)
	}
}

func TestDNSC1VerificationPreservesMetadataAndAcceptsDisabledDefaults(t *testing.T) {
	comment := "fixture owner"
	item := dnsAPIRecord{ID: dnsWriteFixtureRecordID, Type: "CAA", Name: "example.com", TTL: 300, Data: json.RawMessage(`{"flags":0,"tag":"issue","value":"ca.example"}`), Comment: &comment, Tags: []string{"owner:fixture"}, Settings: json.RawMessage(`{"ipv4_only":false}`)}
	a, _ := dnsWriteFixtureWithRecords(t, []dnsAPIRecord{item})
	input := DNSRecordInput{Type: item.Type, Name: item.Name, TTL: item.TTL, Data: item.Data}
	intent := dnsWriteIntent{Operation: "update", RecordID: item.ID, Desired: &input, Preserved: &dnsPreservedFields{Comment: &comment, Tags: item.Tags, Settings: json.RawMessage(`{}`)}}
	zone := DNSZone{ID: dnsWriteFixtureZoneID, Name: "example.com"}
	confirmed, _, _, err := a.verifyDNSWrite(context.Background(), "fixture-dns-token", zone, intent)
	if err != nil || !confirmed {
		t.Fatalf("disabled API defaults prevented verification: %v %v", confirmed, err)
	}
	intent.Preserved.Tags = []string{"owner:changed"}
	confirmed, _, _, err = a.verifyDNSWrite(context.Background(), "fixture-dns-token", zone, intent)
	if err != nil || confirmed {
		t.Fatalf("lost tags were accepted as verified: %v %v", confirmed, err)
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
