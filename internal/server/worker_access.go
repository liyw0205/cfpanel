package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerAccessAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) < 6 || len(parts) > 7 || !apps.ValidAccessScope(parts[5]) {
		fail(w, 404, "not_found", "路由或 workers.dev 接口不存在")
		return
	}
	id, name, scope := parts[1], parts[3], parts[5]
	if len(parts) == 6 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedWorkerAccess(id, name, scope)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) != 7 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "访问设置接口不存在")
		return
	}
	action := parts[6]
	kind := "apps.worker.routes."
	if scope == "workers-dev" {
		kind = "apps.worker.dev."
	}
	if action == "refresh" {
		var body struct {
			Automatic bool `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, kind+action, "account:"+id, map[string]any{"name": name, "scope": scope, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_access", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshWorkerAccess(ctx, id, name, scope)
			return map[string]any{"profileId": id, "name": name, "scope": scope, "pending": snapshot.Record != nil && snapshot.Record.AccessIntent != nil}, err
		})
		return
	}
	var body apps.WorkerAccessRequest
	if !decode(w, r, &body) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 {
		fail(w, 400, "invalid_input", "请确认 Worker 名称并读取当前记录")
		return
	}
	if action == "acknowledge" {
		s.startTask(w, r, kind+action, "account:"+id, map[string]any{"scope": scope, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if err := run.Phase("acknowledging_worker_access", false); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "scope": scope, "remoteChanged": false}, s.App.Apps.AcknowledgeWorkerAccess(ctx, id, name, scope, body.Revision)
		})
		return
	}
	valid := apps.ValidFingerprint(body.Fingerprint)
	if scope == "workers-dev" {
		valid = valid && action == "configure" && body.Enabled != nil && body.Previews != nil && body.RouteID == "" && body.Pattern == ""
	} else {
		valid = valid && body.Enabled == nil && body.Previews == nil && (action == "create" && body.RouteID == "" || (action == "update" || action == "delete") && cloudflareapi.ValidAccountID(body.RouteID))
		if action != "delete" {
			pattern, _, err := cloudflareapi.NormalizeWorkerRoute(body.Pattern)
			valid = valid && err == nil
			body.Pattern = pattern
		} else {
			valid = valid && body.Pattern == ""
		}
	}
	if !valid {
		fail(w, 400, "invalid_input", "请填写有效的路由或访问设置，并读取最新状态")
		return
	}
	s.startTask(w, r, kind+action, "account:"+id, map[string]any{"scope": scope, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		return s.App.Apps.ChangeWorkerAccess(ctx, id, name, scope, action, body, run)
	})
}
