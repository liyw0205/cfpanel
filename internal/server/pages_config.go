package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesConfigAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	scope := parts[4]
	if len(parts) == 5 && r.Method == http.MethodGet {
		var snapshot apps.PagesSnapshot
		var err error
		if scope == "build" {
			snapshot, err = s.App.Apps.CachedPages(id, name)
		} else {
			snapshot, err = s.App.Apps.CachedPagesConfig(id, name)
		}
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, snapshot)
		return
	}
	if len(parts) == 6 && parts[5] == "acknowledge" && r.Method == http.MethodPost {
		var body struct {
			ConfirmName string `json:"confirmName"`
			Revision    int64  `json:"revision"`
			Fingerprint string `json:"fingerprint"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) {
			fail(w, 400, "invalid_input", "请核对 Pages 当前配置并确认项目名称")
			return
		}
		s.startTask(w, r, "apps.pages."+scope+".acknowledge", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("acknowledging_pages_config", false); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, s.App.Apps.AcknowledgePagesConfig(ctx, id, name, body.Fingerprint, body.Revision)
		})
		return
	}
	if len(parts) != 5 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages 配置接口不存在")
		return
	}
	var body apps.PagesConfigRequest
	if !decodeLimit(w, r, &body, 256<<10) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) || (scope == "build") != (body.Build != nil) || cloudflareapi.ValidatePagesConfig(body.PagesConfigChange) != nil {
		fail(w, 400, "invalid_input", cloudflareapi.ErrPagesConfig.Error())
		return
	}
	variables := []map[string]string{}
	for _, item := range body.Variables {
		variables = append(variables, map[string]string{"name": item.Name, "type": item.Type, "action": item.Action})
	}
	params := map[string]any{"name": name, "environment": body.Environment, "revision": body.Revision, "variables": variables, "resources": body.Resources, "services": body.Services}
	if body.Build != nil {
		data, _ := json.Marshal(body.Build)
		params["buildFingerprint"] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	s.startTask(w, r, "apps.pages."+scope+".save", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		return s.App.Apps.ChangePagesConfig(ctx, id, name, body, run)
	})
}
