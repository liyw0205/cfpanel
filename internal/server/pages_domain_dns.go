package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesDomainDNSAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 7 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages 域名联动接口不存在")
		return
	}
	id, name, action := parts[1], parts[3], parts[6]
	var body struct {
		apps.PagesDNSRequest
		Action string `json:"action"`
	}
	if !decode(w, r, &body) {
		return
	}
	hostname, err := cloudflareapi.NormalizeWorkerHostname(body.Hostname)
	if err != nil || !cloudflareapi.ValidPagesHostname(hostname) || body.ZoneID != "" && !cloudflared.ValidDNSResourceID(body.ZoneID) || action != "preview" && action != "continue" && action != "verify" || action == "preview" && body.Action != "attach" && body.Action != "detach" && body.Action != "continue" || action != "preview" && (body.Revision < 1 || body.ConfirmHostname != hostname) || action == "continue" && !apps.ValidFingerprint(body.Fingerprint) {
		fail(w, 400, "invalid_input", "请核对 Pages 域名、联动操作及最新预览")
		return
	}
	body.Hostname = hostname
	s.startTask(w, r, "apps.pages.domains.lifecycle."+action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if action == "preview" {
			preview, err := s.App.Apps.PreviewPagesDomainDNS(ctx, id, name, body.Action, body.Hostname, body.ZoneID, run)
			if err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "preview": preview, "remoteChanged": false}, nil
		}
		if action == "continue" {
			return s.App.Apps.ContinuePagesDomainDNS(ctx, id, name, body.PagesDNSRequest, run)
		}
		return s.App.Apps.VerifyPagesDomainDNS(ctx, id, name, body.PagesDNSRequest, run)
	})
}
