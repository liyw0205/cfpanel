package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerZonesAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[1]
	if s.App.Accounts.Account(id) == nil {
		fail(w, 404, "not_found", "账号不存在")
		return
	}
	if len(parts) == 3 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedWorkerZones(id)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 4 && parts[3] == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Automatic bool `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.zones.refresh", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_zones", true); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id}, s.App.Apps.RefreshWorkerZones(ctx, id)
		})
		return
	}
	fail(w, 404, "not_found", "区域接口不存在")
}

func (s *Server) workerDomainsAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedWorkerDomains(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) != 6 || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "域名接口不存在")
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
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.domains.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_domains", true); err != nil {
				return nil, err
			}
			snapshot, err := s.App.Apps.RefreshWorkerDomains(ctx, id, name)
			pending := snapshot.Record != nil && snapshot.Record.DomainIntent != nil
			return map[string]any{"profileId": id, "name": name, "pending": pending}, err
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
			fail(w, 400, "invalid_input", "请确认 Worker 名称和当前记录")
			return
		}
		s.startTask(w, r, "apps.worker.domains.acknowledge", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("acknowledging_worker_domains", false); err != nil {
				return nil, err
			}
			return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, s.App.Apps.AcknowledgeWorkerDomain(ctx, id, name, body.Revision)
		})
		return
	}
	if action != "attach" && action != "detach" {
		fail(w, 404, "not_found", "域名操作不存在")
		return
	}
	var body apps.WorkerDomainRequest
	if !decode(w, r, &body) {
		return
	}
	hostname, err := cloudflareapi.NormalizeWorkerHostname(body.Hostname)
	if err != nil || body.ConfirmName != name || body.Revision < 1 || !cloudflareapi.ValidAccountID(body.ZoneID) || action == "detach" && (!cloudflareapi.ValidWorkerDomainID(body.DomainID) || !apps.ValidFingerprint(body.Fingerprint)) {
		fail(w, 400, "invalid_input", "请确认 Worker、域名和区域，并读取最新绑定")
		return
	}
	body.Hostname = hostname
	s.startTask(w, r, "apps.worker.domains."+action, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		return s.App.Apps.ChangeWorkerDomain(ctx, id, name, action, body, run)
	})
}
