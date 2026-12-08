package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesDeleteAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		snapshot, err := s.App.Apps.CachedPagesDelete(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, snapshot)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages 删除接口不存在")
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
		s.startDNSRefresh(w, r, body.Automatic, "apps.pages.deletion.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := run.Phase("reading_pages_deletion", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshPagesDelete(ctx, id, name)
			return map[string]any{"profileId": id, "name": name, "outcome": snapshot.Outcome, "deleted": err == nil && snapshot.Outcome == "absent" && snapshot.Record == nil, "remoteChanged": false}, err
		})
		return
	}
	if action != "delete" && action != "acknowledge" {
		fail(w, 404, "not_found", "Pages 删除操作不存在")
		return
	}
	var body apps.PagesDeleteRequest
	if !decode(w, r, &body) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) {
		fail(w, 400, "invalid_input", "请读取删除预览并输入完整 Pages 名称确认")
		return
	}
	kind := "apps.pages.delete"
	if action == "acknowledge" {
		kind = "apps.pages.deletion.acknowledge"
	}
	s.startTask(w, r, kind, "account:"+id, map[string]any{"name": name, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if action == "acknowledge" {
			if err := run.Phase("acknowledging_pages_deletion", false); err != nil {
				return nil, err
			}
			return s.App.Apps.AcknowledgePagesDelete(ctx, id, name, body)
		}
		return s.App.Apps.DeletePages(ctx, id, name, body, run)
	})
}
