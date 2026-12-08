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

func (s *Server) kvContentAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method == http.MethodPost && len(parts) == 7 && apps.ValidResourceEntryID(parts[4]) {
		s.kvMutationAPI(w, r, parts)
		return
	}
	if r.Method != http.MethodGet || len(parts) != 7 || !apps.ValidResourceEntryID(parts[4]) {
		fail(w, 404, "not_found", "KV 内容接口不存在")
		return
	}
	action, query := parts[6], r.URL.Query()
	if action != "keys" && action != "value" && action != "edit" && action != "download" && action != "export" {
		fail(w, 404, "not_found", "KV 内容操作不存在")
		return
	}
	revision, err := strconv.ParseInt(query.Get("revision"), 10, 64)
	if err != nil || revision < 1 || !cloudflareapi.ValidKVPrefix(query.Get("prefix")) || !cloudflareapi.ValidKVCursor(query.Get("cursor")) || (action == "value" || action == "edit" || action == "download") && !cloudflareapi.ValidKVKey(query.Get("key")) {
		errorResponse(w, cloudflareapi.ErrKVInput)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if action == "keys" {
		page, err := s.App.Apps.ListKVKeys(ctx, parts[1], parts[4], revision, query.Get("prefix"), query.Get("cursor"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, page)
		return
	}
	// Bound in-memory value/archive work across all sessions without blocking ordinary panel requests.
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容读取或导出正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	if action == "edit" {
		value, err := s.App.Apps.ReadKVEditor(ctx, parts[1], parts[4], revision, query.Get("key"))
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, value)
		return
	}
	var data []byte
	filename, contentType := "kv-value.bin", "application/octet-stream"
	if action == "export" {
		data, err = s.App.Apps.ExportKV(ctx, parts[1], parts[4], revision, query.Get("prefix"))
		filename, contentType = "kv-"+parts[4]+".zip", "application/zip"
	} else {
		var value cloudflareapi.KVValue
		value, err = s.App.Apps.ReadKVValue(ctx, parts[1], parts[4], revision, query.Get("key"))
		if err == nil && action == "value" {
			respond(w, 200, apps.PreviewKVValue(value))
			return
		}
		data = value.Data
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			fail(w, 504, "resource_content_timeout", "KV 读取超时，请缩小导出前缀范围后重试；未生成不完整文件")
		} else {
			errorResponse(w, err)
		}
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
