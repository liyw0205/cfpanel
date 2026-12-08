package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) d1ContentAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 7 || !apps.ValidResourceEntryID(parts[4]) {
		fail(w, 404, "not_found", "D1 内容接口不存在")
		return
	}
	id, entryID, action := parts[1], parts[4], parts[6]
	if r.Method == http.MethodPost && (action == "preview" || action == "apply" || action == "resolve") {
		s.d1MutationAPI(w, r, parts)
		return
	}
	if r.Method == http.MethodPost && action == "export" {
		var body apps.D1ExportRequest
		if !decode(w, r, &body) {
			return
		}
		if body.Revision < 1 || body.ConfirmName == "" || !body.ConfirmImpact || !body.Options.Valid() {
			errorResponse(w, cloudflareapi.ErrD1Input)
			return
		}
		var previous *apps.D1ExportRecord
		if body.ResumeTaskID != "" {
			task, err := s.App.Tasks.Get(body.ResumeTaskID)
			if err != nil {
				errorResponse(w, err)
				return
			}
			record, err := apps.D1ExportTaskRecord(task, id, entryID)
			if err != nil {
				errorResponse(w, err)
				return
			}
			previous = &record
		}
		s.startTask(w, r, "apps.resources.d1.export", "account:"+id, map[string]any{"entryId": entryID, "request": body}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			deadline, _ := ctx.Deadline()
			if err := run.Deadline(deadline); err != nil {
				return nil, err
			}
			return s.App.Apps.ExportD1(ctx, id, entryID, body, previous, run)
		})
		return
	}
	if r.Method != http.MethodGet || action != "tables" && action != "rows" && action != "download" {
		fail(w, 404, "not_found", "D1 内容操作不存在")
		return
	}
	query := r.URL.Query()
	revision, err := strconv.ParseInt(query.Get("revision"), 10, 64)
	offset := 0
	if value := query.Get("offset"); value != "" {
		var offsetErr error
		offset, offsetErr = strconv.Atoi(value)
		if offsetErr != nil {
			err = offsetErr
		}
	}
	if err != nil || revision < 1 || offset < 0 || offset > cloudflareapi.D1MaxOffset || action == "rows" && !cloudflareapi.ValidD1Table(query.Get("table")) {
		errorResponse(w, cloudflareapi.ErrD1Input)
		return
	}
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容读取或下载正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if action == "tables" {
		page, err := s.App.Apps.ListD1Tables(ctx, id, entryID, revision, offset)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, page)
		return
	}
	if action == "rows" {
		page, err := s.App.Apps.ReadD1Rows(ctx, id, entryID, revision, query.Get("table"), offset)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, page)
		return
	}
	task, err := s.App.Tasks.Get(query.Get("taskId"))
	if err != nil {
		errorResponse(w, err)
		return
	}
	record, err := apps.D1ExportTaskRecord(task, id, entryID)
	if err != nil {
		errorResponse(w, err)
		return
	}
	data, err := s.App.Apps.DownloadD1Export(ctx, id, entryID, revision, record)
	if err != nil {
		errorResponse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/sql; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Content-SHA256", fmt.Sprintf("%x", sha256.Sum256(data)))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="d1-%s.sql"`, record.Database.ID))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
