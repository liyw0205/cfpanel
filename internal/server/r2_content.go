package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func (s *Server) r2ContentAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method == http.MethodPost && len(parts) == 7 && apps.ValidResourceEntryID(parts[4]) {
		s.r2MutationAPI(w, r, parts)
		return
	}
	if r.Method != http.MethodGet || len(parts) != 7 || !apps.ValidResourceEntryID(parts[4]) {
		fail(w, 404, "not_found", "R2 内容接口不存在")
		return
	}
	action, query := parts[6], r.URL.Query()
	if action != "objects" && action != "value" && action != "download" && action != "export" {
		fail(w, 404, "not_found", "R2 内容操作不存在")
		return
	}
	revision, err := strconv.ParseInt(query.Get("revision"), 10, 64)
	if err != nil || revision < 1 || !cloudflareapi.ValidR2Prefix(query.Get("prefix")) || !cloudflareapi.ValidR2Cursor(query.Get("cursor")) || (action == "value" || action == "download") && !cloudflareapi.ValidR2Key(query.Get("key")) {
		errorResponse(w, cloudflareapi.ErrR2Input)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if action == "objects" {
		page, err := s.App.Apps.ListR2Objects(ctx, parts[1], parts[4], revision, query.Get("prefix"), query.Get("cursor"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, page)
		return
	}
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容读取或导出正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	var data []byte
	filename, contentType := "r2-object.bin", "application/octet-stream"
	if action == "export" {
		data, err = s.App.Apps.ExportR2(ctx, parts[1], parts[4], revision, query.Get("prefix"))
		filename, contentType = "r2-"+parts[4]+".zip", "application/zip"
	} else {
		var object cloudflareapi.R2Object
		object, data, err = s.App.Apps.ReadR2Object(ctx, parts[1], parts[4], revision, query.Get("key"))
		if err == nil && action == "value" {
			respond(w, 200, map[string]any{"object": object, "value": apps.PreviewKVValue(cloudflareapi.KVValue{Data: data})})
			return
		}
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			fail(w, 504, "resource_content_timeout", "R2 读取超时，请缩小导出前缀范围后重试；未生成不完整文件")
		} else {
			errorResponse(w, err)
		}
		return
	}
	// Stored HTTP metadata must not become executable panel response headers.
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
