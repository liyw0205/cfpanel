package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesHistoryAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) >= 7 && parts[6] == "logs" && cloudflareapi.ValidPagesID(parts[5]) {
		deploymentID := parts[5]
		if len(parts) == 7 && r.Method == http.MethodGet {
			snapshot, err := s.App.Apps.CachedPagesLogs(id, name, deploymentID)
			if err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, snapshot)
			return
		}
		if len(parts) == 8 && parts[7] == "refresh" && r.Method == http.MethodPost {
			var body struct {
				Automatic bool `json:"automatic"`
			}
			if !decode(w, r, &body) {
				return
			}
			s.startDNSRefresh(w, r, body.Automatic, "apps.pages.logs.refresh", "account:"+id, map[string]any{"name": name, "deploymentId": deploymentID, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
				defer cancel()
				if err := run.Phase("reading_pages_logs", true); err != nil {
					return nil, err
				}
				snapshot, err := s.App.Apps.RefreshPagesLogs(ctx, id, name, deploymentID)
				return map[string]any{"profileId": id, "name": name, "deploymentId": deploymentID, "lineCount": len(snapshot.Data), "truncated": snapshot.Truncated}, err
			})
			return
		}
	}
	if len(parts) == 5 && r.Method == http.MethodGet {
		page, environment := 1, r.URL.Query().Get("environment")
		if raw := r.URL.Query().Get("page"); raw != "" {
			page, _ = strconv.Atoi(raw)
		}
		if !cloudflareapi.ValidPagesHistoryQuery(environment, page) {
			fail(w, 400, "invalid_input", "请检查部署环境与页码")
			return
		}
		snapshot, err := s.App.Apps.CachedPagesHistory(id, name, environment, page)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, snapshot)
		return
	}
	if len(parts) == 6 && parts[5] == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Automatic   bool   `json:"automatic"`
			Environment string `json:"environment"`
			Page        int    `json:"page"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !cloudflareapi.ValidPagesHistoryQuery(body.Environment, body.Page) {
			fail(w, 400, "invalid_input", "请检查部署环境与页码")
			return
		}
		params := map[string]any{"name": name, "environment": body.Environment, "page": body.Page, "automatic": body.Automatic}
		s.startDNSRefresh(w, r, body.Automatic, "apps.pages.deployments.refresh", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_pages_deployments", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshPagesHistory(ctx, id, name, body.Environment, body.Page)
			return map[string]any{"profileId": id, "name": name, "environment": body.Environment, "page": body.Page, "count": len(snapshot.Items)}, err
		})
		return
	}
	fail(w, 404, "not_found", "Pages 部署查看接口不存在")
}
