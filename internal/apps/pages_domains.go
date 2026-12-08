package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrPagesDomainPending = errors.New("此 Pages 域名操作仍待核验，请刷新域名或明确接受当前状态")

type PagesDomainIntent struct {
	Action      string                `json:"action"`
	ProjectID   string                `json:"projectId"`
	Hostname    string                `json:"hostname"`
	Fingerprint string                `json:"fingerprint,omitempty"`
	Accepted    bool                  `json:"accepted,omitempty"`
	TaskID      string                `json:"taskId"`
	StartedAt   time.Time             `json:"startedAt"`
	DNS         *PagesDomainDNSIntent `json:"dns,omitempty"`
}

func validPagesDomainIntent(intent *PagesDomainIntent) bool {
	return (intent.DNS == nil || validPagesDomainDNSIntent(intent)) && cloudflareapi.ValidPagesID(intent.ProjectID) && cloudflareapi.ValidPagesHostname(intent.Hostname) && taskIDPattern.MatchString(intent.TaskID) && !intent.StartedAt.IsZero() &&
		(intent.Action == "attach" && (!intent.Accepted && intent.Fingerprint == "" || intent.Accepted && ValidFingerprint(intent.Fingerprint)) || (intent.Action == "detach" || intent.Action == "retry") && ValidFingerprint(intent.Fingerprint))
}

type PagesDomainsSnapshot struct {
	Items       []cloudflareapi.PagesDomain `json:"items"`
	Record      *Record                     `json:"record,omitempty"`
	CheckedAt   time.Time                   `json:"checkedAt"`
	CacheMiss   bool                        `json:"cacheMiss"`
	Stale       bool                        `json:"stale"`
	fingerprint string
}

func (m *Manager) CachedPagesDomains(id, name string) (PagesDomainsSnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) {
		return PagesDomainsSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	if credential.Token == "" {
		return PagesDomainsSnapshot{}, ErrTokenRequired
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	snapshot, ok := m.pagesDomains[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) {
		snapshot = PagesDomainsSnapshot{Items: []cloudflareapi.PagesDomain{}, CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func pagesDomainDone(intent *PagesDomainIntent, items []cloudflareapi.PagesDomain) bool {
	for _, domain := range items {
		if domain.Name != intent.Hostname {
			continue
		}
		return intent.Action != "detach" && intent.Accepted && intent.Fingerprint == domain.Fingerprint
	}
	return intent.Action == "detach"
}

func (m *Manager) RefreshPagesDomains(ctx context.Context, id, name string) (PagesDomainsSnapshot, error) {
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	items, err := m.Client.PagesDomains(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	// A complete list is only evidence for the same project, not a same-name replacement.
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	if current.ID != project.ID {
		return PagesDomainsSnapshot{}, ErrPagesDrift
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	if record != nil && record.PagesDomainIntent != nil {
		if record.PagesDomainIntent.ProjectID != current.ID {
			return PagesDomainsSnapshot{}, ErrPagesDrift
		}
		if pagesDomainDone(record.PagesDomainIntent, items) {
			plan := record.PagesDomainIntent.DNS
			if plan == nil || plan.Stage == "dns_verified" {
				record.PagesDomainIntent = nil
			} else if plan.Stage == "domain" {
				plan.Stage = "dns_ready"
			} else {
				plan = nil
			}
			if record.PagesDomainIntent == nil || plan != nil {
				if err := m.savePages(record, credential, false); err != nil {
					return PagesDomainsSnapshot{}, err
				}
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, token, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(token) != tokenFingerprint(credential) {
		return PagesDomainsSnapshot{}, ErrRevision
	}
	record, err = m.pagesRecord(id, name)
	if err != nil {
		return PagesDomainsSnapshot{}, err
	}
	snapshot := PagesDomainsSnapshot{Items: items, Record: record, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	if m.pagesDomains == nil {
		m.pagesDomains = map[string]PagesDomainsSnapshot{}
	}
	m.pagesDomains[id+":"+name] = snapshot
	return snapshot, nil
}

type PagesDomainRequest struct {
	ConfirmName        string                 `json:"confirmName"`
	ConfirmHostname    string                 `json:"confirmHostname"`
	Revision           int64                  `json:"revision"`
	Hostname           string                 `json:"hostname"`
	ProjectFingerprint string                 `json:"projectFingerprint"`
	Fingerprint        string                 `json:"fingerprint"`
	DNS                *PagesDomainDNSRequest `json:"dns,omitempty"`
}

func (m *Manager) ChangePagesDomain(ctx context.Context, id, name, action string, request PagesDomainRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "hostname": request.Hostname, "action": action, "dnsChanged": false}
	if request.ConfirmName != name || !cloudflareapi.ValidPagesHostname(request.Hostname) || !ValidFingerprint(request.ProjectFingerprint) || action != "attach" && action != "detach" && action != "retry" || action != "attach" && (!ValidFingerprint(request.Fingerprint) || request.ConfirmHostname != request.Hostname) {
		return result, ErrInput
	}
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Revision != request.Revision {
		return result, ErrRevision
	}
	if record.PagesDeleteIntent != nil {
		return result, ErrPagesDeletePending
	}
	if record.PagesDomainIntent != nil {
		return result, ErrPagesDomainPending
	}
	if record.PagesConfigIntent != nil {
		return result, ErrPagesConfigPending
	}
	if record.Status != "ready" && record.Status != "failed" {
		return result, ErrPagesPending
	}
	if err := run.Phase("checking_pages_domain", true); err != nil {
		return result, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if project.ID != record.Pages.ProjectID || project.Fingerprint != request.ProjectFingerprint {
		return result, ErrPagesDrift
	}
	items, err := m.Client.PagesDomains(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	var existing *cloudflareapi.PagesDomain
	for i := range items {
		if items[i].Name == request.Hostname {
			existing = &items[i]
		}
	}
	if action == "attach" && existing != nil {
		return result, cloudflareapi.ErrDomainConflict
	}
	if action != "attach" && (existing == nil || existing.Fingerprint != request.Fingerprint) {
		return result, ErrPagesDrift
	}
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if current.ID != project.ID || current.Fingerprint != request.ProjectFingerprint {
		return result, ErrPagesDrift
	}
	var dnsPlan *PagesDomainDNSIntent
	if request.DNS != nil {
		preview, err := m.PreviewPagesDomainDNS(ctx, id, name, action, request.Hostname, request.DNS.ZoneID, run)
		if err != nil {
			return result, err
		}
		if preview.Revision != request.Revision || preview.ProjectFingerprint != request.ProjectFingerprint || preview.DomainFingerprint != request.Fingerprint || request.ConfirmHostname != request.Hostname {
			return result, ErrPagesDrift
		}
		dnsPlan, err = planPagesDomainDNS(preview, *request.DNS)
		if err != nil {
			return result, err
		}
	}
	intent := &PagesDomainIntent{Action: action, ProjectID: project.ID, Hostname: request.Hostname, TaskID: run.ID(), StartedAt: time.Now().UTC()}
	intent.DNS = dnsPlan
	if existing != nil {
		intent.Fingerprint = existing.Fingerprint
	}
	record.Schema, record.PagesDomainIntent = max(record.Schema, 9), intent
	if dnsPlan != nil {
		record.Schema = max(record.Schema, 16)
	}
	if err := run.Phase("writing_pages_domain", false); err != nil {
		return result, err
	}
	if err := m.savePages(record, credential, false); err != nil {
		return result, err
	}
	domain, writeErr := m.Client.ChangePagesDomain(ctx, credential.Token, profile.AccountID, name, request.Hostname, action)
	if isDefiniteWorkerRejection(writeErr) {
		record.PagesDomainIntent = nil
		return result, errors.Join(writeErr, m.savePages(record, credential, false))
	}
	if writeErr == nil {
		intent.Accepted = true
		if domain != nil {
			if existing != nil && domain.Fingerprint != existing.Fingerprint {
				writeErr = ErrPagesDrift
				intent.Accepted = false
			} else {
				intent.Fingerprint = domain.Fingerprint
			}
		}
		if err := m.savePages(record, credential, false); err != nil {
			writeErr = errors.Join(writeErr, err)
		}
	}
	_ = run.Phase("verifying_pages_domain", false)
	snapshot, verifyErr := m.RefreshPagesDomains(ctx, id, name)
	if dnsPlan != nil && verifyErr == nil && snapshot.Record != nil && snapshot.Record.PagesDomainIntent != nil && snapshot.Record.PagesDomainIntent.DNS.Stage == "dns_ready" {
		result["pagesVerified"] = true
		result, err := m.finishPagesDomainDNS(ctx, id, name, snapshot.Record, credential, run, result)
		if err == nil {
			for _, item := range snapshot.Items {
				if item.Name == request.Hostname {
					result["activationPending"] = item.Status != "active"
				}
			}
		}
		return result, err
	}
	if verifyErr == nil && snapshot.Record != nil && snapshot.Record.PagesDomainIntent == nil {
		result["verified"] = true
		for _, item := range snapshot.Items {
			if item.Name == request.Hostname {
				result["domainStatus"] = item.Status
				result["activationPending"] = item.Status != "active"
			}
		}
		return result, nil
	}
	result["verifyRequired"] = true
	return result, tasks.Partial(errors.Join(writeErr, verifyErr, ErrPagesDomainPending), result)
}

func (m *Manager) AcknowledgePagesDomain(ctx context.Context, id, name string, revision int64, runs ...*tasks.Run) error {
	_, credential, err := m.pagesCredential(id)
	if err != nil {
		return err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return err
	}
	if record == nil || record.Revision != revision || record.PagesDomainIntent == nil {
		return ErrRevision
	}
	if _, err := m.RefreshPagesDomains(ctx, id, name); err != nil {
		return err
	}
	latest, err := m.pagesRecord(id, name)
	if err != nil || latest == nil {
		return errors.Join(err, ErrRevision)
	}
	if latest.PagesDomainIntent == nil {
		return nil
	}
	if latest.Revision != revision {
		return ErrRevision
	}
	if plan := latest.PagesDomainIntent.DNS; plan != nil && plan.Stage == "dns_submitted" {
		pending, err := m.Accounts.PendingDNSWrites(id, plan.ZoneID)
		if err != nil {
			return err
		}
		for _, item := range pending {
			if item.ID == plan.TaskID {
				if len(runs) == 0 || runs[0] == nil {
					return ErrPagesDomainPending
				}
				if _, err := m.Accounts.DismissPendingDNSWrite(runs[0], id, plan.ZoneID, plan.TaskID); err != nil {
					return err
				}
			}
		}
	}
	latest.PagesDomainIntent = nil
	return m.savePages(latest, credential, false)
}
