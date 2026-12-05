package server

import (
	"context"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func (s *Server) uploadLegacy(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, tunnel.LegacyUploadLimit+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, 400, "invalid_upload", "请选择配置文件夹")
		return
	}
	files := map[string][]byte{}
	total := 0
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(w, 400, "invalid_upload", "上传文件不完整或超过限制")
			return
		}
		_, disposition, headerErr := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		name := disposition["filename"]
		if headerErr != nil || part.FormName() != "files" || !tunnel.ValidLegacyUploadName(name) || files[name] != nil || len(files) >= tunnel.LegacyUploadFiles {
			_ = part.Close()
			fail(w, 400, "invalid_upload", "配置文件名无效、重复或文件过多")
			return
		}
		limit := 1 << 20
		if name == "cert.pem" || strings.HasSuffix(name, ".json") {
			limit = cloudflared.CredentialLimit
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(limit+1)))
		_ = part.Close()
		total += len(data)
		if err != nil || len(data) == 0 || len(data) > limit || total > tunnel.LegacyUploadLimit {
			fail(w, 413, "upload_too_large", "上传目录超过大小限制")
			return
		}
		files[name] = data
	}
	id, preview, err := s.App.Tunnels.StageLegacyUpload(files)
	if err != nil {
		fail(w, 400, "invalid_upload", err.Error())
		return
	}
	respond(w, 200, map[string]any{"uploadId": id, "preview": preview})
}

func (s *Server) importLegacyUpload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UploadID             string `json:"uploadId"`
		ID                   string `json:"id"`
		Fingerprint          string `json:"fingerprint"`
		ConfirmLegacyStopped bool   `json:"confirmLegacyStopped"`
	}
	if !decode(w, r, &body) {
		return
	}
	upload, err := hex.DecodeString(body.UploadID)
	fingerprint, fingerprintErr := hex.DecodeString(body.Fingerprint)
	if err != nil || len(upload) != 12 || strings.ToLower(body.UploadID) != body.UploadID || fingerprintErr != nil || len(fingerprint) != 32 || !cloudflared.ValidUUID(body.ID) || !body.ConfirmLegacyStopped {
		fail(w, 400, "invalid_input", "需要有效的上传目录、隧道与预览记录，并确认原服务已停止")
		return
	}
	s.startTask(w, r, "tunnel.migrate", body.ID, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return s.App.Tunnels.ImportUploadedLegacy(ctx, run, body.UploadID, body.ID, body.Fingerprint, body.ConfirmLegacyStopped)
	})
}
