package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerDeleteAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		snapshot, err := s.App.Apps.CachedWorkerDelete(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, snapshot)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Worker 删除接口不存在")
		return
	}
	action := parts[5]
	if action == "refresh" {
		var body struct {
			Automatic          bool `json:"automatic"`
			DetachAssociations bool `json:"detachAssociations"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.deletion.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := run.Phase("reading_worker_deletion", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshWorkerDelete(ctx, id, name, body.DetachAssociations)
			return map[string]any{"profileId": id, "name": name, "outcome": snapshot.Outcome, "deleted": err == nil && snapshot.Outcome == "absent" && snapshot.Record == nil, "remoteChanged": false}, err
		})
		return
	}
	if action != "delete" && action != "acknowledge" && action != "continue" {
		fail(w, 404, "not_found", "Worker 删除操作不存在")
		return
	}
	var body apps.WorkerDeleteRequest
	if !decode(w, r, &body) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) {
		fail(w, 400, "invalid_input", "请先读取删除预览并输入完整 Worker 名称确认")
		return
	}
	kind := "apps.worker.delete"
	if action == "acknowledge" {
		kind = "apps.worker.deletion.acknowledge"
	}
	if action == "continue" {
		kind = "apps.worker.deletion.continue"
	}
	s.startTask(w, r, kind, "account:"+id, map[string]any{"name": name, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		if action == "acknowledge" {
			if err := run.Phase("acknowledging_worker_deletion", false); err != nil {
				return nil, err
			}
			return s.App.Apps.AcknowledgeWorkerDelete(ctx, id, name, body)
		}
		if action == "continue" {
			return s.App.Apps.ContinueWorkerDeletion(ctx, id, name, body, run)
		}
		return s.App.Apps.DeleteWorker(ctx, id, name, body, run)
	})
}
