package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerCronsAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedWorkerCrons(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Cron 接口不存在")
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
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.crons.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_crons", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshWorkerCrons(ctx, id, name, body.Automatic)
			return map[string]any{"profileId": id, "name": name, "pending": snapshot.Record != nil && snapshot.Record.CronIntent != nil}, err
		})
		return
	}
	var body apps.WorkerCronsRequest
	if !decode(w, r, &body) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) || action != "configure" && action != "acknowledge" {
		fail(w, 400, "invalid_input", "请读取最新 Cron 状态并确认完整 Worker 名称")
		return
	}
	if action == "configure" {
		values, err := cloudflareapi.NormalizeWorkerCrons(body.Crons)
		if err != nil {
			errorResponse(w, err)
			return
		}
		body.Crons = values
	}
	s.startTask(w, r, "apps.worker.crons."+action, "account:"+id, map[string]any{"name": name, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if action == "acknowledge" {
			if err := run.Phase("acknowledging_worker_crons", false); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, s.App.Apps.AcknowledgeWorkerCrons(ctx, id, name, body)
		}
		return s.App.Apps.ChangeWorkerCrons(ctx, id, name, body, run)
	})
}
