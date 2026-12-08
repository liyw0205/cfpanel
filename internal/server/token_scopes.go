package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) scopedTokenAPI(w http.ResponseWriter, r *http.Request, id, service string) {
	if s.App.Accounts.Account(id) == nil {
		fail(w, 404, "not_found", "账号不存在")
		return
	}
	var body struct {
		AccountID string `json:"accountId"`
		Token     string `json:"token"`
		Enabled   bool   `json:"enabled"`
		Revision  int64  `json:"revision"`
		Confirm   bool   `json:"confirm"`
	}
	if r.Method != http.MethodPut && r.Method != http.MethodDelete {
		fail(w, 405, "method_not_allowed", "method not allowed")
		return
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Revision < 0 || r.Method == http.MethodPut && (!cloudflareapi.ValidAccountID(body.AccountID) || body.Token != "" && !cloudflareapi.ValidToken(body.Token)) || r.Method == http.MethodDelete && !body.Confirm {
		fail(w, 400, "invalid_input", "请检查 Token、Account ID 和启用设置")
		return
	}
	kind := "apps.token.set"
	if r.Method == http.MethodDelete {
		kind = "apps.token.clear"
	}
	s.startTask(w, r, kind, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if err := run.Phase("configuring_service_api_token", false); err != nil {
			return nil, err
		}
		var err error
		if r.Method == http.MethodDelete {
			err = s.App.Apps.ClearService(id, service, body.Revision)
		} else {
			err = s.App.Apps.ConfigureToken(ctx, id, body.AccountID, body.Token, service, body.Revision, nil, body.Enabled, false)
		}
		return map[string]any{"profileId": id, "provider": service, "enabled": body.Enabled, "remoteTokenRevoked": false}, err
	})
}
