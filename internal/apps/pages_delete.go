package apps

import (
	"context"
	"errors"
	"net/http"
	"path"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrPagesDeletePending = errors.New("此 Pages 删除结果仍待核验，请在删除页只读刷新，不要重复删除")

type PagesDeleteIntent struct {
	ProjectID   string    `json:"projectId"`
	Fingerprint string    `json:"fingerprint"`
	TaskID      string    `json:"taskId"`
	StartedAt   time.Time `json:"startedAt"`
}

func validPagesDeleteIntent(intent *PagesDeleteIntent) bool {
	return cloudflareapi.ValidPagesID(intent.ProjectID) && ValidFingerprint(intent.Fingerprint) && taskIDPattern.MatchString(intent.TaskID) && !intent.StartedAt.IsZero()
}

type PagesDeleteSnapshot struct {
	Preview    *cloudflareapi.PagesDeletePreview `json:"preview,omitempty"`
	Record     *Record                           `json:"record,omitempty"`
	Outcome    string                            `json:"outcome,omitempty"`
	CheckedAt  time.Time                         `json:"checkedAt"`
	CacheMiss  bool                              `json:"cacheMiss"`
	Stale      bool                              `json:"stale"`
	credential string
}

func (m *Manager) CachedPagesDelete(id, name string) (PagesDeleteSnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) {
		return PagesDeleteSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesDeleteSnapshot{}, err
	}
	if credential.Token == "" {
		return PagesDeleteSnapshot{}, ErrTokenRequired
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesDeleteSnapshot{}, err
	}
	snapshot, ok := m.pagesDeletions[id+":"+name]
	if !ok || snapshot.credential != tokenFingerprint(credential) {
		snapshot = PagesDeleteSnapshot{CacheMiss: true}
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) RefreshPagesDelete(ctx context.Context, id, name string) (PagesDeleteSnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) {
		return PagesDeleteSnapshot{}, ErrInput
	}
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return PagesDeleteSnapshot{}, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesDeleteSnapshot{}, err
	}
	items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "pages")
	if err != nil {
		return PagesDeleteSnapshot{}, err
	}
	snapshot := PagesDeleteSnapshot{Outcome: "absent", credential: tokenFingerprint(credential)}
	for _, item := range items {
		if item.Name != name {
			continue
		}
		preview, err := m.Client.ReadPagesDeletePreview(ctx, credential.Token, profile.AccountID, name)
		if err != nil {
			return PagesDeleteSnapshot{}, err
		}
		snapshot.Outcome, snapshot.Preview = "present", &preview
		if record != nil && record.Pages.ProjectID != preview.Project.ID {
			snapshot.Outcome = "replaced"
		}
		break
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	err = m.Accounts.WithProfile(id, func() error {
		currentProfile, current, _, _, err := m.resolveFor(id, "pages")
		if err != nil {
			return err
		}
		if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		latest, err := m.pagesRecord(id, name)
		if err != nil {
			return err
		}
		if record != nil && (latest == nil || latest.Revision != record.Revision) || record == nil && latest != nil {
			return ErrRevision
		}
		// Only the exhaustive account list can complete a pending deletion.
		if snapshot.Outcome == "absent" && latest != nil && latest.PagesDeleteIntent != nil {
			file := RecordPath(id, "pages", name)
			if err := m.Store.Remove(file); err != nil {
				return ErrRecord
			}
			_ = m.Store.Remove(path.Dir(file))
			latest = nil
			delete(m.cache, id+":pages")
			delete(m.pages, id+":"+name)
			delete(m.pagesDomains, id+":"+name)
			delete(m.pagesHistory, id+":"+name)
			delete(m.pagesLogs, id+":"+name)
		}
		snapshot.Record, snapshot.CheckedAt = latest, time.Now().UTC()
		if m.pagesDeletions == nil {
			m.pagesDeletions = map[string]PagesDeleteSnapshot{}
		}
		m.pagesDeletions[id+":"+name] = snapshot
		return nil
	})
	return snapshot, err
}

type PagesDeleteRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
	Fingerprint string `json:"fingerprint"`
}

func (m *Manager) DeletePages(ctx context.Context, id, name string, request PagesDeleteRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "resourcesPreserved": true, "dnsChanged": false}
	if !cloudflareapi.ValidPagesName(name) || request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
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
	if err := run.Phase("checking_pages_deletion", true); err != nil {
		return result, err
	}
	preview, err := m.Client.ReadPagesDeletePreview(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if preview.Project.ID != record.Pages.ProjectID || preview.Fingerprint != request.Fingerprint {
		return result, ErrPagesDrift
	}
	if err := run.Phase("deleting_pages_project", false); err != nil {
		return result, err
	}
	if record.Schema < 12 && record.Pages.Kind == "deploy" {
		// Preserve the evidence semantics of deployments recorded before v0.26.
		record.Pages.LegacyFunctionsEvidence = true
	}
	record.Schema = max(record.Schema, 13)
	record.PagesDeleteIntent = &PagesDeleteIntent{ProjectID: preview.Project.ID, Fingerprint: preview.Fingerprint, TaskID: run.ID(), StartedAt: time.Now().UTC()}
	if err := m.savePages(record, credential, false); err != nil {
		return result, err
	}
	// Recheck after persistence, before the irreversible request.
	current, checkErr := m.Client.ReadPagesDeletePreview(ctx, credential.Token, profile.AccountID, name)
	if checkErr == nil && current.Fingerprint != preview.Fingerprint {
		checkErr = ErrPagesDrift
	}
	if checkErr == nil {
		currentProfile, currentToken, err := m.pagesCredential(id)
		checkErr = err
		if err == nil && (currentProfile.AccountID != profile.AccountID || tokenFingerprint(currentToken) != tokenFingerprint(credential)) {
			checkErr = ErrRevision
		}
	}
	if checkErr != nil {
		record.PagesDeleteIntent = nil
		return result, errors.Join(checkErr, m.savePages(record, credential, false))
	}
	writeErr := m.Client.DeletePagesProject(ctx, credential.Token, profile.AccountID, name)
	var apiErr *cloudflareapi.Error
	if isDefiniteWorkerRejection(writeErr) && errors.As(writeErr, &apiErr) && apiErr.Status != http.StatusNotFound {
		record.PagesDeleteIntent = nil
		return result, errors.Join(writeErr, m.savePages(record, credential, false))
	}
	_ = run.Phase("verifying_pages_deletion", false)
	snapshot, verifyErr := m.RefreshPagesDelete(ctx, id, name)
	if verifyErr == nil && snapshot.Outcome == "absent" && snapshot.Record == nil {
		result["deleted"], result["verified"] = true, true
		return result, nil
	}
	result["verifyRequired"] = true
	if verifyErr == nil {
		verifyErr = ErrPagesDeletePending
	}
	return result, tasks.Partial(errors.Join(writeErr, verifyErr), result)
}

func (m *Manager) AcknowledgePagesDelete(ctx context.Context, id, name string, request PagesDeleteRequest) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
	if !cloudflareapi.ValidPagesName(name) || request.ConfirmName != name || request.Revision < 1 || !ValidFingerprint(request.Fingerprint) {
		return result, ErrInput
	}
	_, credential, err := m.pagesCredential(id)
	if err != nil {
		return result, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return result, err
	}
	if record == nil || record.Revision != request.Revision || record.PagesDeleteIntent == nil {
		return result, ErrRevision
	}
	snapshot, err := m.RefreshPagesDelete(ctx, id, name)
	if err != nil {
		return result, err
	}
	if snapshot.Outcome == "absent" {
		result["deleted"] = true
		return result, nil
	}
	if snapshot.Preview == nil || snapshot.Preview.Fingerprint != request.Fingerprint {
		return result, ErrPagesDrift
	}
	record.PagesDeleteIntent = nil
	if err := m.savePages(record, credential, false); err != nil {
		return result, err
	}
	result["accepted"] = true
	return result, nil
}
