package server

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) migrationAPI(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/migration/directories" && r.Method == http.MethodGet:
		s.directoriesAPI(w, r)
	case r.URL.Path == "/api/migration/upload" && r.Method == http.MethodPost:
		s.uploadLegacy(w, r)
	case r.URL.Path == "/api/migration/upload/import" && r.Method == http.MethodPost:
		s.importLegacyUpload(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/migration/upload/") && r.Method == http.MethodDelete:
		if s.App.Tasks.UsingCLI() {
			errorResponse(w, tasks.ErrBusy)
			return
		}
		if err := s.App.Tunnels.DiscardLegacyUpload(strings.TrimPrefix(r.URL.Path, "/api/migration/upload/")); err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	case r.URL.Path == "/api/migration/preview" && r.Method == http.MethodGet:
		path := r.URL.Query().Get("path")
		if path == "" || len(path) > 4096 {
			fail(w, 400, "invalid_input", "legacy directory path is required")
			return
		}
		preview, err := s.App.Tunnels.PreviewLegacy(path)
		if err != nil {
			fail(w, 400, "migration_preview_failed", err.Error())
			return
		}
		respond(w, 200, preview)
	case r.URL.Path == "/api/migration/import" && r.Method == http.MethodPost:
		var body struct {
			Path                 string `json:"path"`
			ID                   string `json:"id"`
			Fingerprint          string `json:"fingerprint"`
			ConfirmLegacyStopped bool   `json:"confirmLegacyStopped"`
		}
		if !decode(w, r, &body) {
			return
		}
		if len(body.Path) == 0 || len(body.Path) > 4096 || !cloudflared.ValidUUID(strings.ToLower(body.ID)) || len(body.Fingerprint) != 64 {
			fail(w, 400, "invalid_input", "valid legacy path, tunnel UUID and preview fingerprint are required")
			return
		}
		if _, err := hex.DecodeString(body.Fingerprint); err != nil {
			fail(w, 400, "invalid_input", "invalid migration fingerprint")
			return
		}
		if !body.ConfirmLegacyStopped {
			fail(w, 400, "legacy_service_confirmation", "confirm that the old tunnel service is stopped and disabled")
			return
		}
		body.ID = strings.ToLower(body.ID)
		s.startTask(w, r, "tunnel.migrate", body.ID, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return s.App.Tunnels.ImportLegacy(ctx, run, body.Path, body.ID, body.Fingerprint, body.ConfirmLegacyStopped)
		})
	default:
		fail(w, 404, "not_found", "migration endpoint not found")
	}
}
