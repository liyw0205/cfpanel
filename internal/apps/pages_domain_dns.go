package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type PagesDomainDNSIntent struct {
	Operation             string `json:"operation"`
	Stage                 string `json:"stage"`
	ZoneID                string `json:"zoneId"`
	Target                string `json:"target"`
	RecordID              string `json:"recordId,omitempty"`
	RecordFingerprint     string `json:"recordFingerprint,omitempty"`
	DNSFingerprint        string `json:"dnsFingerprint"`
	ProjectFingerprint    string `json:"projectFingerprint"`
	CredentialFingerprint string `json:"credentialFingerprint"`
	Proxied               bool   `json:"proxied"`
	TaskID                string `json:"taskId,omitempty"`
}

func pagesDomainCredentialFingerprint(c Credential) string {
	hash := sha256.Sum256([]byte(tokenFingerprint(c)))
	return hex.EncodeToString(hash[:])
}

func validPagesDomainDNSIntent(intent *PagesDomainIntent) bool {
	p := intent.DNS
	target, err := cloudflareapi.NormalizeWorkerHostname(p.Target)
	return intent.Action != "retry" && cloudflared.ValidDNSResourceID(p.ZoneID) && err == nil && target == p.Target && strings.HasSuffix(p.Target, ".pages.dev") && ValidFingerprint(p.DNSFingerprint) && ValidFingerprint(p.ProjectFingerprint) && ValidFingerprint(p.CredentialFingerprint) &&
		(p.Operation == "delete" && intent.Action == "detach" && cloudflared.ValidDNSResourceID(p.RecordID) && ValidFingerprint(p.RecordFingerprint) || (p.Operation == "create" || p.Operation == "keep") && intent.Action == "attach" && p.RecordID == "" && p.RecordFingerprint == "") &&
		(p.Stage == "domain" || p.Stage == "dns_ready" || p.Stage == "dns_submitted" || p.Stage == "dns_verified") &&
		((p.Stage == "domain" || p.Stage == "dns_ready") && p.TaskID == "" || (p.Stage == "dns_submitted" || p.Stage == "dns_verified") && taskIDPattern.MatchString(p.TaskID)) &&
		(p.Stage == "domain" || intent.Action == "detach" || intent.Accepted)
}

type PagesDomainDNSRequest struct {
	Operation   string `json:"operation"`
	ZoneID      string `json:"zoneId"`
	RecordID    string `json:"recordId,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Proxied     bool   `json:"proxied"`
}

type PagesDomainDNSPreview struct {
	Action                string                         `json:"action"`
	Hostname              string                         `json:"hostname"`
	Target                string                         `json:"target"`
	ProjectFingerprint    string                         `json:"projectFingerprint"`
	DomainFingerprint     string                         `json:"domainFingerprint"`
	Revision              int64                          `json:"revision"`
	DNS                   cloudflared.DNSHostnamePreview `json:"dns"`
	CreateAllowed         bool                           `json:"createAllowed"`
	KeepAllowed           bool                           `json:"keepAllowed"`
	Deletable             []string                       `json:"deletable"`
	Fingerprint           string                         `json:"fingerprint"`
	CheckedAt             time.Time                      `json:"checkedAt"`
	credentialFingerprint string
}

// Called from the final DNS guard while account/DNS locks are held; no cache mutex.
func (m *Manager) pagesDomainDNSIdentity(ctx context.Context, id, name, action, hostname string) (Credential, *Record, cloudflareapi.PagesProject, cloudflareapi.PagesDomain, error) {
	profile, credential, _, _, err := m.resolveFor(id, "pages")
	if err == nil && (credential.Token == "" || profile.AccountID == "") {
		err = ErrTokenRequired
	}
	if err != nil {
		return credential, nil, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, err
	}
	if record == nil || record.Status != "ready" && record.Status != "failed" || record.PagesConfigIntent != nil || record.PagesDeleteIntent != nil {
		return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, ErrPagesPending
	}
	if profile.AccountID != record.AccountID {
		return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, ErrPagesDrift
	}
	intent := record.PagesDomainIntent
	continuing := action == "continue" || action == "verify"
	if continuing {
		if intent == nil || intent.DNS == nil || intent.Hostname != hostname || action == "continue" && intent.DNS.Stage != "dns_ready" || action == "verify" && intent.DNS.Stage != "dns_submitted" {
			return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, ErrPagesDomainPending
		}
	} else if intent != nil {
		return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, ErrPagesDomainPending
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return credential, record, project, cloudflareapi.PagesDomain{}, err
	}
	if project.ID != record.Pages.ProjectID || project.Subdomain == "" {
		return credential, record, project, cloudflareapi.PagesDomain{}, ErrPagesDrift
	}
	items, err := m.Client.PagesDomains(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return credential, record, project, cloudflareapi.PagesDomain{}, err
	}
	var domain cloudflareapi.PagesDomain
	for _, item := range items {
		if item.Name == hostname {
			domain = item
		}
	}
	if continuing {
		if intent.Action == "attach" && domain.ZoneID != "" && domain.ZoneID != intent.DNS.ZoneID {
			return credential, record, project, domain, ErrPagesDrift
		}
		if !pagesDomainDone(intent, items) || project.Fingerprint != intent.DNS.ProjectFingerprint || project.Subdomain != intent.DNS.Target || pagesDomainCredentialFingerprint(credential) != intent.DNS.CredentialFingerprint {
			return credential, record, project, domain, ErrPagesDrift
		}
	} else if action == "attach" && domain.Name != "" || action == "detach" && domain.Name == "" {
		return credential, record, project, domain, ErrPagesDrift
	}
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err == nil && (current.ID != project.ID || current.Fingerprint != project.Fingerprint || current.Subdomain != project.Subdomain) {
		err = ErrPagesDrift
	}
	return credential, record, project, domain, err
}

func (m *Manager) PreviewPagesDomainDNS(ctx context.Context, id, name, action, hostname, zoneID string, run *tasks.Run) (PagesDomainDNSPreview, error) {
	result := PagesDomainDNSPreview{Action: action, Hostname: hostname, Deletable: []string{}}
	if !cloudflareapi.ValidPagesName(name) || !cloudflareapi.ValidPagesHostname(hostname) || !slices.Contains([]string{"attach", "detach", "continue"}, action) {
		return result, ErrInput
	}
	if err := run.Phase("reading_pages_dns", true); err != nil {
		return result, err
	}
	credential, record, project, domain, err := m.pagesDomainDNSIdentity(ctx, id, name, action, hostname)
	if err != nil {
		return result, err
	}
	if action == "continue" {
		if zoneID != "" && zoneID != record.PagesDomainIntent.DNS.ZoneID {
			return result, ErrInput
		}
		zoneID = record.PagesDomainIntent.DNS.ZoneID
	} else if domain.ZoneID != "" {
		if zoneID != "" && zoneID != domain.ZoneID {
			return result, cloudflared.ErrDNSZoneNotFound
		}
		zoneID = domain.ZoneID
	}
	dns, err := m.Accounts.PreviewHostnameDNS(ctx, id, hostname, zoneID)
	if err != nil {
		return result, err
	}
	cc, cr, cp, cd, err := m.pagesDomainDNSIdentity(ctx, id, name, action, hostname)
	if err != nil {
		return result, err
	}
	if cr.Revision != record.Revision || cp.Fingerprint != project.Fingerprint || cp.Subdomain != project.Subdomain || cd.Fingerprint != domain.Fingerprint || tokenFingerprint(cc) != tokenFingerprint(credential) {
		return result, ErrPagesDrift
	}
	result.Target, result.ProjectFingerprint, result.DomainFingerprint, result.Revision, result.DNS = project.Subdomain, project.Fingerprint, domain.Fingerprint, record.Revision, dns
	result.credentialFingerprint = pagesDomainCredentialFingerprint(credential)
	usable := dns.Zone != nil && dns.Zone.Status == "active" && !dns.Zone.Paused && len(dns.Pending) == 0
	result.CreateAllowed = usable && len(dns.Records) == 0
	for _, item := range dns.Records {
		if item.Type == "CNAME" && strings.TrimSuffix(strings.ToLower(item.Content), ".") == project.Subdomain {
			result.KeepAllowed = usable && len(dns.Records) == 1
			if usable && !item.ReadOnly && ValidFingerprint(item.Fingerprint) {
				result.Deletable = append(result.Deletable, item.ID)
			}
		}
	}
	data, err := json.Marshal(map[string]any{"action": action, "hostname": hostname, "target": project.Subdomain, "project": project.Fingerprint, "domain": domain.Fingerprint, "revision": record.Revision, "dns": dns.Fingerprint, "token": result.credentialFingerprint})
	if err != nil {
		return result, ErrInput
	}
	hash := sha256.Sum256(data)
	result.Fingerprint, result.CheckedAt = hex.EncodeToString(hash[:]), time.Now().UTC()
	return result, nil
}

func planPagesDomainDNS(p PagesDomainDNSPreview, request PagesDomainDNSRequest) (*PagesDomainDNSIntent, error) {
	if p.Fingerprint != request.Fingerprint || p.DNS.Zone == nil || p.DNS.Zone.ID != request.ZoneID {
		return nil, cloudflared.ErrDNSWriteConflict
	}
	plan := &PagesDomainDNSIntent{Operation: request.Operation, Stage: "domain", ZoneID: request.ZoneID, Target: p.Target, RecordID: request.RecordID, DNSFingerprint: p.DNS.Fingerprint, ProjectFingerprint: p.ProjectFingerprint, CredentialFingerprint: p.credentialFingerprint, Proxied: request.Proxied}
	if request.Operation == "create" && p.Action == "attach" && p.CreateAllowed && request.RecordID == "" || request.Operation == "keep" && p.Action == "attach" && p.KeepAllowed && request.RecordID == "" {
		return plan, nil
	}
	if request.Operation == "delete" && p.Action == "detach" && slices.Contains(p.Deletable, request.RecordID) {
		for _, item := range p.DNS.Records {
			if item.ID == request.RecordID {
				plan.RecordFingerprint = item.Fingerprint
				return plan, nil
			}
		}
	}
	return nil, cloudflared.ErrDNSWriteConflict
}

func (m *Manager) finishPagesDomainDNS(ctx context.Context, id, name string, record *Record, credential Credential, run *tasks.Run, result map[string]any) (map[string]any, error) {
	intent, plan := record.PagesDomainIntent, record.PagesDomainIntent.DNS
	partial := func(err error) (map[string]any, error) {
		result["verifyRequired"], result["pagesVerified"], result["dnsStage"] = true, true, plan.Stage
		if plan.Stage == "dns_ready" || plan.Stage == "dns_submitted" {
			_, cacheErr := m.RefreshPagesDomains(ctx, id, name)
			result["cacheRefreshed"] = cacheErr == nil
		}
		return result, tasks.Partial(errors.Join(err, ErrPagesDomainPending), result)
	}
	current, err := m.Accounts.PreviewHostnameDNS(ctx, id, intent.Hostname, plan.ZoneID)
	if err != nil {
		return partial(err)
	}
	if current.Fingerprint != plan.DNSFingerprint {
		return partial(cloudflared.ErrDNSWriteConflict)
	}
	_, latest, _, _, err := m.pagesDomainDNSIdentity(ctx, id, name, "continue", intent.Hostname)
	if err != nil {
		return partial(err)
	}
	if latest.Revision != record.Revision {
		return partial(ErrRevision)
	}
	if err := run.Phase("writing_pages_dns_lifecycle", false); err != nil {
		return partial(err)
	}
	plan.Stage, plan.TaskID = "dns_submitted", run.ID()
	if err := m.savePages(record, credential, false); err != nil {
		return partial(err)
	}
	if plan.Operation != "keep" {
		input := cloudflared.DNSRecordWriteRequest{Page: 1, Search: intent.Hostname, Confirm: true, ExpectedPreview: plan.DNSFingerprint, ExpectedFingerprint: plan.RecordFingerprint}
		if plan.Operation == "create" {
			input.Input = cloudflared.DNSRecordInput{Type: "CNAME", Name: intent.Hostname, Content: plan.Target, TTL: 1, Proxied: plan.Proxied}
		}
		input.BeforeWrite = func() error {
			_, latest, _, _, err := m.pagesDomainDNSIdentity(ctx, id, name, "verify", intent.Hostname)
			if err == nil && (latest.Revision != record.Revision || latest.PagesDomainIntent.DNS.TaskID != run.ID()) {
				err = ErrRevision
			}
			return err
		}
		dnsResult, writeErr := m.Accounts.MutateDNSRecord(ctx, run, id, plan.ZoneID, plan.Operation, plan.RecordID, input)
		var uncertain *tasks.PartialError
		if errors.As(writeErr, &uncertain) {
			dnsResult = uncertain.Result
		}
		if dnsResult != nil {
			result["dnsResult"] = dnsResult
		}
		if writeErr != nil || dnsResult["verified"] != true {
			if uncertain == nil {
				plan.Stage, plan.TaskID = "dns_ready", ""
				writeErr = errors.Join(writeErr, m.savePages(record, credential, false))
			}
			return partial(writeErr)
		}
		result["dnsChanged"] = true
	}
	plan.Stage = "dns_verified"
	if err := m.savePages(record, credential, false); err != nil {
		return partial(err)
	}
	record.PagesDomainIntent = nil
	if err := m.savePages(record, credential, false); err != nil {
		return partial(err)
	}
	result["verified"], result["pagesVerified"], result["dnsVerified"], result["dnsOperation"] = true, true, true, plan.Operation
	delete(result, "verifyRequired")
	_, cacheErr := m.RefreshPagesDomains(ctx, id, name)
	result["cacheRefreshed"] = cacheErr == nil
	return result, nil
}

func (m *Manager) ContinuePagesDomainDNS(ctx context.Context, id, name string, request PagesDNSRequest, run *tasks.Run) (map[string]any, error) {
	if request.ConfirmHostname != request.Hostname || !ValidFingerprint(request.Fingerprint) {
		return nil, ErrInput
	}
	p, err := m.PreviewPagesDomainDNS(ctx, id, name, "continue", request.Hostname, "", run)
	if err != nil {
		return nil, err
	}
	if p.Revision != request.Revision || p.Fingerprint != request.Fingerprint {
		return nil, ErrRevision
	}
	credential, record, _, _, err := m.pagesDomainDNSIdentity(ctx, id, name, "continue", request.Hostname)
	if err != nil {
		return nil, err
	}
	plan := record.PagesDomainIntent.DNS
	if plan.Operation == "create" && !p.CreateAllowed || plan.Operation == "keep" && !p.KeepAllowed || plan.Operation == "delete" && !slices.Contains(p.Deletable, plan.RecordID) {
		return nil, cloudflared.ErrDNSWriteConflict
	}
	plan.DNSFingerprint = p.DNS.Fingerprint
	for _, item := range p.DNS.Records {
		if item.ID == plan.RecordID {
			plan.RecordFingerprint = item.Fingerprint
		}
	}
	if err := m.savePages(record, credential, false); err != nil {
		return nil, err
	}
	return m.finishPagesDomainDNS(ctx, id, name, record, credential, run, map[string]any{"profileId": id, "name": name, "hostname": request.Hostname, "dnsChanged": false, "pagesVerified": true})
}

func (m *Manager) VerifyPagesDomainDNS(ctx context.Context, id, name string, request PagesDNSRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "hostname": request.Hostname, "remoteChanged": false, "verifyRequired": true}
	credential, record, _, _, err := m.pagesDomainDNSIdentity(ctx, id, name, "verify", request.Hostname)
	if err != nil {
		return result, err
	}
	if record.Revision != request.Revision {
		return result, ErrRevision
	}
	plan := record.PagesDomainIntent.DNS
	p, err := m.Accounts.PreviewHostnameDNS(ctx, id, request.Hostname, plan.ZoneID)
	if err != nil {
		return result, err
	}
	for _, item := range p.Pending {
		if item.ID != plan.TaskID || item.Operation != plan.Operation || item.Name != request.Hostname {
			continue
		}
		dnsResult, err := m.Accounts.VerifyPendingDNSWrite(ctx, run, id, plan.ZoneID, plan.TaskID)
		result["dnsResult"] = dnsResult
		if err != nil {
			return result, tasks.Partial(err, result)
		}
		if dnsResult["verified"] == true {
			plan.Stage = "dns_verified"
			if err := m.savePages(record, credential, false); err != nil {
				return result, tasks.Partial(err, result)
			}
			record.PagesDomainIntent = nil
			if err := m.savePages(record, credential, false); err != nil {
				return result, tasks.Partial(err, result)
			}
			delete(result, "verifyRequired")
			result["verified"], result["dnsVerified"], result["dnsOperation"] = true, true, plan.Operation
			_, cacheErr := m.RefreshPagesDomains(ctx, id, name)
			result["cacheRefreshed"] = cacheErr == nil
			return result, nil
		}
	}
	return result, tasks.Partial(ErrPagesDomainPending, result)
}
