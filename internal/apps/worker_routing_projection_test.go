package apps

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func routingProjectionFixture() (string, cloudflareapi.WorkerRoutingState) {
	account, name := strings.Repeat("a", 32), "routing-fixture"
	enabled, previews := true, false
	domain := cloudflareapi.WorkerDomain{
		ID: strings.Repeat("d", 32), Hostname: "app.example.com", Service: name,
		Environment: "production", ZoneID: strings.Repeat("c", 32), ZoneName: "example.com",
		Enabled: &enabled, PreviewsEnabled: &previews,
	}
	domain.Fingerprint = cloudflareapi.WorkerDomainFingerprint(domain)
	dev := cloudflareapi.WorkerDev{Enabled: true, Hostname: name + ".fixture.workers.dev"}
	dev.Fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%t:%t", account, name, dev.Enabled, dev.PreviewsEnabled))))
	return account, cloudflareapi.WorkerRoutingState{
		Name: name, Tag: strings.Repeat("b", 32), Fingerprint: strings.Repeat("1", 64), Dev: dev,
		Domains: []cloudflareapi.WorkerRoutingDomain{{WorkerDomain: domain, Editable: true}},
		Routes: []cloudflareapi.WorkerRoutingRoute{{
			WorkerRoute: cloudflareapi.WorkerRoute{ID: strings.Repeat("e", 32), Pattern: "example.com/*", Script: name, Fingerprint: strings.Repeat("f", 64), Editable: true},
			ZoneID:      domain.ZoneID, ZoneName: domain.ZoneName,
		}},
	}
}

func TestWorkerRoutingProjectionCompleteEmptyAndReadOnly(t *testing.T) {
	for _, mode := range []string{"complete", "empty", "unknown", "legacy", "non-production", "worker-name"} {
		t.Run(mode, func(t *testing.T) {
			account, state := routingProjectionFixture()
			switch mode {
			case "empty":
				state.Domains, state.Routes = nil, nil
			case "unknown":
				state.Domains[0].Editable, state.Routes[0].Editable = false, false
			case "legacy":
				state.Routes[0].Pattern, state.Routes[0].Editable = "example.com/api/*/v1", false
			case "non-production":
				state.Domains[0].Environment, state.Domains[0].Editable = "staging", false
				state.Domains[0].Fingerprint = cloudflareapi.WorkerDomainFingerprint(state.Domains[0].WorkerDomain)
			case "worker-name":
				state.Name = "Routing_fixture"
				state.Domains[0].Service, state.Routes[0].Script = state.Name, state.Name
				state.Domains[0].Fingerprint = cloudflareapi.WorkerDomainFingerprint(state.Domains[0].WorkerDomain)
				state.Dev.Hostname = state.Name + ".fixture.workers.dev"
				state.Dev.Fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%t:%t", account, state.Name, state.Dev.Enabled, state.Dev.PreviewsEnabled))))
			}
			p, err := ProjectWorkerRouting(account, state)
			if err != nil || p.Domains == nil || p.Routes == nil || p.SourceFingerprint != state.Fingerprint || p.Digest == p.SourceFingerprint {
				t.Fatalf("projection: %#v, %v", p, err)
			}
			data, _ := json.Marshal(p)
			var restored WorkerRoutingProjection
			if json.Unmarshal(data, &restored) != nil || ValidateWorkerRoutingProjection(restored) != nil || !reflect.DeepEqual(p, restored) {
				t.Fatal("projection did not survive JSON roundtrip")
			}
			if mode == "unknown" && (p.Domains[0].Editable || p.Routes[0].Editable) || mode == "legacy" && p.Routes[0].Editable || mode == "non-production" && p.Domains[0].Editable {
				t.Fatal("read-only association became editable")
			}
		})
	}
}

func TestWorkerRoutingProjectionStableOrderAndDeepCopy(t *testing.T) {
	account, state := routingProjectionFixture()
	secondDomain := state.Domains[0]
	secondDomain.ID, secondDomain.Hostname = strings.Repeat("2", 32), "other.example.com"
	secondDomain.Fingerprint = cloudflareapi.WorkerDomainFingerprint(secondDomain.WorkerDomain)
	secondRoute := state.Routes[0]
	secondRoute.ID, secondRoute.Pattern = strings.Repeat("3", 32), "example.com/other/*"
	state.Domains = append(state.Domains, secondDomain)
	state.Routes = append(state.Routes, secondRoute)
	before, _ := json.Marshal(state)
	p, err := ProjectWorkerRouting(account, state)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(state)
	if string(before) != string(after) || p.Domains[0].ID != secondDomain.ID || p.Routes[0].ID != secondRoute.ID {
		t.Fatal("projection changed the input or did not sort")
	}
	state.Domains[0], state.Domains[1] = state.Domains[1], state.Domains[0]
	state.Routes[0], state.Routes[1] = state.Routes[1], state.Routes[0]
	reordered, err := ProjectWorkerRouting(account, state)
	if err != nil || reordered.Digest != p.Digest {
		t.Fatal("input order changed digest")
	}
	*p.Domains[0].Enabled = false
	*p.Domains[0].PreviewsEnabled = true
	p.Routes[0].Pattern = "changed.example.com/*"
	if !*state.Domains[0].Enabled || *state.Domains[0].PreviewsEnabled || state.Routes[0].Pattern != secondRoute.Pattern {
		t.Fatal("projection shares mutable inputs")
	}
	state.Fingerprint = strings.Repeat("4", 64)
	changed, err := ProjectWorkerRouting(account, state)
	if err != nil || changed.Digest == reordered.Digest {
		t.Fatal("opaque source drift did not change local digest")
	}
}

func TestWorkerRoutingProjectionRejectsInvalidSemanticState(t *testing.T) {
	cases := map[string]func(*WorkerRoutingProjection){
		"account":          func(p *WorkerRoutingProjection) { p.AccountID = "invalid" },
		"name":             func(p *WorkerRoutingProjection) { p.Name = "bad/name" },
		"tag":              func(p *WorkerRoutingProjection) { p.Tag = "nonempty-but-invalid" },
		"source":           func(p *WorkerRoutingProjection) { p.SourceFingerprint = "invalid" },
		"null-domains":     func(p *WorkerRoutingProjection) { p.Domains = nil },
		"null-routes":      func(p *WorkerRoutingProjection) { p.Routes = nil },
		"service":          func(p *WorkerRoutingProjection) { p.Domains[0].Service = "another-worker" },
		"domain-host":      func(p *WorkerRoutingProjection) { p.Domains[0].Hostname = "APP.example.com" },
		"domain-zone":      func(p *WorkerRoutingProjection) { p.Domains[0].ZoneName = "other.example.com" },
		"domain-hash":      func(p *WorkerRoutingProjection) { p.Domains[0].Fingerprint = strings.Repeat("5", 64) },
		"certificate":      func(p *WorkerRoutingProjection) { p.Domains[0].CertificateID = "invalid" },
		"environment":      func(p *WorkerRoutingProjection) { p.Domains[0].Environment = "staging" },
		"duplicate-domain": func(p *WorkerRoutingProjection) { p.Domains = append(p.Domains, p.Domains[0]) },
		"duplicate-host": func(p *WorkerRoutingProjection) {
			d := p.Domains[0]
			d.ID = strings.Repeat("f", 32)
			d.Fingerprint = cloudflareapi.WorkerDomainFingerprint(d.WorkerDomain)
			p.Domains = append(p.Domains, d)
		},
		"unsorted-domains": func(p *WorkerRoutingProjection) {
			d := p.Domains[0]
			d.ID, d.Hostname = strings.Repeat("2", 32), "other.example.com"
			d.Fingerprint = cloudflareapi.WorkerDomainFingerprint(d.WorkerDomain)
			p.Domains = append(p.Domains, d)
		},
		"duplicate-route": func(p *WorkerRoutingProjection) { p.Routes = append(p.Routes, p.Routes[0]) },
		"duplicate-pattern": func(p *WorkerRoutingProjection) {
			r := p.Routes[0]
			r.ID = strings.Repeat("f", 32)
			p.Routes = append(p.Routes, r)
		},
		"unsorted-routes": func(p *WorkerRoutingProjection) {
			r := p.Routes[0]
			r.ID, r.Pattern = strings.Repeat("3", 32), "example.com/other/*"
			p.Routes = append(p.Routes, r)
		},
		"route-uuid":      func(p *WorkerRoutingProjection) { p.Routes[0].ID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" },
		"route-zone":      func(p *WorkerRoutingProjection) { p.Routes[0].ZoneName = "other.example.com" },
		"route-service":   func(p *WorkerRoutingProjection) { p.Routes[0].Script = "another-worker" },
		"legacy-editable": func(p *WorkerRoutingProjection) { p.Routes[0].Pattern = "example.com/api/*/v1" },
		"route-control":   func(p *WorkerRoutingProjection) { p.Routes[0].Pattern = "example.com/\n"; p.Routes[0].Editable = false },
		"dev-address":     func(p *WorkerRoutingProjection) { p.Dev.AddressError = "unavailable" },
		"dev-host":        func(p *WorkerRoutingProjection) { p.Dev.Hostname = p.Name + ".fixture.extra.workers.dev" },
		"dev-hash":        func(p *WorkerRoutingProjection) { p.Dev.Enabled = false },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			account, state := routingProjectionFixture()
			p, err := ProjectWorkerRouting(account, state)
			if err != nil {
				t.Fatal(err)
			}
			mutate(&p)
			p.Digest = workerRoutingProjectionDigest(p)
			if !errors.Is(ValidateWorkerRoutingProjection(p), cloudflareapi.ErrWorkerRoutingIncomplete) {
				t.Fatal("recomputed digest bypassed semantic validation")
			}
		})
	}
	account, state := routingProjectionFixture()
	p, _ := ProjectWorkerRouting(account, state)
	p.Digest = strings.Repeat("0", 64)
	if ValidateWorkerRoutingProjection(p) == nil {
		t.Fatal("corrupted local digest accepted")
	}
	state.Tag = "nonempty-but-invalid"
	if p, err := ProjectWorkerRouting(account, state); err == nil || !reflect.DeepEqual(p, WorkerRoutingProjection{}) {
		t.Fatal("invalid source returned a partial projection")
	}
}
