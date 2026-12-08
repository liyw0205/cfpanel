package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type PagesDNSPreview struct {
	Hostname              string                         `json:"hostname"`
	Target                string                         `json:"target"`
	ProjectID             string                         `json:"projectId"`
	ProjectFingerprint    string                         `json:"projectFingerprint"`
	DomainFingerprint     string                         `json:"domainFingerprint"`
	Revision              int64                          `json:"revision"`
	DNS                   cloudflared.DNSHostnamePreview `json:"dns"`
	CreateAllowed         bool                           `json:"createAllowed"`
	Deletable             []string                       `json:"deletable"`
	Fingerprint           string                         `json:"fingerprint"`
	CheckedAt             time.Time                      `json:"checkedAt"`
	credentialFingerprint string
}

type PagesDNSRequest struct {
	Hostname        string `json:"hostname"`
	ZoneID          string `json:"zoneId,omitempty"`
	RecordID        string `json:"recordId,omitempty"`
	IntentID        string `json:"intentId,omitempty"`
	ConfirmHostname string `json:"confirmHostname,omitempty"`
	Revision        int64  `json:"revision,omitempty"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	Proxied         bool   `json:"proxied"`
}

func (m *Manager) pagesDNSIdentity(ctx context.Context, id, name, hostname string) (Credential, *Record, cloudflareapi.PagesProject, cloudflareapi.PagesDomain, error) {
	// DNS writes hold the account operation lock. Do not acquire the cache mutex
	// here: savePages takes those locks in the opposite order.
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
	if record == nil || record.Status != "ready" && record.Status != "failed" || record.PagesDomainIntent != nil || record.PagesConfigIntent != nil || record.PagesDeleteIntent != nil {
		return credential, record, cloudflareapi.PagesProject{}, cloudflareapi.PagesDomain{}, ErrPagesPending
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return credential, record, project, cloudflareapi.PagesDomain{}, err
	}
	if project.ID != record.Pages.ProjectID || project.Subdomain == "" {
		return credential, record, project, cloudflareapi.PagesDomain{}, ErrPagesDrift
	}
	domains, err := m.Client.PagesDomains(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return credential, record, project, cloudflareapi.PagesDomain{}, err
	}
	for _, domain := range domains {
		if domain.Name == hostname {
			current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
			if err == nil && (current.ID != project.ID || current.Fingerprint != project.Fingerprint) {
				err = ErrPagesDrift
			}
			return credential, record, project, domain, err
		}
	}
	return credential, record, project, cloudflareapi.PagesDomain{}, ErrPagesDrift
}

func (m *Manager) PreviewPagesDNS(ctx context.Context, id, name, hostname, zoneID string, run *tasks.Run) (PagesDNSPreview, error) {
	result := PagesDNSPreview{Hostname: hostname, Deletable: []string{}}
	if !cloudflareapi.ValidPagesName(name) || !cloudflareapi.ValidPagesHostname(hostname) {
		return result, ErrInput
	}
	if err := run.Phase("reading_pages_dns", true); err != nil {
		return result, err
	}
	credential, record, project, domain, err := m.pagesDNSIdentity(ctx, id, name, hostname)
	if err != nil {
		return result, err
	}
	if domain.ZoneID != "" {
		if zoneID != "" && zoneID != domain.ZoneID {
			return result, cloudflared.ErrDNSZoneNotFound
		}
		zoneID = domain.ZoneID
	}
	dns, err := m.Accounts.PreviewHostnameDNS(ctx, id, hostname, zoneID)
	if err != nil {
		return result, err
	}
	currentCredential, currentRecord, currentProject, currentDomain, err := m.pagesDNSIdentity(ctx, id, name, hostname)
	if err != nil {
		return result, err
	}
	if currentRecord.Revision != record.Revision || currentProject.Fingerprint != project.Fingerprint || currentDomain.Fingerprint != domain.Fingerprint || tokenFingerprint(currentCredential) != tokenFingerprint(credential) {
		return result, ErrPagesDrift
	}
	result.Target, result.ProjectID, result.ProjectFingerprint, result.DomainFingerprint, result.Revision, result.DNS = project.Subdomain, project.ID, project.Fingerprint, domain.Fingerprint, record.Revision, dns
	result.credentialFingerprint = tokenFingerprint(credential)
	usable := dns.Zone != nil && dns.Zone.Status == "active" && !dns.Zone.Paused && len(dns.Pending) == 0
	result.CreateAllowed = usable && len(dns.Records) == 0
	for _, item := range dns.Records {
		if usable && item.Type == "CNAME" && strings.TrimSuffix(strings.ToLower(item.Content), ".") == project.Subdomain && !item.ReadOnly && ValidFingerprint(item.Fingerprint) {
			result.Deletable = append(result.Deletable, item.ID)
		}
	}
	data, err := json.Marshal(map[string]any{"project": project.Fingerprint, "domain": domain.Fingerprint, "revision": record.Revision, "dns": dns.Fingerprint, "token": tokenFingerprint(credential)})
	if err != nil {
		return result, ErrInput
	}
	hash := sha256.Sum256(data)
	result.Fingerprint, result.CheckedAt = hex.EncodeToString(hash[:]), time.Now().UTC()
	return result, nil
}

func pagesDNSResult(id, name, hostname string, result map[string]any, err error) (map[string]any, error) {
	var partial *tasks.PartialError
	if errors.As(err, &partial) {
		result = partial.Result
	}
	if result == nil {
		result = map[string]any{}
	}
	result["profileId"], result["name"], result["hostname"] = id, name, hostname
	if partial != nil {
		return result, tasks.Partial(partial.Cause, result)
	}
	return result, err
}

func (m *Manager) MutatePagesDNS(ctx context.Context, id, name, action string, request PagesDNSRequest, run *tasks.Run) (map[string]any, error) {
	if action != "create" && action != "delete" || request.ConfirmHostname != request.Hostname || !ValidFingerprint(request.Fingerprint) || request.Revision < 1 {
		return nil, ErrInput
	}
	preview, err := m.PreviewPagesDNS(ctx, id, name, request.Hostname, request.ZoneID, run)
	if err != nil {
		return nil, err
	}
	if preview.Fingerprint != request.Fingerprint || preview.Revision != request.Revision || preview.DNS.Zone == nil || preview.DNS.Zone.ID != request.ZoneID {
		return nil, cloudflared.ErrDNSWriteConflict
	}
	input := cloudflared.DNSRecordWriteRequest{Page: 1, Search: request.Hostname, Confirm: true, ExpectedPreview: preview.DNS.Fingerprint}
	if action == "create" {
		if !preview.CreateAllowed || request.RecordID != "" {
			return nil, cloudflared.ErrDNSWriteConflict
		}
		input.Input = cloudflared.DNSRecordInput{Type: "CNAME", Name: request.Hostname, Content: preview.Target, TTL: 1, Proxied: request.Proxied}
	} else {
		allowed := false
		for _, item := range preview.DNS.Records {
			for _, recordID := range preview.Deletable {
				if item.ID == request.RecordID && recordID == item.ID {
					input.ExpectedFingerprint, allowed = item.Fingerprint, true
				}
			}
		}
		if !allowed {
			return nil, cloudflared.ErrDNSWriteConflict
		}
	}
	input.BeforeWrite = func() error {
		credential, record, project, domain, err := m.pagesDNSIdentity(ctx, id, name, request.Hostname)
		if err != nil {
			return err
		}
		if tokenFingerprint(credential) != preview.credentialFingerprint || record.Revision != preview.Revision || project.Fingerprint != preview.ProjectFingerprint || domain.Fingerprint != preview.DomainFingerprint {
			return ErrPagesDrift
		}
		return nil
	}
	result, err := m.Accounts.MutateDNSRecord(ctx, run, id, request.ZoneID, action, request.RecordID, input)
	return pagesDNSResult(id, name, request.Hostname, result, err)
}

func (m *Manager) ReviewPagesDNS(ctx context.Context, id, name, action string, request PagesDNSRequest, run *tasks.Run) (map[string]any, error) {
	if !cloudflareapi.ValidPagesHostname(request.Hostname) || !cloudflared.ValidDNSResourceID(request.ZoneID) || !taskIDPattern.MatchString(request.IntentID) || action != "verify" && action != "dismiss" || action == "dismiss" && request.ConfirmHostname != request.Hostname {
		return nil, ErrInput
	}
	items, err := m.Accounts.PendingDNSWrites(id, request.ZoneID)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID != request.IntentID || item.Name != request.Hostname {
			continue
		}
		var result map[string]any
		if action == "verify" {
			result, err = m.Accounts.VerifyPendingDNSWrite(ctx, run, id, request.ZoneID, request.IntentID)
		} else {
			result, err = m.Accounts.DismissPendingDNSWrite(run, id, request.ZoneID, request.IntentID)
		}
		return pagesDNSResult(id, name, request.Hostname, result, err)
	}
	return nil, cloudflared.ErrDNSWriteReviewRequired
}
