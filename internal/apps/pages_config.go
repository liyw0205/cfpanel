package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var ErrPagesConfigPending = errors.New("Pages 环境配置仍待核验，请刷新配置或明确接受当前状态")

func (m *Manager) CachedPagesConfig(id, name string) (PagesSnapshot, error) {
	snapshot, err := m.CachedPages(id, name)
	if err == nil && snapshot.Project != nil {
		project := cloudflareapi.PagesConfigView(*snapshot.Project)
		snapshot.Project = &project
	}
	return snapshot, err
}

type PagesConfigIntent struct {
	ProjectID     string    `json:"projectId"`
	Environment   string    `json:"environment"`
	Fingerprint   string    `json:"fingerprint"`
	SecretWrite   bool      `json:"secretWrite"`
	ResourceWrite bool      `json:"resourceWrite,omitempty"`
	ServiceWrite  bool      `json:"serviceWrite,omitempty"`
	BuildWrite    bool      `json:"buildWrite,omitempty"`
	Accepted      bool      `json:"accepted"`
	TaskID        string    `json:"taskId"`
	StartedAt     time.Time `json:"startedAt"`
}

func validPagesConfigIntent(intent *PagesConfigIntent) bool {
	return cloudflareapi.ValidPagesID(intent.ProjectID) && (intent.Environment == "production" || intent.Environment == "preview") && (!intent.BuildWrite || intent.Environment == "production" && !intent.SecretWrite && !intent.ResourceWrite && !intent.ServiceWrite) && ValidFingerprint(intent.Fingerprint) && taskIDPattern.MatchString(intent.TaskID) && !intent.StartedAt.IsZero()
}

type PagesConfigRequest struct {
	ConfirmName string `json:"confirmName"`
	Revision    int64  `json:"revision"`
	Fingerprint string `json:"fingerprint"`
	cloudflareapi.PagesConfigChange
}

func (m *Manager) ChangePagesConfig(ctx context.Context, id, name string, request PagesConfigRequest, run *tasks.Run) (map[string]any, error) {
	result := map[string]any{"profileId": id, "name": name, "environment": request.Environment, "deploymentCreated": false}
	if request.ConfirmName != name || !ValidFingerprint(request.Fingerprint) || cloudflareapi.ValidatePagesConfig(request.PagesConfigChange) != nil {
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
	if record.PagesConfigIntent != nil {
		return result, ErrPagesConfigPending
	}
	if record.PagesDomainIntent != nil {
		return result, ErrPagesDomainPending
	}
	if record.Status != "ready" && record.Status != "failed" {
		return result, ErrPagesPending
	}
	if err := run.Phase("checking_pages_config", true); err != nil {
		return result, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return result, err
	}
	if project.ID != record.Pages.ProjectID || project.Fingerprint != request.Fingerprint {
		return result, ErrPagesDrift
	}
	plan, err := cloudflareapi.PlanPagesConfig(project, request.PagesConfigChange)
	if err != nil {
		return result, err
	}
	if len(plan.Resources) > 0 || len(plan.Services) > 0 {
		if err := run.Phase("checking_pages_resources", true); err != nil {
			return result, err
		}
		if err := m.Client.VerifyWorkerResources(ctx, credential.Token, profile.AccountID, plan.Resources); err != nil {
			return result, err
		}
		if len(plan.Services) > 0 {
			if err := run.Phase("checking_pages_services", true); err != nil {
				return result, err
			}
			if err := m.Client.VerifyWorkerServices(ctx, credential.Token, profile.AccountID, plan.Services); err != nil {
				return result, err
			}
		}
		current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
		if err != nil {
			return result, err
		}
		if current.ID != project.ID || current.Fingerprint != project.Fingerprint {
			return result, ErrPagesDrift
		}
	}
	record.Schema = max(record.Schema, 10)
	if plan.ResourceWrite {
		record.Schema = max(record.Schema, 11)
	}
	if plan.ServiceWrite {
		record.Schema = max(record.Schema, 18)
	}
	if plan.BuildWrite {
		if record.Schema < 12 && record.Pages.Kind == "deploy" {
			record.Pages.LegacyFunctionsEvidence = true
		}
		record.Schema = max(record.Schema, 14)
	}
	record.PagesConfigIntent = &PagesConfigIntent{ProjectID: project.ID, Environment: request.Environment, Fingerprint: plan.Fingerprint, SecretWrite: plan.SecretWrite, ResourceWrite: plan.ResourceWrite, ServiceWrite: plan.ServiceWrite, BuildWrite: plan.BuildWrite, TaskID: run.ID(), StartedAt: time.Now().UTC()}
	if err := run.Phase("writing_pages_config", false); err != nil {
		return result, err
	}
	if err := m.savePages(record, credential, false); err != nil {
		return result, err
	}
	if plan.BuildWrite {
		current, readErr := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
		if readErr != nil || current.ID != project.ID || current.Fingerprint != project.Fingerprint {
			record.PagesConfigIntent = nil
			if readErr == nil {
				readErr = ErrPagesDrift
			}
			return result, errors.Join(readErr, m.savePages(record, credential, false))
		}
	}
	writeErr := m.Client.ChangePagesConfig(ctx, credential.Token, profile.AccountID, name, project.ID, plan)
	if isDefiniteWorkerRejection(writeErr) {
		record.PagesConfigIntent = nil
		return result, errors.Join(writeErr, m.savePages(record, credential, false))
	}
	if writeErr == nil {
		record.PagesConfigIntent.Accepted = true
		if err := m.savePages(record, credential, false); err != nil {
			writeErr = err
		}
	}
	_ = run.Phase("verifying_pages_config", false)
	snapshot, verifyErr := m.RefreshPages(ctx, id, name)
	if verifyErr == nil && snapshot.Record != nil && snapshot.Record.PagesConfigIntent == nil {
		result["configSaved"], result["requiresDeployment"] = true, true
		result["buildSaved"] = plan.BuildWrite
		return result, nil
	}
	result["verifyRequired"] = true
	return result, tasks.Partial(errors.Join(writeErr, verifyErr, ErrPagesConfigPending), result)
}

func (m *Manager) AcknowledgePagesConfig(ctx context.Context, id, name, fingerprint string, revision int64) error {
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return err
	}
	if record == nil || record.Revision != revision || record.PagesConfigIntent == nil {
		return ErrRevision
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return err
	}
	if project.ID != record.PagesConfigIntent.ProjectID || project.Fingerprint != fingerprint {
		return ErrPagesDrift
	}
	record.PagesConfigIntent, record.Fingerprint = nil, project.Fingerprint
	return m.savePages(record, credential, false)
}
