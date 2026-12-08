package cloudflared

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestDNSGlobalFallbackOverrideAndPermissionEvidence(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	ctx := context.Background()
	global := cloudflareapi.TokenCredential{Schema: 1, AccountID: dnsFixtureAccountID, Token: "fixture-global-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, global); err != nil {
		t.Fatal(err)
	}
	if status := a.DNSTokenStatus(); !status.Configured || status.State != "unverified" || status.Source != "global" || status.Override {
		t.Fatalf("workers verification implies DNS access: %+v", status)
	}
	if _, err := a.RefreshZones(ctx, dnsFixtureAccountID, 1, ""); err != nil {
		t.Fatal(err)
	}
	if status := a.DNSTokenStatus(); status.State != "verified" || status.Source != "global" {
		t.Fatalf("DNS read evidence missing: %+v", status)
	}
	a.saveDNSWriteState(dnsFixtureZoneID, "verified")
	if status := a.DNSTokenStatus(); status.WriteState != "verified" {
		t.Fatalf("global write evidence missing: %+v", status)
	}
	if _, err := a.Store.Stat(a.path("dns-token.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("global token was copied into an override")
	}
	global.Revision++
	global.Token = "fixture-new-global"
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, global); err != nil {
		t.Fatal(err)
	}
	if status := a.DNSTokenStatus(); status.State != "unverified" || status.WriteState != "unknown" {
		t.Fatalf("stale privileges reused: %+v", status)
	}
	if !a.CachedZones(dnsFixtureAccountID, 1, "").CacheMiss {
		t.Fatal("global replacement reused old cache")
	}
	status, _, err := a.ConfigureDNSToken(ctx, dnsFixtureAccountID, "fixture-dns-token", global.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if status.Source != "override" || !status.Override {
		t.Fatalf("override state: %+v", status)
	}
	global.Token = "fixture-third-global"
	global.Revision++
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, global); err != nil {
		t.Fatal(err)
	}
	credential, _, err := a.readDNSToken()
	if err != nil || credential.Token != "fixture-dns-token" {
		t.Fatal("global replaced DNS override")
	}
	if err := a.ClearDNSToken(status.Revision); err != nil {
		t.Fatal(err)
	}
	credential, _, err = a.readDNSToken()
	if err != nil || credential.Token != global.Token || credential.Source != "global" {
		t.Fatal("clearing override failed to restore inheritance")
	}
	if err := a.ClearDNSToken(global.Revision); !errors.Is(err, ErrDNSNotConfigured) {
		t.Fatal("DNS clear changed inherited token")
	}
	if saved, err := cloudflareapi.ReadGlobalToken(a.Store); err != nil || saved.Token != global.Token {
		t.Fatal("global token changed")
	}
}

func TestDNSServiceScopesAndDisabledOverridePreserveCredential(t *testing.T) {
	a, _, _ := dnsAPIFixture(t, dnsFixtureAccountID)
	ctx := context.Background()
	services := []string{"pages"}
	global := cloudflareapi.TokenCredential{Schema: 2, Services: &services, AccountID: dnsFixtureAccountID, Token: "fixture-global-token", Revision: 5, VerifiedService: "pages", CheckedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, global); err != nil {
		t.Fatal(err)
	}
	if status := a.DNSTokenStatus(); status.Configured || status.Source != "missing" {
		t.Fatalf("unselected DNS used global token: %+v", status)
	}
	if _, _, err := a.SetDNSToken(ctx, dnsFixtureAccountID, "", 0, true); !errors.Is(err, ErrDNSNotConfigured) {
		t.Fatalf("empty override enabled: %v", err)
	}
	status, _, err := a.SetDNSToken(ctx, dnsFixtureAccountID, "fixture-dns-token", 0, true)
	if err != nil || !status.Saved || !status.Enabled || status.LocalRevision != 1 {
		t.Fatalf("save override: %+v %v", status, err)
	}
	status, _, err = a.SetDNSToken(ctx, dnsFixtureAccountID, "", 1, false)
	if err != nil || status.Configured || !status.Saved || status.Enabled || status.LocalRevision != 2 {
		t.Fatalf("disable lost saved state: %+v %v", status, err)
	}
	credential, err := a.localDNSToken()
	if err != nil || credential.Token != "fixture-dns-token" || !credential.Disabled {
		t.Fatal("disable destroyed credential")
	}
	services = []string{"dns"}
	global.Revision++
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, global); err != nil {
		t.Fatal(err)
	}
	status = a.DNSTokenStatus()
	if !status.Configured || status.Source != "global" || status.LocalRevision != 2 || status.Revision != global.Revision {
		t.Fatalf("disabled override did not inherit global: %+v", status)
	}
	status, _, err = a.SetDNSToken(ctx, dnsFixtureAccountID, "", 2, true)
	if err != nil || status.Source != "override" || !status.Enabled {
		t.Fatalf("reenable: %+v %v", status, err)
	}
	if _, _, err := a.SetDNSToken(ctx, dnsFixtureAccountID, "replacement-token", 2, false); !errors.Is(err, ErrDNSRevision) {
		t.Fatalf("stale local revision accepted: %v", err)
	}
	status, _, err = a.SetDNSToken(ctx, dnsFixtureAccountID, "replacement-token", 3, false)
	if err != nil || status.Source != "global" || status.Enabled || status.LocalRevision != 4 {
		t.Fatalf("replacement disabled state: %+v %v", status, err)
	}
	if err := a.clearDNSToken(4, true); err != nil {
		t.Fatal(err)
	}
	if status = a.DNSTokenStatus(); status.Saved || status.Source != "global" {
		t.Fatalf("clear disabled override: %+v", status)
	}
}
