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
	"strings"
	"sync"
	"testing"
	"time"
)

// Synthetic HTTP fixtures follow Cloudflare's dns-records schemas in
// https://github.com/cloudflare/api-schemas/blob/main/openapi.json (2026-12-07).
func dnsC2Fixtures(t *testing.T) []dnsAPIRecord {
	t.Helper()
	raw, err := os.ReadFile("testdata/dns-c2-records.json")
	if err != nil {
		t.Fatal(err)
	}
	var records []dnsAPIRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	return records
}

func TestDNSC2OfficialContractCRUD(t *testing.T) {
	for _, wire := range dnsC2Fixtures(t) {
		t.Run(wire.Type, func(t *testing.T) {
			a, _ := dnsWriteFixture(t)
			normalized, err := normalizeDNSAPIRecord(wire, DNSZone{Name: "example.com"})
			if err != nil || normalized.ReadOnly {
				t.Fatalf("fixture not writable: %+v %v", normalized, err)
			}
			var mu sync.Mutex
			exists := false
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				list := r.URL.Path == "/zones/"+dnsWriteFixtureZoneID+"/dns_records"
				if !list && r.URL.Path != "/zones/"+dnsWriteFixtureZoneID+"/dns_records/"+wire.ID {
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if r.Method == http.MethodPost || r.Method == http.MethodPatch {
					writes++
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if wire.Type == "PTR" {
						if _, hasData := body["data"]; hasData || string(body["content"]) != `"host.example.net"` {
							t.Errorf("PTR payload: %s", body)
						}
					} else if _, hasContent := body["content"]; hasContent || !equalDNSJSON(body["data"], normalized.Data) {
						t.Errorf("structured payload must use data, not formatted content: %s", body)
					}
					if _, hasPriority := body["priority"]; hasPriority != (wire.Type == "URI") {
						t.Errorf("URI priority must be top-level: %s", body)
					}
					if r.Method == http.MethodPatch {
						if string(body["ttl"]) != "600" {
							t.Error("update did not change TTL")
						}
						wire.TTL = 600
					}
					exists = true
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": wire})
					return
				}
				if r.Method == http.MethodDelete {
					writes++
					exists = false
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"id": wire.ID}})
					return
				}
				if list {
					items := []dnsAPIRecord{}
					if exists {
						items = append(items, wire)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": map[string]int{"page": 1, "per_page": 50, "total_pages": 1, "total_count": len(items)}})
				} else if exists {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": wire})
				} else {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"success":false}`))
				}
			}))
			defer server.Close()
			a.DNSAPIBase = server.URL
			input := DNSRecordInput{Type: wire.Type, Name: wire.Name, Data: normalized.Data, TTL: 300, Priority: wire.Priority}
			if wire.Type == "PTR" {
				input.Content = "host.example.net"
			}
			result, err := a.MutateDNSRecord(context.Background(), nil, strings.Repeat("a", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
			if err != nil || result["verified"] != true {
				t.Fatalf("create not verified against fixed wire response: %+v %v", result, err)
			}
			page, err := a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
			if err != nil || len(page.Items) != 1 || page.Items[0].ReadOnly {
				t.Fatalf("cache: %+v %v", page, err)
			}
			input.TTL = 600
			result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("b", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "update", wire.ID, DNSRecordWriteRequest{Input: input, ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1})
			if err != nil || result["verified"] != true {
				t.Fatalf("update: %+v %v", result, err)
			}
			page, err = a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
			if err != nil || len(page.Items) != 1 || page.Items[0].TTL != 600 {
				t.Fatalf("updated cache: %+v %v", page, err)
			}
			result, err = a.MutateDNSRecord(context.Background(), nil, strings.Repeat("c", 24), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "delete", wire.ID, DNSRecordWriteRequest{ExpectedFingerprint: page.Items[0].Fingerprint, Page: 1, Confirm: true})
			if err != nil || result["verified"] != true {
				t.Fatalf("delete: %+v %v", result, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if writes != 3 || exists {
				t.Fatalf("wrong write count or record remains: %d %v", writes, exists)
			}
		})
	}
}

func TestDNSC2InvalidFieldsAndUnknownDataAreProtected(t *testing.T) {
	a, _ := dnsWriteFixture(t)
	for index, wire := range dnsC2Fixtures(t) {
		input := DNSRecordInput{Type: wire.Type, Name: wire.Name, TTL: 300, Priority: wire.Priority, Data: bytes.Clone(wire.Data)}
		if wire.Type == "PTR" {
			input.Content = "not a domain"
		} else {
			var fields map[string]any
			_ = json.Unmarshal(input.Data, &fields)
			switch wire.Type {
			case "TLSA":
				fields["certificate"] = "ab"
			case "SSHFP":
				fields["type"] = 3
			case "DS":
				fields["key_tag"] = 65536
			case "DNSKEY":
				fields["protocol"] = 2
			case "HTTPS":
				fields["value"] = `alpn="h2" alpn="h3"`
			case "SVCB":
				fields["value"] = `port=443`
			case "NAPTR":
				fields["regex"] = "!.*!sip:user@example.net!"
			case "URI":
				fields["target"] = "/relative"
			}
			input.Data, _ = json.Marshal(fields)
		}
		_, err := a.MutateDNSRecord(context.Background(), nil, fmt.Sprintf("%024x", index+1), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, "create", "", DNSRecordWriteRequest{Input: input, Page: 1})
		if !errors.Is(err, ErrDNSWriteUnsupported) {
			t.Fatalf("invalid %s reached write: %v", wire.Type, err)
		}
		if wire.Type != "PTR" {
			var fields map[string]any
			_ = json.Unmarshal(wire.Data, &fields)
			fields["future"] = true
			wire.Data, _ = json.Marshal(fields)
			record, err := normalizeDNSAPIRecord(wire, DNSZone{Name: "example.com"})
			if err != nil || !record.ReadOnly || record.ReadOnlyReason != "unsupported_record_data" {
				t.Fatalf("unknown %s fields not protected: %+v %v", wire.Type, record, err)
			}
		}
	}
	page, err := a.RefreshRecords(context.Background(), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", "")
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("invalid data changed remote records: %+v %v", page, err)
	}
}

func TestDNSC2StructuredIntentAndNormalization(t *testing.T) {
	for _, wire := range dnsC2Fixtures(t) {
		input := DNSRecordInput{Type: wire.Type, Name: wire.Name, TTL: 300, Data: wire.Data, Priority: wire.Priority}
		if wire.Type == "PTR" {
			input.Content = wire.Content
		}
		normalized, err := NormalizeDNSRecordInput(input, "example.com")
		if err != nil {
			t.Fatalf("%s normalization: %v", wire.Type, err)
		}
		file := dnsWriteIntentFile{Schema: 1, Items: []dnsWriteIntent{{ID: strings.Repeat("a", 24), AccountID: dnsWriteFixtureAccountID, ZoneID: dnsWriteFixtureZoneID, ZoneName: "example.com", Operation: "create", Name: normalized.Name, RecordType: normalized.Type, Desired: &normalized, CreatedAt: time.Now().UTC(), State: "needs_review"}}}
		raw, _ := json.Marshal(file)
		if err := ValidateDNSWriteIntentFileForAccount(raw, dnsWriteFixtureAccountID); err != nil {
			t.Fatalf("%s intent rejected: %v", wire.Type, err)
		}
		if err := ValidateDNSWriteIntentFileForAccount(raw, strings.Repeat("d", 32)); err == nil {
			t.Fatal("cross-account intent accepted")
		}
		if wire.Type == "HTTPS" && string(normalized.Data) != `{"priority":1,"target":".","value":"alpn=\"h2,h3\" port=\"443\""}` {
			t.Fatalf("service params not canonical: %s", normalized.Data)
		}
		if wire.Type == "NAPTR" && !bytes.Contains(normalized.Data, []byte(`"replacement":"_sip._udp.example.net"`)) {
			t.Fatalf("NAPTR service target lost: %s", normalized.Data)
		}
	}
	input := DNSRecordInput{Type: "PTR", Name: "10", Content: "HOST.example.net.", TTL: 300}
	if got, err := NormalizeDNSRecordInput(input, "113.0.203.in-addr.arpa"); err != nil || got.Name != "10.113.0.203.in-addr.arpa" || got.Content != "host.example.net" {
		t.Fatalf("PTR reverse zone: %+v %v", got, err)
	}
}

func TestDNSServiceParamsCanonicalAndUnsupported(t *testing.T) {
	for _, value := range []string{`port=443 alpn="h2,h3" mandatory="port,alpn"`, `ipv4hint="192.0.2.1" ipv6hint="2001:db8::1"`, `dohpath="/dns-query{?dns}" alpn="h2" no-default-alpn`, `ech="AAECAw==" ohttp`} {
		canonical, err := normalizeDNSServiceParams(value)
		if err != nil {
			t.Fatalf("valid params rejected: %s %v", value, err)
		}
		again, err := normalizeDNSServiceParams(canonical)
		if err != nil || canonical != again {
			t.Fatalf("params not stable: %s -> %s %v", canonical, again, err)
		}
	}
	for _, value := range []string{`alpn=h2;ignored=1`, "alpn=h2\nport=443", `alpn=h2 alpn=h3`, `mandatory="port"`, `mandatory="mandatory,alpn" alpn=h2`, `mandatory="alpn,alpn" alpn=h2`, `no-default-alpn`, `alpn=""`, `port=0`, `ipv4hint="::1"`, `ipv6hint="192.0.2.1"`, `ech=""`, `key123="unknown"`, `dohpath="/no-template"`, `alpn="unterminated`} {
		if _, err := normalizeDNSServiceParams(value); err == nil {
			t.Errorf("unsupported params accepted: %s", value)
		}
	}
}

func TestDNSC2ChangesAffectFingerprintAndVerification(t *testing.T) {
	changes := map[string]string{
		"TLSA":   `{"usage":2,"selector":1,"matching_type":1,"certificate":"` + strings.Repeat("ab", 32) + `"}`,
		"SSHFP":  `{"algorithm":1,"type":2,"fingerprint":"` + strings.Repeat("cd", 32) + `"}`,
		"DS":     `{"key_tag":54321,"algorithm":13,"digest_type":2,"digest":"` + strings.Repeat("ef", 32) + `"}`,
		"DNSKEY": `{"flags":256,"protocol":3,"algorithm":15,"public_key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="}`,
		"HTTPS":  `{"priority":2,"target":".","value":"alpn=h3"}`,
		"SVCB":   `{"priority":0,"target":"other.example.net","value":""}`,
		"NAPTR":  `{"order":50,"preference":10,"flags":"u","service":"E2U+sip","regex":"!^.*$!sip:info@example.net!i","replacement":"."}`,
		"URI":    `{"weight":30,"target":"https://example.net/other"}`,
	}
	for _, wire := range dnsC2Fixtures(t) {
		before, err := normalizeDNSAPIRecord(wire, DNSZone{Name: "example.com"})
		if err != nil {
			t.Fatal(err)
		}
		input := DNSRecordInput{Type: wire.Type, Name: wire.Name, Data: before.Data, Priority: before.Priority, TTL: wire.TTL}
		if wire.Type == "PTR" {
			input.Content = before.Content
			wire.Content = "changed.example.net"
		} else {
			wire.Data = json.RawMessage(changes[wire.Type])
		}
		after, err := normalizeDNSAPIRecord(wire, DNSZone{Name: "example.com"})
		if err != nil || after.ReadOnly || after.Fingerprint == before.Fingerprint || dnsRecordMatchesInput(after, input) {
			t.Fatalf("%s changed fields did not invalidate expected state: %+v %v", wire.Type, after, err)
		}
	}
	large := dnsAPIRecord{ID: dnsWriteFixtureRecordID, Type: "TLSA", Name: "_443._tcp.example.com", TTL: 300, Content: "3 0 0 " + strings.Repeat("ab", 4096), Data: json.RawMessage(`{"usage":3,"selector":0,"matching_type":0,"certificate":"` + strings.Repeat("ab", 4096) + `"}`)}
	if record, err := normalizeDNSAPIRecord(large, DNSZone{Name: "example.com"}); err != nil || record.ReadOnly {
		t.Fatalf("valid maximum certificate plus formatted content prefix rejected: %v", err)
	}
	a, _ := dnsWriteFixtureWithRecords(t, []dnsAPIRecord{large})
	if _, err := a.RefreshRecords(context.Background(), dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if page, err := a.CachedRecords(dnsWriteFixtureAccountID, dnsWriteFixtureZoneID, 1, "", ""); err != nil || len(page.Items) != 1 || page.CacheMiss {
		t.Fatalf("maximum certificate lost from cache: %+v %v", page, err)
	}
	uri := DNSRecord{Type: "URI", Name: "_https._tcp.example.com", TTL: 300, Priority: new(10), Data: json.RawMessage(`{"weight":20,"target":"https://example.net"}`)}
	if dnsRecordMatchesInput(uri, DNSRecordInput{Type: uri.Type, Name: uri.Name, TTL: 300, Data: uri.Data, Priority: new(11)}) {
		t.Fatal("URI priority-only change incorrectly verified")
	}
}
