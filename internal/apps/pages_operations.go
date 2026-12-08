package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type PagesOperationRequest struct {
	ConfirmName        string `json:"confirmName"`
	Revision           int64  `json:"revision"`
	Fingerprint        string `json:"fingerprint"`
	Action             string `json:"action"`
	Branch             string `json:"branch"`
	Environment        string `json:"environment"`
	TargetDeploymentID string `json:"targetDeploymentId,omitempty"`
	CommitHash         string `json:"commitHash,omitempty"`
}

func validPagesOperationIntent(intent *PagesIntent) bool {
	return cloudflareapi.ValidPagesOperation(intent.Action) && cloudflareapi.ValidPagesID(intent.ProjectID) && cloudflareapi.ValidPagesBranch(intent.Branch) && (intent.Environment == "production" || intent.Environment == "preview") && (intent.Branch == intent.ProductionBranch) == (intent.Environment == "production") && intent.Marker == "" && intent.ArtifactSHA256 == "" && len(intent.CommitHash) <= 128 && (intent.Action == "trigger" && intent.TargetDeploymentID == "" && intent.CommitHash == "" || intent.Action != "trigger" && cloudflareapi.ValidPagesID(intent.TargetDeploymentID)) && (intent.DeploymentID == "" || cloudflareapi.ValidPagesID(intent.DeploymentID)) && (!intent.Accepted || intent.Submitted && intent.DeploymentID != "") && (intent.Action != "rollback" || intent.Environment == "production" && intent.DeploymentID == intent.TargetDeploymentID)
}

func ValidPagesOperationRequest(name string, request PagesOperationRequest) bool {
	return request.ConfirmName == name && request.Revision > 0 && ValidFingerprint(request.Fingerprint) && cloudflareapi.ValidPagesOperation(request.Action) && cloudflareapi.ValidPagesBranch(request.Branch) && (request.Environment == "production" || request.Environment == "preview") && len(request.CommitHash) <= 128 && (request.Action == "trigger" && request.TargetDeploymentID == "" && request.CommitHash == "" || request.Action != "trigger" && cloudflareapi.ValidPagesID(request.TargetDeploymentID))
}

func pagesOperationMatches(intent *PagesIntent, deployment cloudflareapi.PagesDeployment) bool {
	return deployment.Environment == intent.Environment && deployment.Trigger.Metadata.Branch == intent.Branch && (intent.Action == "trigger" || deployment.Trigger.Metadata.CommitHash == intent.CommitHash)
}

func checkPagesOperationTarget(request PagesOperationRequest, project cloudflareapi.PagesProject, deployment cloudflareapi.PagesDeployment) error {
	if deployment.ID != request.TargetDeploymentID || deployment.Environment != request.Environment || deployment.Trigger.Metadata.Branch != request.Branch || deployment.Trigger.Metadata.CommitHash != request.CommitHash || !cloudflareapi.PagesDeploymentTerminal(deployment) {
		return ErrPagesDrift
	}
	if request.Action == "rollback" && (deployment.Environment != "production" || deployment.LatestStage.Name != "deploy" || deployment.LatestStage.Status != "success" || project.Deployment == nil || project.Deployment.ID == deployment.ID) {
		return ErrInput
	}
	return nil
}

func (m *Manager) OperatePages(ctx context.Context, id, name string, request PagesOperationRequest, run *tasks.Run) (Record, error) {
	if !ValidPagesOperationRequest(name, request) {
		return Record{}, ErrInput
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return Record{}, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return Record{}, err
	}
	if record == nil || record.Revision != request.Revision {
		return Record{}, ErrRevision
	}
	if record.PagesDeleteIntent != nil {
		return Record{}, ErrPagesDeletePending
	}
	if record.PagesConfigIntent != nil {
		return Record{}, ErrPagesConfigPending
	}
	if record.PagesDomainIntent != nil {
		return Record{}, ErrPagesDomainPending
	}
	if record.Status != "ready" && record.Status != "failed" {
		return Record{}, ErrPagesPending
	}
	if err := run.Phase("checking_pages_operation", true); err != nil {
		return Record{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return Record{}, err
	}
	if project.ID != record.Pages.ProjectID || project.Fingerprint != request.Fingerprint || (request.Branch == project.ProductionBranch) != (request.Environment == "production") {
		return Record{}, ErrPagesDrift
	}
	if request.Action != "rollback" && project.Source != "github" && project.Source != "gitlab" {
		return Record{}, cloudflareapi.ErrPagesInput
	}
	readTarget := func() error {
		if request.Action == "trigger" {
			return nil
		}
		deployment, err := m.Client.ReadPagesDeployment(ctx, credential.Token, profile.AccountID, name, request.TargetDeploymentID)
		if err != nil {
			return err
		}
		return checkPagesOperationTarget(request, project, deployment)
	}
	if err := readTarget(); err != nil {
		return Record{}, err
	}
	record.Schema = max(record.Schema, 15)
	record.Pages = &PagesIntent{Kind: "operation", Action: request.Action, TargetDeploymentID: request.TargetDeploymentID, CommitHash: request.CommitHash, ProjectID: project.ID, ProductionBranch: project.ProductionBranch, Branch: request.Branch, Environment: request.Environment, StartedAt: time.Now().UTC()}
	if request.Action == "rollback" {
		record.Pages.DeploymentID = request.TargetDeploymentID
	}
	record.Status, record.TaskID, record.Fingerprint = "deploying", run.ID(), project.Fingerprint
	if err := m.savePages(record, credential, false); err != nil {
		return Record{}, err
	}
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err == nil && (current.ID != project.ID || current.Fingerprint != project.Fingerprint) {
		err = ErrPagesDrift
	}
	if err == nil {
		err = readTarget()
	}
	if err == nil {
		err = run.Phase("submitting_pages_operation", false)
	}
	if err != nil {
		record.Status = "failed"
		return *record, errors.Join(err, m.savePages(record, credential, false))
	}
	record.Pages.Submitted = true
	if err := m.savePages(record, credential, false); err != nil {
		return *record, err
	}
	deployment, err := m.Client.OperatePagesDeployment(ctx, credential.Token, profile.AccountID, name, request.Action, request.TargetDeploymentID, request.Branch)
	if err == nil && !pagesOperationMatches(record.Pages, deployment) {
		err = ErrPagesDrift
	}
	if isDefiniteWorkerRejection(err) {
		record.Status = "failed"
		return *record, errors.Join(err, m.savePages(record, credential, false))
	}
	if err == nil {
		record.Pages.DeploymentID, record.Pages.Accepted = deployment.ID, true
		err = m.savePages(record, credential, false)
	}
	if err != nil && request.Action != "rollback" {
		return *record, m.pagesUnknown(record, credential, err)
	}
	_ = run.Phase("verifying_pages_operation", false)
	snapshot, verifyErr := m.RefreshPages(ctx, id, name)
	if snapshot.Record != nil {
		*record = *snapshot.Record
	}
	if verifyErr != nil || request.Action == "rollback" && record.Status != "ready" {
		return *record, m.pagesUnknown(record, credential, errors.Join(err, verifyErr, ErrPagesPending))
	}
	if record.Status == "failed" {
		return *record, cloudflareapi.ErrPagesFailed
	}
	// Git builds can take minutes. A confirmed ID is tracked by subsequent read-only refreshes.
	return *record, nil
}

func (m *Manager) refreshPagesOperation(ctx context.Context, id, name string, project cloudflareapi.PagesProject, record *Record, credential Credential) (*cloudflareapi.PagesDeployment, error) {
	intent := record.Pages
	if intent.ProjectID != project.ID || intent.ProductionBranch != project.ProductionBranch || intent.Action != "rollback" && project.Source != "github" && project.Source != "gitlab" {
		return nil, ErrPagesDrift
	}
	pending := record.Status == "unknown" || record.Status == "deploying"
	if !intent.Submitted && pending {
		record.Status, record.TaskID = "failed", ""
		return nil, m.savePages(record, credential, false)
	}
	if intent.DeploymentID == "" {
		return nil, nil
	}
	deployment, err := m.Client.ReadPagesDeployment(ctx, credential.Token, record.AccountID, name, intent.DeploymentID)
	if err != nil {
		return nil, err
	}
	if !pagesOperationMatches(intent, deployment) {
		return nil, ErrPagesDrift
	}
	if !pending {
		return &deployment, nil
	}
	if intent.Action == "rollback" {
		if deployment.LatestStage.Name != "deploy" || deployment.LatestStage.Status != "success" || project.Deployment == nil || project.Deployment.ID != deployment.ID {
			return &deployment, nil
		}
	}
	status := "deploying"
	if cloudflareapi.PagesDeploymentTerminal(deployment) {
		status = "failed"
		if deployment.LatestStage.Name == "deploy" && deployment.LatestStage.Status == "success" {
			status = "ready"
			if deployment.Environment == "production" && (project.Deployment == nil || project.Deployment.ID != deployment.ID) {
				status = "deploying"
			}
		}
	}
	if record.Status != status || !intent.Accepted {
		record.Status, intent.Accepted = status, true
		if status == "ready" || status == "failed" {
			record.TaskID, record.Fingerprint = "", project.Fingerprint
		}
		if err := m.savePages(record, credential, false); err != nil {
			return nil, err
		}
	}
	return &deployment, nil
}
