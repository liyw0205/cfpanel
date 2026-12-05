package server

import (
	"net/http"
	"time"
)

type tunnelOverview struct {
	Total             int       `json:"total"`
	Managed           int       `json:"managed"`
	LocalRunning      int       `json:"localRunning"`
	RemoteKnown       bool      `json:"remoteKnown"`
	RemoteTotal       *int      `json:"remoteTotal"`
	RemoteConnections *int      `json:"remoteConnections"`
	CheckedAt         time.Time `json:"checkedAt"`
	Stale             bool      `json:"stale"`
	Error             string    `json:"error,omitempty"`
}

func (s *Server) instanceStatus() map[string]any {
	a := s.App
	c := a.Config()
	return map[string]any{"version": a.Version, "instanceId": a.InstanceID, "startedAt": a.StartedAt, "port": a.ListeningServer.Port, "configuredPort": c.Server.Port, "restartRequired": c.Server != a.ListeningServer, "dataDir": a.Store.Dir}
}

func (s *Server) overview(w http.ResponseWriter, _ *http.Request) {
	a := s.App
	remote := a.Cloudflare.Snapshot()
	items := a.Tunnels.List()
	tunnels := tunnelOverview{Total: len(items), RemoteKnown: !remote.CheckedAt.IsZero(), CheckedAt: remote.CheckedAt, Stale: remote.Stale || remote.Error != "", Error: remote.Error}
	for _, item := range items {
		if item.Ownership == "managed" {
			tunnels.Managed++
			if item.RuntimeState == "running" {
				tunnels.LocalRunning++
			}
		}
	}
	if tunnels.RemoteKnown {
		total, connections := len(remote.Items), 0
		for _, item := range remote.Items {
			connections += item.Connections
		}
		tunnels.RemoteTotal, tunnels.RemoteConnections = &total, &connections
	}
	respond(w, http.StatusOK, map[string]any{"status": s.instanceStatus(), "cloudflare": a.Cloudflare.Status(), "tunnels": tunnels, "tasks": a.Tasks.Summary()})
}
