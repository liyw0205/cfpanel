package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) appsAPI(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/apps/"), "/"), "/")
	manager := s.App.Apps
	if len(parts) >= 3 && parts[0] == "accounts" && parts[2] == "queues" {
		s.queuesAPI(w, r, parts)
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "worker-durable-objects" && r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		items, err := manager.ListWorkerDurableObjects(ctx, parts[1])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "worker-services" && r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		items, err := manager.ListWorkerServices(ctx, parts[1], r.URL.Query().Get("provider"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if len(parts) > 0 && parts[0] == "source-build" {
		s.sourceBuildAPI(w, r, parts)
		return
	}
	if len(parts) >= 3 && parts[0] == "accounts" && parts[2] == "resources" && !(len(parts) == 3 && r.Method == http.MethodGet) {
		if len(parts) >= 4 && (parts[3] == "managed" || parts[3] == "register") {
			s.resourceLifecycleAPI(w, r, parts)
			return
		}
		s.resourceCreateAPI(w, r, parts)
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "worker-history" && r.Method == http.MethodGet {
		items, err := manager.WorkerHistoryArchive(parts[1])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if len(parts) == 2 && parts[0] == "worker-assets" && parts[1] == "preview" && r.Method == http.MethodPost {
		s.workerAssetsPreview(w, r)
		return
	}
	if len(parts) == 2 && parts[0] == "pages-artifact" && parts[1] == "preview" && r.Method == http.MethodPost {
		s.pagesArtifactPreview(w, r)
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "pages" && r.Method == http.MethodPost {
		s.createPagesAPI(w, r, parts[1])
		return
	}
	if len(parts) >= 4 && parts[0] == "accounts" && parts[2] == "pages" {
		if len(parts) == 4 && parts[3] == "token" && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
			s.scopedTokenAPI(w, r, parts[1], "pages")
			return
		}
		s.pagesAPI(w, r, parts)
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "resources" && r.Method == http.MethodGet {
		kind, jurisdiction := r.URL.Query().Get("type"), r.URL.Query().Get("jurisdiction")
		if !cloudflareapi.ValidResourceScope(kind, jurisdiction) {
			fail(w, 400, "invalid_input", cloudflareapi.ErrWorkerResource.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		result, err := manager.ListWorkerResources(ctx, parts[1], kind, jurisdiction, r.URL.Query().Get("provider"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 2 && parts[0] == "worker-bundle" && parts[1] == "preview" && r.Method == http.MethodPost {
		s.workerBundlePreview(w, r)
		return
	}
	if len(parts) >= 3 && parts[0] == "accounts" && parts[2] == "worker-zones" {
		s.workerZonesAPI(w, r, parts)
		return
	}
	if len(parts) == 3 && parts[0] == "accounts" && parts[2] == "workers" && r.Method == http.MethodPost {
		s.createWorkerAPI(w, r, parts[1])
		return
	}
	if len(parts) >= 4 && parts[0] == "accounts" && parts[2] == "workers" {
		if len(parts) == 4 && parts[3] == "token" && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
			s.scopedTokenAPI(w, r, parts[1], "workers")
			return
		}
		s.workerAPI(w, r, parts)
		return
	}
	if len(parts) == 1 && parts[0] == "accounts" && r.Method == http.MethodGet {
		items, err := manager.ListAccounts()
		if err != nil {
			errorResponse(w, err)
			return
		}
		global, err := manager.GlobalStatus()
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items, "global": global})
		return
	}
	global := len(parts) == 1 && parts[0] == "token"
	if global && r.Method == http.MethodGet {
		status, err := manager.GlobalStatus()
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, status)
		return
	}
	id, action := "", ""
	if len(parts) == 3 && parts[0] == "accounts" {
		id, action = parts[1], parts[2]
		if s.App.Accounts.Account(id) == nil {
			fail(w, 404, "not_found", "账号不存在")
			return
		}
	}
	if global || action == "token" {
		if r.Method == http.MethodPut {
			var body struct {
				ProfileID string   `json:"profileId"`
				AccountID string   `json:"accountId"`
				Token     string   `json:"token"`
				Provider  string   `json:"provider"`
				Revision  int64    `json:"revision"`
				Services  []string `json:"services"`
			}
			if !decode(w, r, &body) {
				return
			}
			if global {
				id = body.ProfileID
			}
			scoped := global && body.Services != nil
			if s.App.Accounts.Account(id) == nil || !cloudflareapi.ValidAccountID(body.AccountID) || !scoped && (!cloudflareapi.ValidToken(body.Token) || !cloudflareapi.ValidProvider(body.Provider) && !(global && body.Provider == "dns")) || scoped && (body.Token != "" && (!cloudflareapi.ValidToken(body.Token) || len(body.Services) == 0) || !cloudflareapi.ValidTokenServices(body.Services)) || body.Revision < 0 {
				fail(w, 400, "invalid_input", "请选择账号、有效的 Account ID、Token 和验证平台")
				return
			}
			kind, target := "apps.token.set", "account:"+id
			if global {
				kind, target = "cloudflare.api-token.set", "cloudflare-api-token"
			}
			s.startTask(w, r, kind, target, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				timeout := 45 * time.Second
				if scoped {
					timeout = 90 * time.Second
				}
				ctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				if err := run.Phase("verifying_api_token", false); err != nil {
					return nil, err
				}
				var err error
				if scoped {
					result, err := manager.ConfigureGlobalToken(ctx, id, body.AccountID, body.Token, body.Revision, body.Services)
					return map[string]any{"profileId": id, "global": true, "services": result.Services, "checks": result.Checks, "saved": result.Saved, "invalidToken": result.InvalidToken, "readAccessVerified": result.ReadAccessVerified, "writeAccessVerified": false}, err
				} else {
					err = manager.Configure(ctx, id, body.AccountID, body.Token, body.Provider, body.Revision, global)
				}
				if err != nil {
					return nil, err
				}
				return map[string]any{"profileId": id, "global": global, "services": body.Services, "verifiedService": body.Provider, "readAccessVerified": body.Token != "", "writeAccessVerified": false}, nil
			})
			return
		}
		if r.Method == http.MethodDelete {
			var body struct {
				Confirm  bool  `json:"confirm"`
				Revision int64 `json:"revision"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !body.Confirm {
				fail(w, 400, "invalid_input", "请确认清除本地 Token")
				return
			}
			kind, target := "apps.token.clear", "account:"+id
			if global {
				kind, target = "cloudflare.api-token.clear", "cloudflare-api-token"
			}
			s.startTask(w, r, kind, target, body, func(_ context.Context, run *tasks.Run) (map[string]any, error) {
				if err := run.Phase("clearing_local_api_token", false); err != nil {
					return nil, err
				}
				var err error
				if global {
					err = manager.ClearGlobal(body.Revision)
				} else {
					err = manager.Clear(id, body.Revision)
				}
				if err != nil {
					return nil, err
				}
				return map[string]any{"profileId": id, "cleared": true, "global": global, "remoteTokenRevoked": false}, nil
			})
			return
		}
	}
	if action == "bind" && r.Method == http.MethodPost {
		var body struct {
			AccountID string `json:"accountId"`
			Provider  string `json:"provider"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startTask(w, r, "apps.account.bind", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			if err := run.Phase("verifying_api_account", false); err != nil {
				return nil, err
			}
			if err := manager.Bind(ctx, id, body.AccountID, body.Provider); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "accountId": body.AccountID, "verifiedService": body.Provider}, nil
		})
		return
	}
	if action == "applications" && r.Method == http.MethodGet {
		result, err := manager.Cached(id, r.URL.Query().Get("provider"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if action == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Provider  string `json:"provider"`
			Automatic bool   `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !cloudflareapi.ValidProvider(body.Provider) {
			fail(w, 400, "invalid_input", "请选择 Workers 或 Pages")
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.refresh", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if err := run.Phase("reading_cloudflare_applications", true); err != nil {
				return nil, err
			}
			result, err := manager.Refresh(ctx, id, body.Provider)
			if err != nil {
				return map[string]any{"profileId": id, "provider": body.Provider}, err
			}
			return map[string]any{"profileId": id, "provider": body.Provider, "count": len(result.Items), "checkedAt": result.CheckedAt, "discoverySource": result.DiscoverySource, "discoveryLimited": result.DiscoveryLimited}, nil
		})
		return
	}
	fail(w, 404, "not_found", "应用管理接口不存在")
}
