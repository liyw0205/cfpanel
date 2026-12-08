package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesArtifactPreview(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Minute))
	data, ok := singleFileUpload(w, r, cloudflareapi.MaxPagesArtifactSize, "Pages ZIP")
	if !ok {
		return
	}
	artifact, err := cloudflareapi.ParsePagesArchive(data, r.URL.Query().Get("root"))
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, 200, artifact)
}

func pagesTaskResult(id string, record apps.Record, err error) (map[string]any, error) {
	var partial *tasks.PartialError
	if errors.As(err, &partial) {
		return partial.Result, err
	}
	result := map[string]any{"profileId": id, "name": record.Name, "status": record.Status, "revision": record.Revision}
	if record.Pages != nil {
		result["deploymentId"], result["environment"] = record.Pages.DeploymentID, record.Pages.Environment
		result["deploymentVerified"] = (record.Pages.Kind == "deploy" || record.Pages.Kind == "operation") && record.Status == "ready"
		if record.Pages.Kind == "operation" {
			result["action"], result["deploymentSubmitted"] = record.Pages.Action, record.Pages.Submitted && record.Pages.Accepted
		}
		if record.Pages.UsesFunctions != nil {
			result["usesFunctions"] = *record.Pages.UsesFunctions
		}
	}
	return result, err
}

func (s *Server) createPagesAPI(w http.ResponseWriter, r *http.Request, id string) {
	if s.App.Accounts.Account(id) == nil {
		fail(w, 404, "not_found", "账号不存在")
		return
	}
	var body struct {
		Name             string `json:"name"`
		ConfirmName      string `json:"confirmName"`
		ProductionBranch string `json:"productionBranch"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !cloudflareapi.ValidPagesName(body.Name) || body.ConfirmName != body.Name || !cloudflareapi.ValidPagesBranch(body.ProductionBranch) {
		fail(w, 400, "invalid_input", "请确认 Pages 项目完整名称与生产分支")
		return
	}
	s.startTask(w, r, "apps.pages.create", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if err := run.Phase("checking_pages_name", true); err != nil {
			return nil, err
		}
		record, err := s.App.Apps.CreatePages(ctx, id, body.Name, body.ProductionBranch, run)
		if record.Name == "" {
			record.Name = body.Name
		}
		return pagesTaskResult(id, record, err)
	})
}

func (s *Server) pagesAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if s.App.Accounts.Account(id) == nil || !cloudflareapi.ValidPagesName(name) {
		fail(w, 404, "not_found", "应用或账号不存在")
		return
	}
	if len(parts) == 4 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedPages(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) >= 5 && parts[4] == "domains" {
		s.pagesDomainsAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && (parts[4] == "config" || parts[4] == "build") {
		s.pagesConfigAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "deployments" {
		s.pagesHistoryAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "deletion" {
		s.pagesDeleteAPI(w, r, parts)
		return
	}
	if len(parts) != 5 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages 管理接口不存在")
		return
	}
	if parts[4] == "refresh" {
		var body struct {
			Automatic bool `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.pages.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if err := run.Phase("reading_pages_project", true); err != nil {
				return nil, err
			}
			_, err := s.App.Apps.RefreshPages(ctx, id, name)
			return map[string]any{"profileId": id, "name": name}, err
		})
		return
	}
	if parts[4] == "operation" {
		var body apps.PagesOperationRequest
		if !decode(w, r, &body) {
			return
		}
		if !apps.ValidPagesOperationRequest(name, body) {
			fail(w, 400, "invalid_input", "请核对 Pages 部署、分支和项目名称")
			return
		}
		s.startTask(w, r, "apps.pages.operation."+body.Action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			record, err := s.App.Apps.OperatePages(ctx, id, name, body, run)
			if record.Name == "" {
				record.Name = name
			}
			return pagesTaskResult(id, record, err)
		})
		return
	}
	if parts[4] == "adopt" || parts[4] == "forget" {
		var body struct {
			ConfirmName string `json:"confirmName"`
			Fingerprint string `json:"fingerprint"`
			Revision    int64  `json:"revision"`
			Acknowledge bool   `json:"acknowledge"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ConfirmName != name || parts[4] == "adopt" && !apps.ValidFingerprint(body.Fingerprint) || parts[4] == "forget" && body.Revision < 1 {
			fail(w, 400, "invalid_input", "请核对当前项目并输入完整名称确认")
			return
		}
		action := parts[4]
		s.startTask(w, r, "apps.pages."+action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("pages_"+action, false); err != nil {
				return nil, err
			}
			if action == "forget" {
				err := s.App.Apps.ForgetPages(ctx, id, name, body.Revision)
				return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, err
			}
			record, err := s.App.Apps.AdoptPages(ctx, id, name, body.Fingerprint, body.Acknowledge, body.Revision)
			if record.Name == "" {
				record.Name = name
			}
			return pagesTaskResult(id, record, err)
		})
		return
	}
	if parts[4] == "deploy" {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Minute))
		var body struct {
			ConfirmName   string                      `json:"confirmName"`
			Fingerprint   string                      `json:"fingerprint"`
			Revision      int64                       `json:"revision"`
			Branch        string                      `json:"branch"`
			Environment   string                      `json:"environment"`
			Artifact      cloudflareapi.PagesArtifact `json:"artifact"`
			SourceBuildID string                      `json:"sourceBuildId,omitempty"`
		}
		if !decodeLimit(w, r, &body, 100<<20) {
			return
		}
		if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) || !cloudflareapi.ValidPagesBranch(body.Branch) || body.Environment != "production" && body.Environment != "preview" || cloudflareapi.ValidatePagesArtifact(body.Artifact) != nil {
			fail(w, 400, "invalid_input", cloudflareapi.ErrPagesArtifact.Error())
			return
		}
		params := map[string]any{"name": name, "branch": body.Branch, "environment": body.Environment, "revision": body.Revision, "fingerprint": body.Fingerprint, "artifactSha256": cloudflareapi.PagesArtifactHash(body.Artifact), "files": len(body.Artifact.Files)}
		params["sourceBuildId"] = body.SourceBuildID
		bundle, _ := cloudflareapi.PagesWorkerBundle(body.Artifact)
		params["usesFunctions"] = bundle.MainModule != ""
		s.startTask(w, r, "apps.pages.deploy", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			if err := run.Phase("checking_pages_project", true); err != nil {
				return nil, err
			}
			record, err := s.App.Apps.DeployPages(ctx, id, name, body.Branch, body.Environment, body.Fingerprint, body.Revision, body.Artifact, run, body.SourceBuildID)
			if record.Name == "" {
				record.Name = name
			}
			return pagesTaskResult(id, record, err)
		})
		return
	}
	fail(w, 404, "not_found", "Pages 管理接口不存在")
}
