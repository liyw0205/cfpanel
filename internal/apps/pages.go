package apps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var (
	ErrPagesDrift   = errors.New("Pages 项目配置已经变化，请刷新后重新确认")
	ErrPagesPending = errors.New("此 Pages 操作仍待核验，请刷新详情或明确接受当前远端状态，不要重复提交")
	ErrPagesExists  = errors.New("此账号已存在同名 Pages 项目，请打开现有项目")
)

type PagesIntent struct {
	Kind                    string    `json:"kind"`
	Action                  string    `json:"action,omitempty"`
	TargetDeploymentID      string    `json:"targetDeploymentId,omitempty"`
	CommitHash              string    `json:"commitHash,omitempty"`
	ProjectID               string    `json:"projectId,omitempty"`
	ProductionBranch        string    `json:"productionBranch"`
	Branch                  string    `json:"branch,omitempty"`
	Environment             string    `json:"environment,omitempty"`
	ArtifactSHA256          string    `json:"artifactSha256,omitempty"`
	UsesFunctions           *bool     `json:"usesFunctions,omitempty"`
	LegacyFunctionsEvidence bool      `json:"legacyFunctionsEvidence,omitempty"`
	Marker                  string    `json:"marker,omitempty"`
	DeploymentID            string    `json:"deploymentId,omitempty"`
	Submitted               bool      `json:"submitted,omitempty"`
	Accepted                bool      `json:"accepted,omitempty"`
	StartedAt               time.Time `json:"startedAt"`
}

func parsePagesRecord(file string, record Record) (Record, error) {
	if record.BuildSource != nil && (record.Schema < 17 || len(record.BuildSource.Receipt.Params.Services) > 0 && record.Schema < 18 || len(record.BuildSource.Receipt.Params.Resources) > 0 && record.Schema < 19 || len(record.BuildSource.Receipt.Params.Variables) > 0 && record.Schema < 20 || !validBuildSource(record.BuildSource, "pages")) {
		return Record{}, ErrRecord
	}
	if record.Rollback != nil || record.ConfigurationRestore != nil {
		return Record{}, ErrRecord
	}
	if (record.Schema < 8 || record.Schema > 20) || record.ProfileID != "legacy" && !cloudflareapi.ValidAccountID(record.ProfileID) || !cloudflareapi.ValidAccountID(record.AccountID) || !cloudflareapi.ValidPagesName(record.Name) || record.Ownership != "adopted" && record.Ownership != "created" || record.Status != "ready" && record.Status != "deploying" && record.Status != "unknown" && record.Status != "failed" || record.Revision < 1 || record.Revision >= 1<<52 || !ValidFingerprint(record.Fingerprint) || record.TaskID != "" && !taskIDPattern.MatchString(record.TaskID) || record.CreatedAt.IsZero() || record.UpdatedAt.IsZero() || RecordPath(record.ProfileID, "pages", record.Name) != file || record.Intent != nil || record.Update != nil || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil || record.CronIntent != nil {
		return Record{}, ErrRecord
	}
	intent := record.Pages
	if intent == nil || !cloudflareapi.ValidPagesBranch(intent.ProductionBranch) || intent.ProjectID != "" && !cloudflareapi.ValidPagesID(intent.ProjectID) || intent.StartedAt.IsZero() {
		return Record{}, ErrRecord
	}
	if (intent.Kind == "adopt" || intent.Accepted || record.Status == "ready") && !cloudflareapi.ValidPagesID(intent.ProjectID) {
		return Record{}, ErrRecord
	}
	if intent.Kind != "adopt" && intent.Kind != "create" && intent.Kind != "deploy" && intent.Kind != "operation" {
		return Record{}, ErrRecord
	}
	if intent.Kind == "operation" {
		if record.Schema < 15 || !validPagesOperationIntent(intent) {
			return Record{}, ErrRecord
		}
	} else if intent.Action != "" || intent.TargetDeploymentID != "" || intent.CommitHash != "" {
		return Record{}, ErrRecord
	}
	if record.Schema < 12 && intent.UsesFunctions != nil || intent.Kind != "deploy" && intent.UsesFunctions != nil || record.Schema >= 12 && intent.Kind == "deploy" && intent.UsesFunctions == nil && !intent.LegacyFunctionsEvidence || intent.LegacyFunctionsEvidence && (record.Schema < 13 || intent.Kind != "deploy" || intent.UsesFunctions != nil) {
		return Record{}, ErrRecord
	}
	if intent.Kind == "deploy" {
		if !cloudflareapi.ValidPagesID(intent.ProjectID) || !cloudflareapi.ValidPagesBranch(intent.Branch) || intent.Environment != "production" && intent.Environment != "preview" || (intent.Branch == intent.ProductionBranch) != (intent.Environment == "production") || !ValidFingerprint(intent.ArtifactSHA256) || !strings.HasPrefix(intent.Marker, "CFPanel ") || len(intent.Marker) != len("CFPanel ")+24 || !taskIDPattern.MatchString(strings.TrimPrefix(intent.Marker, "CFPanel ")) || intent.DeploymentID != "" && !cloudflareapi.ValidPagesID(intent.DeploymentID) || intent.Accepted && (!intent.Submitted || intent.DeploymentID == "") {
			return Record{}, ErrRecord
		}
	} else if intent.Kind != "operation" && (intent.Branch != "" || intent.Environment != "" || intent.Marker != "" || intent.DeploymentID != "" || intent.ArtifactSHA256 != "") {
		return Record{}, ErrRecord
	}
	if record.PagesDomainIntent != nil && (record.Schema < 9 || record.Status != "ready" && record.Status != "failed" || !validPagesDomainIntent(record.PagesDomainIntent) || record.PagesDomainIntent.ProjectID != intent.ProjectID) {
		return Record{}, ErrRecord
	}
	if record.PagesDomainIntent != nil && record.PagesDomainIntent.DNS != nil && record.Schema < 16 {
		return Record{}, ErrRecord
	}
	if record.PagesConfigIntent != nil && (record.Schema < 10 || record.PagesConfigIntent.ResourceWrite && record.Schema < 11 || record.PagesConfigIntent.BuildWrite && record.Schema < 14 || record.PagesConfigIntent.ServiceWrite && record.Schema < 18 || record.PagesDomainIntent != nil || record.Status != "ready" && record.Status != "failed" || !validPagesConfigIntent(record.PagesConfigIntent) || record.PagesConfigIntent.ProjectID != intent.ProjectID) {
		return Record{}, ErrRecord
	}
	if record.PagesDeleteIntent != nil && (record.Schema < 13 || record.PagesDomainIntent != nil || record.PagesConfigIntent != nil || record.Status != "ready" && record.Status != "failed" || !validPagesDeleteIntent(record.PagesDeleteIntent) || record.PagesDeleteIntent.ProjectID != intent.ProjectID) {
		return Record{}, ErrRecord
	}
	return record, nil
}

func (m *Manager) pagesRecord(id, name string) (*Record, error) {
	file := RecordPath(id, "pages", name)
	data, err := m.Store.Read(file, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrRecord
	}
	record, err := ParseRecord(file, data)
	if err != nil {
		return nil, err
	}
	profile, ok := m.Accounts.Profile(id)
	if !ok || profile.AccountID != record.AccountID {
		return nil, ErrRecord
	}
	return &record, nil
}

type PagesSnapshot struct {
	Project     *cloudflareapi.PagesProject    `json:"project,omitempty"`
	Record      *Record                        `json:"record,omitempty"`
	Deployment  *cloudflareapi.PagesDeployment `json:"deployment,omitempty"`
	CheckedAt   time.Time                      `json:"checkedAt"`
	CacheMiss   bool                           `json:"cacheMiss"`
	Stale       bool                           `json:"stale"`
	fingerprint string
}

func (m *Manager) CachedPages(id, name string) (PagesSnapshot, error) {
	if !cloudflareapi.ValidPagesName(name) {
		return PagesSnapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesSnapshot{}, err
	}
	if credential.Token == "" || profile.AccountID == "" {
		return PagesSnapshot{}, ErrTokenRequired
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesSnapshot{}, err
	}
	snapshot, ok := m.pages[id+":"+name]
	if !ok || snapshot.fingerprint != tokenFingerprint(credential) {
		return PagesSnapshot{Record: record, CacheMiss: true, Stale: true}, nil
	}
	snapshot.Record, snapshot.Stale = record, time.Since(snapshot.CheckedAt) > time.Minute
	return snapshot, nil
}

func (m *Manager) savePages(record *Record, credential Credential, first bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(record.ProfileID, func() error {
		profile, current, _, _, err := m.resolveFor(record.ProfileID, "pages")
		if err != nil {
			return err
		}
		if profile.AccountID != record.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		previous, err := m.pagesRecord(record.ProfileID, record.Name)
		if err != nil {
			return err
		}
		if first && previous != nil || !first && (previous == nil || previous.Revision != record.Revision) {
			return ErrRevision
		}
		if err := m.prepareBuildRecord(record); err != nil {
			return err
		}
		if m.BeforePagesWrite != nil {
			if err := m.BeforePagesWrite(); err != nil {
				return err
			}
		}
		if record.Schema >= 9 && m.BeforePagesDomainWrite != nil {
			if err := m.BeforePagesDomainWrite(); err != nil {
				return err
			}
		}
		if record.Schema >= 10 && m.BeforePagesConfigWrite != nil {
			if err := m.BeforePagesConfigWrite(); err != nil {
				return err
			}
		}
		if record.Schema >= 11 && m.BeforePagesResources != nil {
			if err := m.BeforePagesResources(); err != nil {
				return err
			}
		}
		if record.Schema >= 12 && m.BeforePagesFunctions != nil {
			if err := m.BeforePagesFunctions(); err != nil {
				return err
			}
		}
		if record.Schema >= 13 && m.BeforePagesDelete != nil {
			if err := m.BeforePagesDelete(); err != nil {
				return err
			}
		}
		if record.Schema >= 14 && m.BeforePagesBuild != nil {
			if err := m.BeforePagesBuild(); err != nil {
				return err
			}
		}
		if record.Schema >= 15 && m.BeforePagesOperation != nil {
			if err := m.BeforePagesOperation(); err != nil {
				return err
			}
		}
		if record.Schema >= 16 && m.BeforePagesDomainDNS != nil {
			if err := m.BeforePagesDomainDNS(); err != nil {
				return err
			}
		}
		if record.Schema >= 18 && m.BeforePagesServices != nil {
			if err := m.BeforePagesServices(); err != nil {
				return err
			}
		}
		next := *record
		if record.Schema >= 20 && m.BeforeVariables != nil {
			if err := m.BeforeVariables(); err != nil {
				return err
			}
		}
		if !first {
			next.Revision++
		}
		next.UpdatedAt = time.Now().UTC()
		data, err := json.Marshal(next)
		if err != nil {
			return ErrRecord
		}
		if _, err := ParseRecord(RecordPath(next.ProfileID, "pages", next.Name), data); err != nil {
			return err
		}
		if err := m.Store.WriteJSON(RecordPath(next.ProfileID, "pages", next.Name), next); err != nil {
			return ErrRecord
		}
		*record = next
		delete(m.cache, record.ProfileID+":pages")
		delete(m.pages, record.ProfileID+":"+record.Name)
		delete(m.pagesDomains, record.ProfileID+":"+record.Name)
		delete(m.pagesDeletions, record.ProfileID+":"+record.Name)
		delete(m.pagesHistory, record.ProfileID+":"+record.Name)
		delete(m.pagesLogs, record.ProfileID+":"+record.Name)
		return nil
	})
}

func (m *Manager) pagesUnknown(record *Record, credential Credential, cause error) error {
	record.Status = "unknown"
	if err := m.savePages(record, credential, false); err != nil {
		cause = errors.Join(cause, err)
	}
	return tasks.Partial(cause, map[string]any{"profileId": record.ProfileID, "name": record.Name, "status": "unknown", "verifyRequired": true, "deploymentId": record.Pages.DeploymentID})
}

func (m *Manager) CreatePages(ctx context.Context, id, name, branch string, run *tasks.Run) (Record, error) {
	if !cloudflareapi.ValidPagesName(name) || !cloudflareapi.ValidPagesBranch(branch) {
		return Record{}, ErrInput
	}
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return Record{}, err
	}
	items, err := m.Client.ListApplications(ctx, credential.Token, profile.AccountID, "pages")
	if err != nil {
		return Record{}, err
	}
	for _, item := range items {
		if item.Name == name {
			return Record{}, ErrPagesExists
		}
	}
	previous, err := m.pagesRecord(id, name)
	if err != nil {
		return Record{}, err
	}
	if previous != nil && previous.PagesDeleteIntent != nil {
		return Record{}, ErrPagesDeletePending
	}
	if previous != nil && previous.PagesDomainIntent != nil {
		return Record{}, ErrPagesDomainPending
	}
	if previous != nil && previous.PagesConfigIntent != nil {
		return Record{}, ErrPagesConfigPending
	}
	if previous != nil && previous.Status != "failed" {
		return Record{}, ErrPagesPending
	}
	now := time.Now().UTC()
	record := Record{Schema: 8, ProfileID: id, AccountID: profile.AccountID, Provider: "pages", Name: name, Ownership: "created", Status: "deploying", TaskID: run.ID(), Revision: 1, Fingerprint: strings.Repeat("0", 64), Pages: &PagesIntent{Kind: "create", ProductionBranch: branch, Submitted: true, StartedAt: now}, CreatedAt: now, UpdatedAt: now}
	if previous != nil {
		record.Revision, record.CreatedAt = previous.Revision, previous.CreatedAt
		record.Schema = max(record.Schema, previous.Schema)
	}
	if err := run.Phase("creating_pages_project", false); err != nil {
		return Record{}, err
	}
	if err := m.savePages(&record, credential, previous == nil); err != nil {
		return Record{}, err
	}
	projectID, err := m.Client.CreatePagesProject(ctx, credential.Token, profile.AccountID, name, branch)
	if err != nil {
		if isDefiniteWorkerRejection(err) {
			record.Status = "failed"
			return record, errors.Join(err, m.savePages(&record, credential, false))
		}
		return record, m.pagesUnknown(&record, credential, err)
	}
	record.Pages.ProjectID, record.Pages.Accepted = projectID, true
	if err := m.savePages(&record, credential, false); err != nil {
		return record, m.pagesUnknown(&record, credential, err)
	}
	if err := run.Phase("verifying_pages_project", false); err != nil {
		return record, m.pagesUnknown(&record, credential, err)
	}
	snapshot, err := m.RefreshPages(ctx, id, name)
	if err != nil {
		return record, m.pagesUnknown(&record, credential, err)
	}
	if snapshot.Record == nil || snapshot.Record.Status != "ready" {
		return record, m.pagesUnknown(&record, credential, ErrPagesDrift)
	}
	return *snapshot.Record, nil
}

func (m *Manager) AdoptPages(ctx context.Context, id, name, fingerprint string, acknowledge bool, revision int64) (Record, error) {
	if !ValidFingerprint(fingerprint) {
		return Record{}, ErrInput
	}
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return Record{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return Record{}, err
	}
	if project.Fingerprint != fingerprint {
		return Record{}, ErrPagesDrift
	}
	previous, err := m.pagesRecord(id, name)
	if err != nil {
		return Record{}, err
	}
	if previous != nil && (previous.Revision != revision || !acknowledge) {
		return Record{}, ErrPagesPending
	}
	if previous != nil && previous.PagesDeleteIntent != nil {
		return Record{}, ErrPagesDeletePending
	}
	if previous != nil && previous.PagesDomainIntent != nil {
		return Record{}, ErrPagesDomainPending
	}
	if previous != nil && previous.PagesConfigIntent != nil {
		return Record{}, ErrPagesConfigPending
	}
	now := time.Now().UTC()
	record := Record{Schema: 8, ProfileID: id, AccountID: profile.AccountID, Provider: "pages", Name: name, Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: fingerprint, Pages: &PagesIntent{Kind: "adopt", ProjectID: project.ID, ProductionBranch: project.ProductionBranch, StartedAt: now}, CreatedAt: now, UpdatedAt: now}
	if previous != nil {
		record.Revision, record.CreatedAt, record.Ownership = previous.Revision, previous.CreatedAt, previous.Ownership
		record.Schema = max(record.Schema, previous.Schema)
		record.BuildSource = previous.BuildSource
	}
	err = m.savePages(&record, credential, previous == nil)
	return record, err
}

func matchesPagesDeployment(intent *PagesIntent, deployment cloudflareapi.PagesDeployment) bool {
	return deployment.Trigger.Metadata.CommitMessage == intent.Marker && deployment.Trigger.Metadata.CommitHash == intent.ArtifactSHA256[:40] && deployment.Trigger.Metadata.Branch == intent.Branch && deployment.Environment == intent.Environment
}

func (m *Manager) RefreshPages(ctx context.Context, id, name string) (PagesSnapshot, error) {
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return PagesSnapshot{}, err
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return PagesSnapshot{}, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return PagesSnapshot{}, err
	}
	var deployment *cloudflareapi.PagesDeployment
	if record != nil && record.PagesDeleteIntent == nil {
		if intent := record.PagesConfigIntent; intent != nil {
			if intent.ProjectID != project.ID {
				return PagesSnapshot{}, ErrPagesDrift
			}
			if (!intent.SecretWrite || intent.Accepted) && intent.Fingerprint == cloudflareapi.PagesConfigFingerprint(project, intent.ResourceWrite, intent.BuildWrite, intent.ServiceWrite) {
				record.PagesConfigIntent, record.Fingerprint = nil, project.Fingerprint
				if err := m.savePages(record, credential, false); err != nil {
					return PagesSnapshot{}, err
				}
			}
		}
		intent := record.Pages
		pending := record.Status == "unknown" || record.Status == "deploying"
		if intent.Kind == "operation" {
			deployment, err = m.refreshPagesOperation(ctx, id, name, project, record, credential)
			if err != nil {
				return PagesSnapshot{}, err
			}
		} else if intent.Kind == "create" && pending && intent.Accepted && intent.ProjectID == project.ID && intent.ProductionBranch == project.ProductionBranch && project.Source == "direct_upload" {
			record.Status, record.TaskID, record.Fingerprint = "ready", "", project.Fingerprint
			if err := m.savePages(record, credential, false); err != nil {
				return PagesSnapshot{}, err
			}
		} else if intent.Kind == "deploy" && intent.ProjectID == project.ID {
			if intent.DeploymentID == "" && pending && intent.Submitted {
				found, err := m.Client.FindPagesDeployment(ctx, credential.Token, profile.AccountID, name, intent.Marker, intent.StartedAt)
				if err != nil {
					return PagesSnapshot{}, err
				}
				if found != nil && matchesPagesDeployment(intent, *found) {
					intent.DeploymentID = found.ID
				}
			}
			if intent.DeploymentID != "" {
				result, err := m.Client.ReadPagesDeployment(ctx, credential.Token, profile.AccountID, name, intent.DeploymentID)
				if err != nil {
					return PagesSnapshot{}, err
				}
				if !matchesPagesDeployment(intent, result) {
					return PagesSnapshot{}, ErrPagesDrift
				}
				deployment = &result
				// Failed builds may omit this flag. Only a successful deployment must prove the payload kind.
				if result.LatestStage.Name == "deploy" && result.LatestStage.Status == "success" && intent.UsesFunctions != nil && (result.UsesFunctions == nil || *result.UsesFunctions != *intent.UsesFunctions) {
					if pending && !intent.Accepted {
						intent.Accepted = true
						if err := m.savePages(record, credential, false); err != nil {
							return PagesSnapshot{}, err
						}
					}
					return PagesSnapshot{}, ErrPagesPending
				}
				if pending {
					intent.Accepted = true
					if cloudflareapi.PagesDeploymentTerminal(result) {
						if result.LatestStage.Name == "deploy" && result.LatestStage.Status == "success" {
							record.Status = "ready"
						} else {
							record.Status = "failed"
						}
						record.TaskID, record.Fingerprint = "", project.Fingerprint
					}
					if err := m.savePages(record, credential, false); err != nil {
						return PagesSnapshot{}, err
					}
				}
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentProfile, current, _, _, err := m.resolveFor(id, "pages")
	if err != nil {
		return PagesSnapshot{}, err
	}
	if currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != tokenFingerprint(credential) {
		return PagesSnapshot{}, ErrRevision
	}
	record, err = m.pagesRecord(id, name)
	if err != nil {
		return PagesSnapshot{}, err
	}
	snapshot := PagesSnapshot{Project: &project, Record: record, Deployment: deployment, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	if m.pages == nil {
		m.pages = map[string]PagesSnapshot{}
	}
	m.pages[id+":"+name] = snapshot
	return snapshot, nil
}

func (m *Manager) DeployPages(ctx context.Context, id, name, branch, environment, fingerprint string, revision int64, artifact cloudflareapi.PagesArtifact, run *tasks.Run, buildIDs ...string) (Record, error) {
	if !cloudflareapi.ValidPagesBranch(branch) || environment != "production" && environment != "preview" || !ValidFingerprint(fingerprint) || cloudflareapi.ValidatePagesArtifact(artifact) != nil {
		return Record{}, cloudflareapi.ErrPagesArtifact
	}
	buildID, err := oneBuildID(buildIDs)
	if err != nil {
		return Record{}, err
	}
	taskID := ""
	if run != nil {
		taskID = run.ID()
	}
	built, err := m.buildSource(buildID, "pages", cloudflareapi.PagesArtifactHash(artifact), environment, branch, taskID)
	if err != nil {
		return Record{}, err
	}
	profile, credential, err := m.pagesCredential(id)
	if err != nil {
		return Record{}, err
	}
	record, err := m.pagesRecord(id, name)
	if err != nil {
		return Record{}, err
	}
	if record == nil || record.Revision != revision {
		return Record{}, ErrRevision
	}
	if record.PagesDeleteIntent != nil {
		return Record{}, ErrPagesDeletePending
	}
	if record.PagesDomainIntent != nil {
		return Record{}, ErrPagesDomainPending
	}
	if record.PagesConfigIntent != nil {
		return Record{}, ErrPagesConfigPending
	}
	if record.Status != "ready" && record.Status != "failed" {
		return Record{}, ErrPagesPending
	}
	project, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil {
		return Record{}, err
	}
	if project.Source != "direct_upload" {
		return Record{}, cloudflareapi.ErrPagesSource
	}
	bundle, _ := cloudflareapi.PagesWorkerBundle(artifact)
	usesFunctions := bundle.MainModule != ""
	if !usesFunctions && (!project.FunctionsKnown || project.HasFunctions) {
		return Record{}, cloudflareapi.ErrPagesFunctions
	}
	if project.Fingerprint != fingerprint || record.Pages.ProjectID != project.ID || (branch == project.ProductionBranch) != (environment == "production") {
		return Record{}, ErrPagesDrift
	}
	now := time.Now().UTC()
	record.Schema = max(record.Schema, 12)
	if built != nil {
		record.BuildSource, record.Schema = built, max(record.Schema, 17)
	}
	record.Pages = &PagesIntent{Kind: "deploy", ProjectID: project.ID, ProductionBranch: project.ProductionBranch, Branch: branch, Environment: environment, ArtifactSHA256: cloudflareapi.PagesArtifactHash(artifact), UsesFunctions: &usesFunctions, Marker: "CFPanel " + run.ID(), StartedAt: now}
	record.Status, record.TaskID = "deploying", run.ID()
	if err := run.Phase("uploading_pages_assets", false); err != nil {
		return Record{}, err
	}
	if err := m.savePages(record, credential, false); err != nil {
		return Record{}, err
	}
	manifest, err := m.Client.UploadPagesAssets(ctx, credential.Token, profile.AccountID, name, artifact, func(done, total int) error { run.Progress(int64(done), int64(total)); return ctx.Err() })
	if err != nil {
		record.Status = "failed"
		return *record, errors.Join(err, m.savePages(record, credential, false))
	}
	// Recheck after the potentially slow asset upload. No config is rewritten by this path.
	current, err := m.Client.ReadPagesProject(ctx, credential.Token, profile.AccountID, name)
	if err != nil || current.Fingerprint != fingerprint {
		if err == nil {
			err = ErrPagesDrift
		}
		record.Status = "failed"
		return *record, errors.Join(err, m.savePages(record, credential, false))
	}
	if err := run.Phase("creating_pages_deployment", false); err != nil {
		return *record, err
	}
	record.Pages.Submitted = true
	if err := m.savePages(record, credential, false); err != nil {
		return *record, err
	}
	deployment, err := m.Client.CreatePagesDeployment(ctx, credential.Token, profile.AccountID, name, branch, record.Pages.Marker, record.Pages.ArtifactSHA256, manifest, artifact)
	if err != nil {
		if isDefiniteWorkerRejection(err) {
			record.Status = "failed"
			return *record, errors.Join(err, m.savePages(record, credential, false))
		}
		return *record, m.pagesUnknown(record, credential, err)
	}
	record.Pages.DeploymentID, record.Pages.Accepted = deployment.ID, true
	if err := m.savePages(record, credential, false); err != nil {
		return *record, m.pagesUnknown(record, credential, err)
	}
	if err := run.Phase("verifying_pages_deployment", false); err != nil {
		return *record, m.pagesUnknown(record, credential, err)
	}
	for attempt := 0; attempt < 20; attempt++ {
		snapshot, err := m.RefreshPages(ctx, id, name)
		if err != nil {
			return *record, m.pagesUnknown(record, credential, err)
		}
		if snapshot.Record == nil {
			return *record, ErrRecord
		}
		*record = *snapshot.Record
		if record.Status == "ready" {
			return *record, nil
		}
		if record.Status == "failed" {
			return *record, cloudflareapi.ErrPagesFailed
		}
		select {
		case <-ctx.Done():
			return *record, m.pagesUnknown(record, credential, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
	return *record, m.pagesUnknown(record, credential, ErrPagesPending)
}

func (m *Manager) ForgetPages(ctx context.Context, id, name string, revision int64) error {
	_, credential, err := m.pagesCredential(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		_, current, _, _, err := m.resolveFor(id, "pages")
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		record, err := m.pagesRecord(id, name)
		if err != nil {
			return err
		}
		if record == nil || record.Revision != revision {
			return ErrRevision
		}
		if record.PagesDeleteIntent != nil {
			return ErrPagesDeletePending
		}
		if record.PagesDomainIntent != nil {
			return ErrPagesDomainPending
		}
		if record.PagesConfigIntent != nil {
			return ErrPagesConfigPending
		}
		if record.Status != "ready" && record.Status != "failed" {
			return ErrPagesPending
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file := RecordPath(id, "pages", name)
		if err := m.Store.Remove(file); err != nil {
			return ErrRecord
		}
		_ = m.Store.Remove(path.Dir(file))
		delete(m.pages, id+":"+name)
		delete(m.pagesDomains, id+":"+name)
		delete(m.pagesDeletions, id+":"+name)
		delete(m.pagesHistory, id+":"+name)
		delete(m.pagesLogs, id+":"+name)
		delete(m.cache, id+":pages")
		return nil
	})
}
