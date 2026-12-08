package apps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrD1MutationPending = errors.New("D1 SQL 执行结果待核验，请继续查询或明确接受未核验结果；不会重新执行 SQL")
var ErrD1MutationChanged = errors.New("D1 目标、SQL 草稿、执行记录或有效 Token 已变化，请重新预览")

type D1MutationRequest struct {
	Revision      int64  `json:"revision"`
	Purpose       string `json:"purpose"`
	Label         string `json:"label"`
	SQL           string `json:"sql,omitempty"`
	Fingerprint   string `json:"fingerprint"`
	ConfirmName   string `json:"confirmName"`
	ConfirmImpact bool   `json:"confirmImpact"`
	ConfirmRepeat bool   `json:"confirmRepeat"`
}

type D1Execution struct {
	TaskID      string    `json:"taskId"`
	Purpose     string    `json:"purpose"`
	Label       string    `json:"label"`
	SHA256      string    `json:"sha256"`
	Bytes       int       `json:"bytes"`
	CreatedAt   time.Time `json:"createdAt"`
	FinishedAt  time.Time `json:"finishedAt,omitempty"`
	Outcome     string    `json:"outcome,omitempty"`
	Queries     int64     `json:"queries,omitempty"`
	RowsRead    int64     `json:"rowsRead,omitempty"`
	RowsWritten int64     `json:"rowsWritten,omitempty"`
}

type D1MutationIntent struct {
	D1Execution
	Stage    string `json:"stage"`
	Bookmark string `json:"bookmark,omitempty"`
}

type D1MutationInput struct {
	Request D1MutationRequest
	Data    []byte
	SHA256  string
}

type D1MutationPreview struct {
	Fingerprint string `json:"fingerprint"`
	SHA256      string `json:"sha256"`
	Bytes       int    `json:"bytes"`
	Repeated    bool   `json:"repeated"`
}

func validD1Purpose(purpose, label string) bool {
	return (purpose == "write" || purpose == "initialize" || purpose == "migrate" || purpose == "restore") && len(label) <= 128 && utf8.ValidString(label) && !strings.ContainsAny(label, "\x00\r\n") && (purpose != "migrate" || strings.TrimSpace(label) != "")
}

func validD1Execution(record D1Execution, pending bool) bool {
	if !ValidResourceEntryID(record.TaskID) || !validD1Purpose(record.Purpose, record.Label) || !ValidFingerprint(record.SHA256) || record.Bytes < 1 || record.Bytes > cloudflareapi.D1ImportLimit || record.CreatedAt.IsZero() || record.Queries < 0 || record.RowsRead < 0 || record.RowsWritten < 0 {
		return false
	}
	if pending {
		return record.Outcome == "" && record.FinishedAt.IsZero() && record.Queries == 0 && record.RowsRead == 0 && record.RowsWritten == 0
	}
	return !record.FinishedAt.IsZero() && !record.FinishedAt.Before(record.CreatedAt) && (record.Outcome == "complete" || record.Outcome == "error" || record.Outcome == "not_started" || record.Outcome == "unchecked")
}

func validD1State(entry ManagedResource) bool {
	if len(entry.D1History) > 10 || (entry.D1 != nil || len(entry.D1History) > 0) && entry.Resource.Type != "d1" {
		return false
	}
	seen := map[string]bool{}
	for _, record := range entry.D1History {
		if !validD1Execution(record, false) || seen[record.TaskID] {
			return false
		}
		seen[record.TaskID] = true
	}
	if intent := entry.D1; intent != nil {
		if entry.Delete != nil || entry.KV != nil || seen[intent.TaskID] || !validD1Execution(intent.D1Execution, true) {
			return false
		}
		if intent.Stage == "polling" {
			return cloudflareapi.ValidD1Bookmark(intent.Bookmark)
		}
		return (intent.Stage == "starting" || intent.Stage == "uploading" || intent.Stage == "ingesting") && intent.Bookmark == ""
	}
	return true
}

func PrepareD1Mutation(request D1MutationRequest, file []byte) (D1MutationInput, error) {
	data := file
	if file != nil && request.SQL != "" {
		return D1MutationInput{}, cloudflareapi.ErrD1Input
	}
	if file == nil {
		if len(request.SQL) > 1<<20 {
			return D1MutationInput{}, cloudflareapi.ErrD1Input
		}
		data = []byte(request.SQL)
	}
	if request.Revision < 1 || !validD1Purpose(request.Purpose, request.Label) || len(data) == 0 || len(data) > cloudflareapi.D1ImportLimit || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || strings.TrimSpace(string(data)) == "" {
		return D1MutationInput{}, cloudflareapi.ErrD1Input
	}
	request.SQL = ""
	return D1MutationInput{Request: request, Data: data, SHA256: kvHash(data)}, nil
}

// Called under m.mu; the same cloud database may be registered in multiple local profiles.
func (m *Manager) checkD1Peers(accountID string, resource cloudflareapi.WorkerResource) error {
	for _, account := range m.Accounts.All() {
		profile, ok := m.Accounts.Profile(account.ID)
		if !ok || profile.AccountID != accountID {
			continue
		}
		file, err := m.resourceCreates(account.ID)
		if err != nil {
			return err
		}
		for _, item := range file.Resources {
			if resourceKey(item.Resource) == resourceKey(resource) && (item.D1 != nil || item.Delete != nil) {
				return ErrD1MutationPending
			}
		}
	}
	return nil
}

func (m *Manager) previewD1Locked(ctx context.Context, id, entryID string, input D1MutationInput) (D1MutationPreview, d1ContentAccess, error) {
	preview := D1MutationPreview{SHA256: input.SHA256, Bytes: len(input.Data)}
	file, index, err := m.managedResource(id, entryID, input.Request.Revision)
	if err != nil {
		return preview, d1ContentAccess{}, err
	}
	entry := file.Resources[index]
	if entry.Resource.Type != "d1" {
		return preview, d1ContentAccess{}, ErrInput
	}
	if err := m.checkD1Peers(file.AccountID, entry.Resource); err != nil {
		return preview, d1ContentAccess{}, err
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	access := d1ContentAccess{profileID: id, accountID: file.AccountID, entry: entry, credential: credential}
	if err != nil || profile.AccountID != file.AccountID || credential.Token == "" {
		return preview, access, errors.Join(err, ErrTokenRequired)
	}
	remote, err := m.Client.ReadWorkerResource(ctx, credential.Token, file.AccountID, "d1", entry.Resource.ID, "")
	if err != nil || !sameManagedIdentity(entry.Resource, remote) {
		return preview, access, errors.Join(err, ErrD1MutationChanged)
	}
	for _, record := range entry.D1History {
		if (record.Outcome == "complete" || record.Outcome == "unchecked") && (record.SHA256 == input.SHA256 || input.Request.Purpose == "migrate" && record.Purpose == "migrate" && record.Label == input.Request.Label) {
			preview.Repeated = true
		}
	}
	raw, _ := json.Marshal(struct {
		Entry                          ManagedResource
		Account, Token, Purpose, Label string
		Preview                        D1MutationPreview
	}{entry, file.AccountID, tokenFingerprint(credential), input.Request.Purpose, input.Request.Label, preview})
	preview.Fingerprint = kvHash(raw)
	return preview, access, nil
}

func (m *Manager) PreviewD1Mutation(ctx context.Context, id, entryID string, input D1MutationInput) (D1MutationPreview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	preview, _, err := m.previewD1Locked(ctx, id, entryID, input)
	return preview, err
}

func (m *Manager) beginD1Mutation(ctx context.Context, id, entryID string, input D1MutationInput, run *tasks.Run) (d1ContentAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var access d1ContentAccess
	err := m.Accounts.WithProfile(id, func() error {
		preview, current, err := m.previewD1Locked(ctx, id, entryID, input)
		access = current
		if err != nil {
			return err
		}
		r := input.Request
		if preview.Fingerprint != r.Fingerprint || !ValidFingerprint(r.Fingerprint) || !r.ConfirmImpact || r.ConfirmName != access.entry.Resource.Name || preview.Repeated && !r.ConfirmRepeat {
			return ErrD1MutationChanged
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.Phase("executing_d1_sql", false); err != nil {
			return err
		}
		file, index, err := m.managedResource(id, entryID, r.Revision)
		if err != nil {
			return err
		}
		entry := &file.Resources[index]
		entry.D1 = &D1MutationIntent{D1Execution: D1Execution{TaskID: run.ID(), Purpose: r.Purpose, Label: r.Label, SHA256: input.SHA256, Bytes: len(input.Data), CreatedAt: time.Now().UTC()}, Stage: "starting"}
		entry.Revision++
		file.Schema = max(file.Schema, 4)
		return m.saveResourceFile(file)
	})
	return access, err
}

// All transitions persist before the next remote action. The SQL itself is never written locally.
func (m *Manager) transitionD1(access d1ContentAccess, taskID, stage, bookmark, outcome string, stats cloudflareapi.D1ImportResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(access.profileID, func() error {
		file, err := m.resourceCreates(access.profileID)
		if err != nil {
			return err
		}
		if file.AccountID != access.accountID {
			return ErrRevision
		}
		for i := range file.Resources {
			entry := &file.Resources[i]
			if entry.ID != access.entry.ID {
				continue
			}
			if entry.Resource != access.entry.Resource || entry.Provider != access.entry.Provider || entry.D1 == nil || entry.D1.TaskID != taskID {
				return ErrRevision
			}
			if stage == "ingesting" {
				_, current, _, _, err := m.resolveFor(access.profileID, entry.Provider)
				if err != nil || tokenFingerprint(current) != tokenFingerprint(access.credential) {
					return errors.Join(err, ErrRevision)
				}
			}
			if outcome != "" {
				record := entry.D1.D1Execution
				record.Outcome, record.FinishedAt = outcome, time.Now().UTC()
				record.Queries, record.RowsRead, record.RowsWritten = stats.Queries, stats.Meta.RowsRead, stats.Meta.RowsWritten
				entry.D1History = append([]D1Execution{record}, entry.D1History...)
				if len(entry.D1History) > 10 {
					entry.D1History = entry.D1History[:10]
				}
				entry.D1 = nil
			} else {
				if entry.D1.Stage == stage && entry.D1.Bookmark == bookmark {
					return nil
				}
				entry.D1.Stage, entry.D1.Bookmark = stage, bookmark
			}
			entry.Revision++
			return m.saveResourceFile(file)
		}
		return ErrRevision
	})
}

func d1MutationResult(entryID, taskID string) map[string]any {
	return map[string]any{"entryId": entryID, "operationId": taskID, "verifyRequired": true}
}

func (m *Manager) finishD1(access d1ContentAccess, taskID, outcome string, stats cloudflareapi.D1ImportResult, result map[string]any) error {
	if err := m.transitionD1(access, taskID, "", "", outcome, stats); err != nil {
		return err
	}
	result["verifyRequired"], result["d1Outcome"] = false, outcome
	result["queries"], result["rowsRead"], result["rowsWritten"] = stats.Queries, stats.Meta.RowsRead, stats.Meta.RowsWritten
	if outcome == "error" {
		return cloudflareapi.ErrD1Import
	}
	return nil
}

func (m *Manager) pollD1Mutation(ctx context.Context, access d1ContentAccess, taskID string, status cloudflareapi.D1ImportStatus, result map[string]any) error {
	for {
		if err := m.transitionD1(access, taskID, "polling", status.Bookmark, "", cloudflareapi.D1ImportResult{}); err != nil {
			return err
		}
		if status.Status == "complete" || status.Status == "error" {
			return m.finishD1(access, taskID, status.Status, status.Result, result)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(ctx.Err(), ErrD1MutationPending)
		case <-timer.C:
		}
		next, err := m.Client.D1Import(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, "poll", "", "", status.Bookmark)
		if err != nil {
			return errors.Join(err, ErrD1MutationPending)
		}
		status = next
	}
}

func (m *Manager) MutateD1(ctx context.Context, id, entryID string, input D1MutationInput, run *tasks.Run) (map[string]any, error) {
	access, err := m.beginD1Mutation(ctx, id, entryID, input, run)
	if err != nil {
		return nil, err
	}
	result := d1MutationResult(entryID, run.ID())
	if err := run.SnapshotResult(result); err != nil {
		return result, err
	}
	etag := cloudflareapi.D1ImportETag(input.Data)
	status, err := m.Client.D1Import(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, "init", etag, "", "")
	if err != nil {
		var apiErr *cloudflareapi.Error
		if errors.As(err, &apiErr) && !apiErr.InvalidResponse && (apiErr.Status == 401 || apiErr.Status == 403) {
			return result, errors.Join(err, m.finishD1(access, run.ID(), "not_started", cloudflareapi.D1ImportResult{}, result))
		}
		return result, errors.Join(err, ErrD1MutationPending)
	}
	if status.UploadURL != "" {
		if err := m.transitionD1(access, run.ID(), "uploading", "", "", cloudflareapi.D1ImportResult{}); err != nil {
			return result, err
		}
		if err := m.Client.UploadD1Import(ctx, status.UploadURL, input.Data); err != nil {
			return result, errors.Join(err, m.finishD1(access, run.ID(), "not_started", cloudflareapi.D1ImportResult{}, result))
		}
		if err := ctx.Err(); err != nil {
			return result, errors.Join(err, m.finishD1(access, run.ID(), "not_started", cloudflareapi.D1ImportResult{}, result))
		}
		if err := m.transitionD1(access, run.ID(), "ingesting", "", "", cloudflareapi.D1ImportResult{}); err != nil {
			return result, err
		}
		status, err = m.Client.D1Import(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, "ingest", etag, status.Filename, "")
		if err != nil {
			return result, errors.Join(err, ErrD1MutationPending)
		}
	}
	return result, m.pollD1Mutation(ctx, access, run.ID(), status, result)
}

type D1ResolutionRequest struct {
	Revision        int64  `json:"revision"`
	OperationID     string `json:"operationId"`
	ConfirmName     string `json:"confirmName"`
	AcceptUnchecked bool   `json:"acceptUnchecked"`
}

func (m *Manager) ResolveD1Mutation(ctx context.Context, id, entryID string, request D1ResolutionRequest) (map[string]any, error) {
	m.mu.Lock()
	file, index, err := m.managedResource(id, entryID, request.Revision)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	access := d1ContentAccess{profileID: id, accountID: file.AccountID, entry: file.Resources[index]}
	intent := access.entry.D1
	if intent == nil || intent.TaskID != request.OperationID || request.ConfirmName != access.entry.Resource.Name {
		return nil, ErrRevision
	}
	result := d1MutationResult(entryID, intent.TaskID)
	if intent.Stage == "uploading" {
		return result, m.finishD1(access, intent.TaskID, "not_started", cloudflareapi.D1ImportResult{}, result)
	}
	if request.AcceptUnchecked {
		return result, m.finishD1(access, intent.TaskID, "unchecked", cloudflareapi.D1ImportResult{}, result)
	}
	if intent.Bookmark == "" {
		return result, ErrD1MutationPending
	}
	access, err = m.d1ContentAccess(id, entryID, request.Revision)
	if err != nil {
		return result, err
	}
	remote, err := m.Client.ReadWorkerResource(ctx, access.credential.Token, access.accountID, "d1", access.entry.Resource.ID, "")
	if err != nil || !sameManagedIdentity(access.entry.Resource, remote) {
		return result, errors.Join(err, ErrD1MutationChanged)
	}
	status, err := m.Client.D1Import(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, "poll", "", "", intent.Bookmark)
	if err != nil {
		return result, errors.Join(err, ErrD1MutationPending)
	}
	return result, m.pollD1Mutation(ctx, access, intent.TaskID, status, result)
}
