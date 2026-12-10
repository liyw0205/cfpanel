package apps

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func ValidateWorkerRoutingProjection(p WorkerRoutingProjection) error {
	bad := cloudflareapi.ErrWorkerRoutingIncomplete
	if !cloudflareapi.ValidAccountID(p.AccountID) || !cloudflareapi.ValidWorkerName(p.Name) || !cloudflareapi.ValidAccountID(p.Tag) || !ValidFingerprint(p.SourceFingerprint) || !ValidFingerprint(p.Digest) {
		return bad
	}
	if p.Domains == nil || p.Routes == nil || len(p.Domains) > 10000 || len(p.Routes) > 10000 {
		return bad
	}
	hostnames := make(map[string]bool, len(p.Domains))
	for i, d := range p.Domains {
		if i > 0 && d.ID <= p.Domains[i-1].ID || !cloudflareapi.ValidWorkerDomainID(d.ID) || d.Service != p.Name || !cloudflareapi.ValidAccountID(d.ZoneID) {
			return bad
		}
		normalized, err := cloudflareapi.NormalizeWorkerHostname(d.Hostname)
		if err != nil || normalized != d.Hostname || hostnames[d.Hostname] {
			return bad
		}
		hostnames[d.Hostname] = true
		if d.ZoneName != "" {
			zone, err := cloudflareapi.NormalizeWorkerHostname(d.ZoneName)
			if err != nil || zone != d.ZoneName || !workerRoutingHostInZone(d.Hostname, d.ZoneName) {
				return bad
			}
		}
		if !ValidFingerprint(d.Fingerprint) || d.Fingerprint != cloudflareapi.WorkerDomainFingerprint(d.WorkerDomain) || d.CertificateID != "" && !cloudflareapi.ValidWorkerDomainID(d.CertificateID) {
			return bad
		}
		if d.Environment != "" && d.Environment != "production" && d.Editable {
			return bad
		}
	}
	routeKeys := make(map[string]bool, len(p.Routes))
	for i, r := range p.Routes {
		if i > 0 && r.ID <= p.Routes[i-1].ID || !cloudflareapi.ValidAccountID(r.ID) || !cloudflareapi.ValidAccountID(r.ZoneID) || r.Script != p.Name {
			return bad
		}
		zone, err := cloudflareapi.NormalizeWorkerHostname(r.ZoneName)
		if err != nil || zone != r.ZoneName || r.Pattern == "" || len(r.Pattern) > 2048 || !ValidFingerprint(r.Fingerprint) {
			return bad
		}
		for _, c := range r.Pattern {
			if unicode.IsControl(c) {
				return bad
			}
		}
		key := r.ZoneID + ":" + r.Pattern
		if routeKeys[key] {
			return bad
		}
		routeKeys[key] = true
		if r.Editable {
			normalized, plain, err := cloudflareapi.NormalizeWorkerRoute(r.Pattern)
			if err != nil || normalized != r.Pattern || !workerRoutingHostInZone(plain, r.ZoneName) {
				return bad
			}
		}
	}
	prefix := p.Name + "."
	const suffix = ".workers.dev"
	if p.Dev.AddressError != "" || len(p.Dev.Hostname) < len(prefix)+len(suffix) || !strings.HasPrefix(p.Dev.Hostname, prefix) || !strings.HasSuffix(p.Dev.Hostname, suffix) {
		return bad
	}
	label := p.Dev.Hostname[len(prefix) : len(p.Dev.Hostname)-len(suffix)]
	normalized, err := cloudflareapi.NormalizeWorkerHostname(label + suffix)
	if err != nil || normalized != label+suffix || strings.Contains(label, ".") {
		return bad
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%t:%t", p.AccountID, p.Name, p.Dev.Enabled, p.Dev.PreviewsEnabled)))
	if p.Dev.Fingerprint != fmt.Sprintf("%x", sum) || workerRoutingProjectionDigest(p) != p.Digest {
		return bad
	}
	return nil
}

func workerRoutingHostInZone(host, zone string) bool {
	return host == zone || strings.HasSuffix(host, "."+zone)
}
