package apps

import (
	"context"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type PagesHistorySnapshot struct {
	cloudflareapi.PagesDeploymentPage
	CheckedAt   time.Time `json:"checkedAt"`
	CacheMiss   bool      `json:"cacheMiss"`
	Stale       bool      `json:"stale"`
	projectID   string
	fingerprint string
}

type PagesLogsSnapshot struct {
	cloudflareapi.PagesDeploymentLogs
	Deployment   *cloudflareapi.PagesDeployment `json:"deployment,omitempty"`
	DeploymentID string                         `json:"deploymentId"`
	CheckedAt    time.Time                      `json:"checkedAt"`
	CacheMiss    bool                           `json:"cacheMiss"`
	Stale        bool                           `json:"stale"`
	projectID    string
	fingerprint  string
}

func (m *Manager) CachedPagesHistory(id, name, environment string, page int) (PagesHistorySnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) || !cloudflareapi.ValidPagesHistoryQuery(environment, page) {
		return PagesHistorySnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	if credential.Token == "" {
		return PagesHistorySnapshot{}, ErrTokenRequired
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	snapshot, ok := m.pagesHistory[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) || snapshot.Page != page || snapshot.Environment != environment || record != nil && record.Pages.ProjectID != snapshot.projectID {
		return PagesHistorySnapshot{PagesDeploymentPage: cloudflareapi.PagesDeploymentPage{Items: []cloudflareapi.PagesDeployment{}, Page: page, Environment: environment}, CacheMiss: true, Stale: true}, nil
	}
	snapshot.Stale = time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) CachedPagesLogs(id, name, deploymentID string) (PagesLogsSnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) || !cloudflareapi.ValidPagesID(deploymentID) {
		return PagesLogsSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	if credential.Token == "" {
		return PagesLogsSnapshot{}, ErrTokenRequired
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	snapshot, ok := m.pagesLogs[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) || snapshot.DeploymentID != deploymentID || record != nil && record.Pages.ProjectID != snapshot.projectID {
		return PagesLogsSnapshot{PagesDeploymentLogs: cloudflareapi.PagesDeploymentLogs{Data: []cloudflareapi.PagesLogLine{}}, DeploymentID: deploymentID, CacheMiss: true, Stale: true}, nil
	}
	snapshot.Stale = time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) pagesHistoryIdentity(id, name, accountID, projectID string, credential Credential) error {
	profile, current, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return err
	}
	if profile.AccountID != accountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return ErrRevision
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return err
	}
	if record != nil && record.Pages.ProjectID != projectID {
		return ErrPagesDrift
	}
	return nil
}

func (m *Manager) RefreshPagesHistory(ctx context.Context, id, name, environment string, page int) (PagesHistorySnapshot, error) {
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	items, err := m.Client.ListPagesDeployments(ctx, credential.Token, profile.AccountID, name, environment, page)
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesHistorySnapshot{}, err
	}
	if current.ID != project.ID {
		return PagesHistorySnapshot{}, ErrPagesDrift
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.pagesHistoryIdentity(id, name, profile.AccountID, project.ID, credential); err != nil {
		return PagesHistorySnapshot{}, err
	}
	snapshot := PagesHistorySnapshot{PagesDeploymentPage: items, CheckedAt: time.Now().UTC(), projectID: project.ID, fingerprint: tokenFingerprint(credential)}
	if m.pagesHistory == nil {
		m.pagesHistory = map[string]PagesHistorySnapshot{}
	}
	m.pagesHistory[id+":"+name] = snapshot
	return snapshot, nil
}

func (m *Manager) RefreshPagesLogs(ctx context.Context, id, name, deploymentID string) (PagesLogsSnapshot, error) {
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	deployment, err := m.Client.ReadPagesDeployment(ctx, credential.Token, profile.AccountID, name, deploymentID)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	logs, err := m.Client.ReadPagesDeploymentLogs(ctx, credential.Token, profile.AccountID, name, deploymentID)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	logs = cloudflareapi.SanitizePagesLogs(project, credential.Token, logs)
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesLogsSnapshot{}, err
	}
	if current.ID != project.ID {
		return PagesLogsSnapshot{}, ErrPagesDrift
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.pagesHistoryIdentity(id, name, profile.AccountID, project.ID, credential); err != nil {
		return PagesLogsSnapshot{}, err
	}
	snapshot := PagesLogsSnapshot{PagesDeploymentLogs: logs, Deployment: &deployment, DeploymentID: deploymentID, CheckedAt: time.Now().UTC(), projectID: project.ID, fingerprint: tokenFingerprint(credential)}
	if m.pagesLogs == nil {
		m.pagesLogs = map[string]PagesLogsSnapshot{}
	}
	m.pagesLogs[id+":"+name] = snapshot
	return snapshot, nil
}
