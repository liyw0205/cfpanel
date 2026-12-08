package apps

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrD1ExportPending = errors.New("D1 导出尚未完成，可继续查询已有导出；不会自动重新发起")
var ErrD1ExportUnknown = errors.New("未收到 D1 导出标记，云端可能仍在导出；请在 Cloudflare 核对后再决定是否重新发起")

type d1ContentAccess struct {
	profileID  string
	accountID  string
	entry      ManagedResource
	credential Credential
}

func (m *Manager) d1ContentAccess(id, entryID string, revision int64) (d1ContentAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, index, err := m.managedResource(id, entryID, revision)
	if err != nil {
		return d1ContentAccess{}, err
	}
	entry := file.Resources[index]
	if entry.Resource.Type != "d1" {
		return d1ContentAccess{}, ErrInput
	}
	if entry.Delete != nil {
		return d1ContentAccess{}, ErrResourceDeletePending
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	if err != nil {
		return d1ContentAccess{}, err
	}
	if profile.AccountID != file.AccountID {
		return d1ContentAccess{}, ErrRevision
	}
	if credential.Token == "" {
		return d1ContentAccess{}, ErrTokenRequired
	}
	return d1ContentAccess{profileID: id, accountID: file.AccountID, entry: entry, credential: credential}, nil
}

func (m *Manager) checkD1Access(access d1ContentAccess) error {
	current, err := m.d1ContentAccess(access.profileID, access.entry.ID, access.entry.Revision)
	if err != nil {
		return err
	}
	if current.accountID != access.accountID || current.entry.Resource != access.entry.Resource || current.entry.Provider != access.entry.Provider || tokenFingerprint(current.credential) != tokenFingerprint(access.credential) {
		return ErrRevision
	}
	return nil
}

func (m *Manager) openD1Content(ctx context.Context, id, entryID string, revision int64) (d1ContentAccess, error) {
	access, err := m.d1ContentAccess(id, entryID, revision)
	if err != nil {
		return access, err
	}
	remote, err := m.Client.ReadWorkerResource(ctx, access.credential.Token, access.accountID, "d1", access.entry.Resource.ID, "")
	if err != nil {
		return access, err
	}
	if !sameManagedIdentity(access.entry.Resource, remote) {
		return access, ErrRevision
	}
	return access, m.checkD1Access(access)
}

func (m *Manager) ListD1Tables(ctx context.Context, id, entryID string, revision int64, offset int) (cloudflareapi.D1TablesPage, error) {
	access, err := m.openD1Content(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.D1TablesPage{}, err
	}
	page, err := m.Client.ListD1Tables(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, offset)
	if err != nil {
		return cloudflareapi.D1TablesPage{}, err
	}
	return page, m.checkD1Access(access)
}

func (m *Manager) ReadD1Rows(ctx context.Context, id, entryID string, revision int64, table string, offset int) (cloudflareapi.D1RowsPage, error) {
	access, err := m.openD1Content(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.D1RowsPage{}, err
	}
	page, err := m.Client.ReadD1Rows(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, table, offset)
	if err != nil {
		return cloudflareapi.D1RowsPage{}, err
	}
	return page, m.checkD1Access(access)
}

type D1ExportRequest struct {
	Revision      int64                         `json:"revision"`
	ConfirmName   string                        `json:"confirmName"`
	ConfirmImpact bool                          `json:"confirmImpact"`
	Options       cloudflareapi.D1ExportOptions `json:"options"`
	ResumeTaskID  string                        `json:"resumeTaskId,omitempty"`
}

type D1ExportRecord struct {
	EntryID          string                        `json:"entryId"`
	Revision         int64                         `json:"revision"`
	AccountID        string                        `json:"accountId"`
	Database         cloudflareapi.WorkerResource  `json:"database"`
	Provider         string                        `json:"provider"`
	TokenFingerprint string                        `json:"tokenFingerprint"`
	Options          cloudflareapi.D1ExportOptions `json:"options"`
	StartedAt        time.Time                     `json:"startedAt"`
	Bookmark         string                        `json:"bookmark"`
	Status           string                        `json:"status"`
}

func D1ExportTaskRecord(task tasks.Task, id, entryID string) (D1ExportRecord, error) {
	var record D1ExportRecord
	if task.Kind != "apps.resources.d1.export" || task.TargetID != "account:"+id {
		return record, ErrInput
	}
	data, err := json.Marshal(task.Result["d1Export"])
	if err != nil || json.Unmarshal(data, &record) != nil || record.EntryID != entryID || record.Revision < 1 || !cloudflareapi.ValidAccountID(record.AccountID) || record.Database.Type != "d1" || !cloudflareapi.ValidResourceReference("d1", record.Database.ID, "") || !cloudflareapi.ValidProvider(record.Provider) || !record.Options.Valid() || record.StartedAt.IsZero() || !cloudflareapi.ValidD1Bookmark(record.Bookmark) || record.Status != "active" && record.Status != "complete" {
		return D1ExportRecord{}, ErrInput
	}
	revision, fingerprint, ok := strings.Cut(record.TokenFingerprint, ":")
	n, err := strconv.ParseInt(revision, 10, 64)
	if !ok || err != nil || n < 0 || !ValidFingerprint(fingerprint) {
		return D1ExportRecord{}, ErrInput
	}
	return record, nil
}

func (r D1ExportRecord) matches(access d1ContentAccess) bool {
	return r.EntryID == access.entry.ID && r.Revision == access.entry.Revision && r.AccountID == access.accountID && r.Database == access.entry.Resource && r.Provider == access.entry.Provider && r.TokenFingerprint == tokenFingerprint(access.credential)
}

func (m *Manager) ExportD1(ctx context.Context, id, entryID string, request D1ExportRequest, previous *D1ExportRecord, run *tasks.Run) (map[string]any, error) {
	access, err := m.openD1Content(ctx, id, entryID, request.Revision)
	if err != nil {
		return nil, err
	}
	if !request.ConfirmImpact || request.ConfirmName != access.entry.Resource.Name || !request.Options.Valid() {
		return nil, cloudflareapi.ErrD1Input
	}
	m.mu.Lock()
	err = m.checkD1Peers(access.accountID, access.entry.Resource)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	record := D1ExportRecord{EntryID: entryID, Revision: request.Revision, AccountID: access.accountID, Database: access.entry.Resource, Provider: access.entry.Provider, TokenFingerprint: tokenFingerprint(access.credential), Options: request.Options, StartedAt: time.Now().UTC(), Status: "starting"}
	if previous != nil {
		if !previous.matches(access) || previous.Options != request.Options || !cloudflareapi.ValidD1Bookmark(previous.Bookmark) {
			return nil, ErrRevision
		}
		if time.Since(previous.StartedAt) > time.Hour {
			return nil, cloudflareapi.ErrD1Download
		}
		record = *previous
	}
	result := func() map[string]any { return map[string]any{"entryId": entryID, "d1Export": record} }
	if err := run.Phase("exporting_d1", false); err != nil {
		return nil, err
	}
	if err := run.SnapshotResult(result()); err != nil {
		return result(), err
	}
	for {
		if err := m.checkD1Access(access); err != nil {
			return result(), err
		}
		status, err := m.Client.D1Export(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, record.Options, record.Bookmark)
		if err != nil {
			if errors.Is(err, cloudflareapi.ErrD1Export) {
				record.Status = "error"
				return result(), err
			}
			if record.Bookmark == "" {
				return result(), errors.Join(err, ErrD1ExportUnknown)
			}
			return result(), errors.Join(err, ErrD1ExportPending)
		}
		changed := record.Bookmark != status.Bookmark || record.Status != status.Status
		record.Bookmark, record.Status = status.Bookmark, status.Status
		if changed {
			if err := run.SnapshotResult(result()); err != nil {
				return result(), err
			}
		}
		if err := m.checkD1Access(access); err != nil {
			return result(), err
		}
		if status.Status == "complete" {
			return result(), nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result(), errors.Join(ctx.Err(), ErrD1ExportPending)
		case <-timer.C:
		}
	}
}

func (m *Manager) DownloadD1Export(ctx context.Context, id, entryID string, revision int64, record D1ExportRecord) ([]byte, error) {
	access, err := m.openD1Content(ctx, id, entryID, revision)
	if err != nil {
		return nil, err
	}
	if !record.matches(access) {
		return nil, ErrRevision
	}
	if record.Status != "complete" || !cloudflareapi.ValidD1Bookmark(record.Bookmark) || time.Since(record.StartedAt) > time.Hour {
		return nil, cloudflareapi.ErrD1Download
	}
	status, err := m.Client.D1Export(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, record.Options, record.Bookmark)
	if err != nil {
		return nil, err
	}
	if status.Status != "complete" || status.Bookmark != record.Bookmark {
		return nil, ErrD1ExportPending
	}
	if err := m.checkD1Access(access); err != nil {
		return nil, err
	}
	data, err := m.Client.DownloadD1Export(ctx, status.Result.SignedURL)
	if err != nil {
		return nil, err
	}
	return data, m.checkD1Access(access)
}
