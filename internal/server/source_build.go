package server

import (
	"context"
	"net/http"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) sourceBuildAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	manager := s.App.SourceBuild
	if len(parts) == 2 && parts[1] == "updates" && r.Method == http.MethodPost {
		var request struct {
			Origin sourcebuild.Origin `json:"origin"`
			Force  bool               `json:"force"`
		}
		if !decode(w, r, &request) {
			return
		}
		result, err := manager.CheckUpdates(r.Context(), request.Origin, request.Force)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, result)
		return
	}
	if len(parts) == 2 && parts[1] == "github" && r.Method == http.MethodPost {
		var request sourcebuild.GitHubRequest
		if !decode(w, r, &request) {
			return
		}
		request, err := sourcebuild.NormalizeGitHub(request)
		if err != nil {
			errorResponse(w, err)
			return
		}
		s.startTask(w, r, "apps.source.github", "source-build", request, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			result, err := manager.ImportGitHub(ctx, request, func(phase string) error { return run.Phase(phase, true) })
			if err != nil {
				return nil, err
			}
			return map[string]any{"source": result, "deployed": false}, nil
		})
		return
	}
	if len(parts) == 2 && parts[1] == "status" && r.Method == http.MethodGet {
		respond(w, 200, manager.Status(r.Context()))
		return
	}
	if len(parts) == 2 && parts[1] == "import" && r.Method == http.MethodPost {
		data, ok := singleFileUpload(w, r, sourcebuild.MaxArchive, "源码 ZIP")
		if !ok {
			return
		}
		result, err := manager.Import(data)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 3 && parts[1] == "results" && r.Method == http.MethodGet {
		task, err := s.App.Tasks.Get(parts[2])
		if err != nil || task.Kind != "apps.source.build" || task.State != "succeeded" || task.Result["artifactReady"] != true {
			errorResponse(w, tasks.ErrNotFound)
			return
		}
		result, err := manager.Result(parts[2])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 2 && (parts[1] == "inspect" || parts[1] == "build") && r.Method == http.MethodPost {
		var body sourcebuild.BuildRequest
		if !decode(w, r, &body) {
			return
		}
		if parts[1] == "inspect" {
			if len(body.Secrets) != 0 {
				errorResponse(w, sourcebuild.ErrSecrets)
				return
			}
			result, err := manager.Inspect(body.Params)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, result)
			return
		}
		if err := sourcebuild.ValidateSecrets(body.Secrets); err != nil {
			errorResponse(w, err)
			return
		}
		// startTask hashes input for idempotency; only the closure receives values.
		s.startTask(w, r, "apps.source.build", "source-build", body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return manager.Build(ctx, run, body.Params, body.Secrets...)
		})
		return
	}
	fail(w, 404, "not_found", "源码构建接口不存在")
}
