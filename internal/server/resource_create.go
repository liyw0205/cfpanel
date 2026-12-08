package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) resourceCreateAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[1]
	if len(parts) == 4 && parts[3] == "intents" && r.Method == http.MethodGet {
		file, err := s.App.Apps.ListResourceCreates(id)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, file)
		return
	}
	if r.Method != http.MethodPost || len(parts) != 3 && !(len(parts) == 4 && parts[3] == "resolve") {
		fail(w, http.StatusNotFound, "not_found", "资源新建接口不存在")
		return
	}
	if len(parts) == 3 {
		var body apps.ResourceCreateRequest
		if !decode(w, r, &body) {
			return
		}
		if !cloudflareapi.ValidResourceName(body.Type, body.Name) || !cloudflareapi.ValidResourceScope(body.Type, body.Jurisdiction) || !cloudflareapi.ValidProvider(body.Provider) || body.ConfirmName != body.Name {
			fail(w, http.StatusBadRequest, "invalid_input", "请确认资源类型、区域和完整名称；D1 使用 1 至 64 位字母、数字、下划线或连字符，R2 使用 3 至 63 位小写字母、数字或连字符")
			return
		}
		s.startTask(w, r, "apps.resources.create", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			return s.App.Apps.CreateResource(ctx, id, body, run)
		})
		return
	}
	var body apps.ResourceCreateResolution
	if !decode(w, r, &body) {
		return
	}
	if body.IntentID == "" || body.ConfirmName == "" || body.Abandon && body.ResourceID != "" {
		fail(w, http.StatusBadRequest, "invalid_input", "请确认待核验操作与完整资源名称")
		return
	}
	s.startTask(w, r, "apps.resources.resolve", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := run.Phase("resolving_cloudflare_resource", false); err != nil {
			return nil, err
		}
		return s.App.Apps.ResolveResourceCreate(ctx, id, body)
	})
}
