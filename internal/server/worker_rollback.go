package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerDeploymentsAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		snapshot, err := s.App.Apps.ReadWorkerDeployments(ctx, id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, snapshot)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, http.StatusNotFound, "not_found", "Worker 云端部署接口不存在")
		return
	}
	action := parts[5]
	if action == "refresh" {
		var body struct {
			Automatic bool `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.deployments.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_deployments", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.ReadWorkerDeployments(ctx, id, name)
			result := map[string]any{"profileId": id, "name": name, "count": len(snapshot.Items)}
			if snapshot.Record != nil && snapshot.Record.Rollback != nil {
				result["rollbackStatus"] = snapshot.Record.Rollback.Status
			}
			return result, err
		})
		return
	}
	if action != "rollback" && action != "acknowledge" {
		fail(w, http.StatusNotFound, "not_found", "Worker 云端部署操作不存在")
		return
	}
	var body apps.WorkerRollbackRequest
	if !decode(w, r, &body) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) || action == "rollback" && !cloudflareapi.ValidWorkerVersionID(body.TargetVersionID) || action == "acknowledge" && (body.TargetVersionID != "" || body.ConfirmSecrets) {
		fail(w, http.StatusBadRequest, "invalid_input", "请确认 Worker 完整名称、最新部署及目标版本")
		return
	}
	s.startTask(w, r, "apps.worker.deployments."+action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if action == "acknowledge" {
			if err := run.Phase("acknowledging_worker_rollback", false); err != nil {
				return nil, err
			}
			return s.App.Apps.AcknowledgeWorkerRollback(ctx, id, name, body)
		}
		return s.App.Apps.RollbackWorker(ctx, id, name, body, run)
	})
}
