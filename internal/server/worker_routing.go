package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerRoutingAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if len(parts) == 5 && r.Method == http.MethodGet {
		snapshot, err := s.App.Apps.CachedWorkerRouting(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, snapshot)
		return
	}
	if len(parts) != 6 || parts[5] != "refresh" || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Worker 完整路由接口不存在")
		return
	}
	var body struct {
		Automatic bool `json:"automatic"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.startDNSRefresh(w, r, body.Automatic, "apps.worker.routing.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if err := run.Phase("reading_worker_routing", true); err != nil {
			return nil, err
		}
		snapshot, err := s.App.Apps.RefreshWorkerRouting(ctx, id, name, body.Automatic)
		result := map[string]any{"profileId": id, "name": name, "remoteChanged": false}
		if snapshot.State != nil {
			result["domainCount"], result["routeCount"], result["fingerprint"] = len(snapshot.State.Domains), len(snapshot.State.Routes), snapshot.State.Fingerprint
		}
		return result, err
	})
}
