package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) resourceLifecycleAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[1]
	if len(parts) >= 6 && parts[3] == "managed" && parts[5] == "r2" {
		s.r2ContentAPI(w, r, parts)
		return
	}
	if len(parts) >= 6 && parts[3] == "managed" && parts[5] == "d1" {
		s.d1ContentAPI(w, r, parts)
		return
	}
	if len(parts) >= 6 && parts[3] == "managed" && parts[5] == "kv" {
		s.kvContentAPI(w, r, parts)
		return
	}
	if len(parts) == 4 && parts[3] == "managed" && r.Method == http.MethodGet {
		items, err := s.App.Apps.ManagedResources(id)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items})
		return
	}
	if len(parts) == 4 && parts[3] == "register" && r.Method == http.MethodPost {
		var body apps.ResourceRegisterRequest
		if !decode(w, r, &body) {
			return
		}
		if !cloudflareapi.ValidProvider(body.Provider) || !cloudflareapi.ValidResourceReference(body.Type, body.ResourceID, body.Jurisdiction) || !cloudflareapi.ValidResourceName(body.Type, body.ConfirmName) {
			fail(w, 400, "invalid_input", "请选择有效资源并输入完整名称")
			return
		}
		s.startTask(w, r, "apps.resources.register", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("registering_resource_reference", true); err != nil {
				return nil, err
			}
			entry, err := s.App.Apps.RegisterResource(ctx, id, body, run.ID())
			return map[string]any{"record": entry, "registered": err == nil}, err
		})
		return
	}
	if len(parts) != 6 || parts[3] != "managed" || !apps.ValidResourceEntryID(parts[4]) || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "资源管理接口不存在")
		return
	}
	entryID, action := parts[4], parts[5]
	if action != "preview" && action != "delete" && action != "verify" && action != "forget" {
		fail(w, 404, "not_found", "资源操作不存在")
		return
	}
	var body apps.ResourceActionRequest
	if !decode(w, r, &body) {
		return
	}
	if body.Revision < 1 || action != "preview" && body.ConfirmName == "" || action == "delete" && (!apps.ValidFingerprint(body.Fingerprint) || !body.ConfirmDataLoss || !body.ConfirmScope) {
		fail(w, 400, "invalid_input", "请重新预览并确认完整资源名称、数据损失及账号引用范围")
		return
	}
	s.startTask(w, r, "apps.resources."+action, "account:"+id, map[string]any{"entryId": entryID, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		switch action {
		case "preview":
			if err := run.Phase("checking_resource_references", true); err != nil {
				return nil, err
			}
			preview, err := s.App.Apps.PreviewResourceDelete(ctx, id, entryID, body.Revision)
			return map[string]any{"entryId": entryID, "preview": preview}, err
		case "delete":
			return s.App.Apps.DeleteResource(ctx, id, entryID, body, run)
		case "verify":
			if err := run.Phase("verifying_resource_deletion", false); err != nil {
				return nil, err
			}
			return s.App.Apps.ResolveResourceDelete(ctx, id, entryID, body)
		default:
			if err := run.Phase("forgetting_resource_record", false); err != nil {
				return nil, err
			}
			err := s.App.Apps.ForgetResource(id, entryID, body)
			return map[string]any{"entryId": entryID, "forgotten": err == nil}, err
		}
	})
}
