package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func hashUpload(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *Server) tunnelMaintenanceAPI(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if len(parts) < 2 {
		return false
	}
	id := parts[0]
	manager := s.App.Tunnels
	if len(parts) == 2 && parts[1] == "monitoring" && r.Method == http.MethodGet {
		result, err := manager.Monitoring(r.Context(), id)
		if err != nil {
			errorResponse(w, err)
		} else {
			respond(w, 200, result)
		}
		return true
	}
	if len(parts) == 2 && parts[1] == "local-settings" && r.Method == http.MethodPatch {
		var body tunnel.LocalSettingsPatch
		if !decode(w, r, &body) {
			return true
		}
		s.startTask(w, r, "tunnel.local.configure", id, body, func(_ context.Context, run *tasks.Run) (map[string]any, error) {
			return manager.PatchLocalSettings(run, id, body)
		})
		return true
	}
	if parts[1] == "history" {
		if len(parts) == 2 && r.Method == http.MethodGet {
			items, err := manager.ConfigurationHistory(id)
			if err != nil {
				errorResponse(w, err)
			} else {
				respond(w, 200, map[string]any{"items": items})
			}
			return true
		}
		if len(parts) == 2 && r.Method == http.MethodPost {
			var body struct {
				Revision int64 `json:"revision"`
			}
			if !decode(w, r, &body) {
				return true
			}
			s.startTask(w, r, "tunnel.history.save", id, body, func(_ context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.SaveConfigurationSnapshot(run, id, body.Revision)
			})
			return true
		}
		if len(parts) == 3 && r.Method == http.MethodGet {
			revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
			if err != nil {
				errorResponse(w, tunnel.ErrInvalidInput)
				return true
			}
			preview, err := manager.PreviewConfigurationHistory(id, parts[2], revision)
			if err != nil {
				errorResponse(w, err)
			} else {
				respond(w, 200, preview)
			}
			return true
		}
		if len(parts) == 4 && parts[3] == "rollback" && r.Method == http.MethodPost {
			var body struct {
				Revision int64 `json:"revision"`
				Confirm  bool  `json:"confirm"`
			}
			if !decode(w, r, &body) {
				return true
			}
			if !body.Confirm {
				errorResponse(w, tunnel.ErrInvalidInput)
				return true
			}
			s.startTask(w, r, "tunnel.history.rollback", id, map[string]any{"revision": body.Revision, "snapshotId": parts[2]}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.RollbackConfiguration(ctx, run, id, parts[2], body.Revision)
			})
			return true
		}
	}
	if parts[1] == "archive" {
		revision, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if err != nil || revision < 1 {
			errorResponse(w, tunnel.ErrInvalidInput)
			return true
		}
		if len(parts) == 2 && r.Method == http.MethodGet {
			data, err := manager.ExportConfiguration(id, revision, r.URL.Query().Get("includeCredentials") == "true")
			if err != nil {
				errorResponse(w, err)
				return true
			}
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="cfpanel-tunnel-`+id+`.zip"`)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(data)
			return true
		}
		if len(parts) == 3 && (parts[2] == "preview" || parts[2] == "restore") && r.Method == http.MethodPost {
			data, ok := singleFileUpload(w, r, tunnel.TunnelArchiveLimit, "tunnel ZIP archive")
			if !ok {
				return true
			}
			params := map[string]any{"revision": revision, "hash": hashUpload(data)}
			if parts[2] == "preview" {
				s.startTask(w, r, "tunnel.archive.preview", id, params, func(_ context.Context, _ *tasks.Run) (map[string]any, error) {
					return manager.PreviewConfigurationArchive(id, revision, data)
				})
				return true
			}
			q := r.URL.Query()
			restoreConfig, restoreCredentials := q.Get("configuration") == "true", q.Get("credentials") == "true"
			if q.Get("confirm") != "true" {
				errorResponse(w, tunnel.ErrInvalidInput)
				return true
			}
			params["archiveHash"], params["configuration"], params["credentials"] = q.Get("archiveHash"), restoreConfig, restoreCredentials
			s.startTask(w, r, "tunnel.archive.restore", id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.RestoreConfigurationArchive(ctx, run, id, revision, data, q.Get("archiveHash"), restoreConfig, restoreCredentials)
			})
			return true
		}
	}
	if len(parts) == 3 && parts[1] == "token" && parts[2] == "import" && r.Method == http.MethodPost {
		var body struct {
			Revision     int64  `json:"revision"`
			Token        string `json:"token"`
			Protocol     string `json:"protocol"`
			ConfirmAdopt bool   `json:"confirmAdopt"`
		}
		if !decode(w, r, &body) {
			return true
		}
		if _, err := cloudflared.ParseTunnelToken(body.Token, id); err != nil {
			errorResponse(w, err)
			return true
		}
		params := map[string]any{"revision": body.Revision, "tokenHash": hashUpload([]byte(body.Token)), "protocol": body.Protocol, "confirmAdopt": body.ConfirmAdopt}
		s.startTask(w, r, "tunnel.token.import", id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return manager.ImportToken(ctx, run, id, body.Revision, body.Token, body.ConfirmAdopt, body.Protocol)
		})
		return true
	}
	if len(parts) >= 3 && parts[1] == "remote" && parts[2] == "configuration" {
		if len(parts) == 3 && r.Method == http.MethodPost {
			s.startTask(w, r, "tunnel.remote.refresh", id, map[string]string{"id": id}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.RemoteConfiguration(ctx, run, id)
			})
			return true
		}
		if len(parts) == 3 && r.Method == http.MethodPatch {
			var body tunnel.RemoteConfigurationPatch
			if !decode(w, r, &body) {
				return true
			}
			s.startTask(w, r, "tunnel.remote.configure", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.WriteRemoteConfiguration(ctx, run, id, body)
			})
			return true
		}
		if len(parts) == 4 && parts[3] == "verify" && r.Method == http.MethodPost {
			var body struct {
				AcceptDigest string `json:"acceptDigest"`
			}
			if !decode(w, r, &body) {
				return true
			}
			s.startTask(w, r, "tunnel.remote.verify", id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return manager.VerifyRemoteConfiguration(ctx, run, id, body.AcceptDigest)
			})
			return true
		}
	}
	return false
}
