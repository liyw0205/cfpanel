package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) pagesDomainsAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) >= 6 && parts[5] == "dns" {
		s.pagesDNSAPI(w, r, parts)
		return
	}
	if len(parts) >= 6 && parts[5] == "lifecycle" {
		s.pagesDomainDNSAPI(w, r, parts)
		return
	}
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedPagesDomains(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Pages 域名接口不存在")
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
		s.startDNSRefresh(w, r, body.Automatic, "apps.pages.domains.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_pages_domains", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshPagesDomains(ctx, id, name)
			return map[string]any{"profileId": id, "name": name, "pending": snapshot.Record != nil && snapshot.Record.PagesDomainIntent != nil}, err
		})
		return
	}
	if action == "acknowledge" {
		var body struct {
			ConfirmName string `json:"confirmName"`
			Revision    int64  `json:"revision"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ConfirmName != name || body.Revision < 1 {
			fail(w, 400, "invalid_input", "请确认 Pages 名称与当前记录")
			return
		}
		s.startTask(w, r, "apps.pages.domains.acknowledge", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("acknowledging_pages_domain", false); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, s.App.Apps.AcknowledgePagesDomain(ctx, id, name, body.Revision, run)
		})
		return
	}
	if action != "attach" && action != "detach" && action != "retry" {
		fail(w, 404, "not_found", "Pages 域名操作不存在")
		return
	}
	var body apps.PagesDomainRequest
	if !decode(w, r, &body) {
		return
	}
	hostname, err := cloudflareapi.NormalizeWorkerHostname(body.Hostname)
	if err != nil || !cloudflareapi.ValidPagesHostname(hostname) || body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.ProjectFingerprint) || action != "attach" && (!apps.ValidFingerprint(body.Fingerprint) || body.ConfirmHostname != hostname) {
		fail(w, 400, "invalid_input", "请核对 Pages 项目和域名，并读取最新状态")
		return
	}
	body.Hostname = hostname
	s.startTask(w, r, "apps.pages.domains."+action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		return s.App.Apps.ChangePagesDomain(ctx, id, name, action, body, run)
	})
}
