package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/panelupdate"
)

func (s *Server) panelUpdateAPI(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/panel-update/sources" && r.Method == http.MethodGet:
		respond(w, 200, map[string]any{"items": panelupdate.Sources()})
	case r.URL.Path == "/api/panel-update/state" && r.Method == http.MethodGet:
		respond(w, 200, s.App.Updater.State())
	case r.URL.Path == "/api/panel-update/history" && r.Method == http.MethodGet:
		items, err := s.App.Updater.History()
		if err != nil {
			fail(w, 500, "update_history", err.Error())
			return
		}
		respond(w, 200, map[string]any{"items": items})
	case r.URL.Path == "/api/panel-update/releases" && r.Method == http.MethodGet:
		items, err := s.App.Updater.ReleasesForUI(r.Context())
		if err != nil {
			fail(w, 502, "release_metadata", err.Error())
			return
		}
		respond(w, 200, map[string]any{"items": items})
	case r.URL.Path == "/api/panel-update" && r.Method == http.MethodGet:
		info, err := s.App.Updater.Check(r.Context(), r.URL.Query().Get("version"))
		if err != nil {
			status := 502
			if errors.Is(err, panelupdate.ErrChannelChanged) {
				errorResponse(w, err)
				return
			} else if tag := r.URL.Query().Get("version"); tag != "" && !cloudflared.ValidTag(tag) {
				status = 400
			} else if strings.Contains(err.Error(), "no accessible published") {
				status = 422
			}
			fail(w, status, "release_check", err.Error())
			return
		}
		respond(w, 200, info)
	case r.URL.Path == "/api/panel-update/sources/test" && r.Method == http.MethodPost:
		var body struct {
			Source  string `json:"source"`
			Version string `json:"version"`
		}
		if !decode(w, r, &body) {
			return
		}
		if err := panelupdate.ValidateSource(body.Source); err != nil {
			fail(w, 400, "invalid_input", err.Error())
			return
		}
		if body.Version != "" && !cloudflared.ValidTag(body.Version) {
			fail(w, 400, "invalid_input", "invalid CFPanel release version")
			return
		}
		if !panelupdate.SupportedTarget(panelupdate.Target()) {
			fail(w, 422, "unsupported_platform", "CFPanel automatic updates require Linux amd64/arm64")
			return
		}
		respond(w, 200, s.App.Updater.TestSource(r.Context(), body.Source, body.Version))
	case r.URL.Path == "/api/panel-update/install" && r.Method == http.MethodPost:
		var body struct {
			Version        string `json:"version"`
			Source         string `json:"source"`
			ConfirmRestart bool   `json:"confirmRestart"`
		}
		if !decode(w, r, &body) {
			return
		}
		if !body.ConfirmRestart {
			fail(w, 400, "restart_confirmation", "explicitly confirm that CFPanel will restart")
			return
		}
		state, err := s.App.Updater.Install(body.Version, body.Source)
		if err != nil {
			fail(w, 409, "update_conflict", err.Error())
			return
		}
		respond(w, 202, state)
	default:
		fail(w, 404, "not_found", "CFPanel update endpoint not found")
	}
}
