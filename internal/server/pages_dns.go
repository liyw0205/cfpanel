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

func (s *Server) pagesDNSAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 7 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages DNS 接口不存在")
		return
	}
	id, name, action := parts[1], parts[3], parts[6]
	if action != "preview" && action != "create" && action != "delete" && action != "verify" && action != "dismiss" {
		fail(w, 404, "not_found", "Pages DNS 操作不存在")
		return
	}
	var body apps.PagesDNSRequest
	if !decode(w, r, &body) {
		return
	}
	hostname, err := cloudflareapi.NormalizeWorkerHostname(body.Hostname)
	if err != nil || !cloudflareapi.ValidPagesHostname(hostname) || body.ZoneID != "" && !cloudflared.ValidDNSResourceID(body.ZoneID) || body.RecordID != "" && !cloudflared.ValidDNSResourceID(body.RecordID) || (action == "create" || action == "delete") && (body.ConfirmHostname != hostname || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint)) || action == "dismiss" && body.ConfirmHostname != hostname {
		fail(w, 400, "invalid_input", "请核对 Pages 域名、区域及最新 DNS 预览")
		return
	}
	body.Hostname = hostname
	s.startTask(w, r, "apps.pages.domains.dns."+action, "account:"+id, map[string]any{"name": name, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if action == "preview" {
			preview, err := s.App.Apps.PreviewPagesDNS(ctx, id, name, body.Hostname, body.ZoneID, run)
			if err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "hostname": body.Hostname, "preview": preview, "remoteChanged": false}, nil
		}
		if action == "verify" || action == "dismiss" {
			return s.App.Apps.ReviewPagesDNS(ctx, id, name, action, body, run)
		}
		return s.App.Apps.MutatePagesDNS(ctx, id, name, action, body, run)
	})
}
