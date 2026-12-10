package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDNSLegacyZoneFieldsAreNotReadOnlyAndStillValidateIdentity(t *testing.T) {
	zone := DNSZone{ID: dnsWriteFixtureZoneID, Name: "example.com", AccountID: dnsWriteFixtureAccountID}
	for _, zoneID := range []string{zone.ID, strings.Repeat("d", 32)} {
		var record dnsAPIRecord
		data := `{"id":"` + dnsWriteFixtureRecordID + `","zone_id":"` + zoneID + `","zone_name":"example.com","type":"A","name":"api.example.com","content":"203.0.113.1","ttl":1,"settings":{"ipv4_only":false,"ipv6_only":false}}`
		if err := json.Unmarshal([]byte(data), &record); err != nil {
			t.Fatal(err)
		}
		result, err := normalizeDNSAPIRecord(record, zone)
		if zoneID != zone.ID {
			if !errors.Is(err, ErrDNSInvalidResponse) {
				t.Fatal("foreign zone accepted", err)
			}
		} else if err != nil || result.ReadOnly || len(result.Extra) != 0 || !strings.Contains(string(result.Settings), "false") {
			t.Fatal("known response fields prevented editing", result, err)
		}
	}
}

func TestDNSAccountTokenUsesAccountVerificationEndpoint(t *testing.T) {
	for _, token := range []string{"cfat_fixture-account-token", "legacy-account-token-fixture"} {
		t.Run(token, func(t *testing.T) {
			a, _ := accountFixture(t)
			accountReads, zoneReads := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token || r.Method != http.MethodGet {
					t.Error("wrong credential or mutation")
				}
				switch r.URL.Path {
				case "/user/tokens/verify":
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000}]}`))
				case "/accounts/" + dnsWriteFixtureAccountID + "/tokens/verify":
					accountReads++
					_, _ = w.Write([]byte(`{"success":true,"result":{"status":"active"}}`))
				case "/zones":
					zoneReads++
					_, _ = w.Write([]byte(`{"success":true,"result":[],"result_info":{"page":1,"per_page":20,"total_pages":1,"total_count":0}}`))
				default:
					t.Error("unexpected endpoint", r.URL.Path)
				}
			}))
			defer upstream.Close()
			a.DNSAPIBase = upstream.URL
			status, _, err := a.ConfigureDNSToken(context.Background(), dnsWriteFixtureAccountID, token, 0)
			if err != nil || status.State != "verified" || accountReads != 1 || zoneReads != 1 {
				t.Fatal("valid account Token was rejected as a user Token", status, accountReads, zoneReads, err)
			}
		})
	}
}
