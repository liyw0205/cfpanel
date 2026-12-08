package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func d1MutationUpload(w http.ResponseWriter, r *http.Request) (apps.D1MutationRequest, []byte, bool) {
	var body apps.D1MutationRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		errorResponse(w, cloudflareapi.ErrD1Input)
		return body, nil, false
	}
	if media != "multipart/form-data" {
		ok := decodeLimit(w, r, &body, 7<<20)
		return body, nil, ok
	}
	r.Body = http.MaxBytesReader(w, r.Body, cloudflareapi.D1ImportLimit+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		errorResponse(w, cloudflareapi.ErrD1Input)
		return body, nil, false
	}
	var sql, request []byte
	valid := true
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			valid = false
			break
		}
		limit := int64(0)
		if part.FormName() == "request" && request == nil && part.FileName() == "" {
			limit = 16 << 10
		}
		if part.FormName() == "file" && sql == nil && part.FileName() != "" {
			limit = cloudflareapi.D1ImportLimit
		}
		if limit == 0 {
			part.Close()
			valid = false
			break
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		part.Close()
		if err != nil || int64(len(data)) > limit {
			valid = false
			break
		}
		if part.FormName() == "request" {
			request = data
		} else {
			sql = data
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(request))
	decoder.DisallowUnknownFields()
	var extra any
	if !valid || sql == nil || decoder.Decode(&body) != nil || decoder.Decode(&extra) != io.EOF || body.SQL != "" {
		errorResponse(w, cloudflareapi.ErrD1Input)
		return body, nil, false
	}
	return body, sql, true
}

func (s *Server) d1MutationAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, entryID, action := parts[1], parts[4], parts[6]
	if action == "resolve" {
		var request apps.D1ResolutionRequest
		if !decode(w, r, &request) {
			return
		}
		if request.Revision < 1 || !apps.ValidResourceEntryID(request.OperationID) || request.ConfirmName == "" {
			errorResponse(w, cloudflareapi.ErrD1Input)
			return
		}
		s.startTask(w, r, "apps.resources.d1.resolve", "account:"+id, map[string]any{"entryId": entryID, "request": request}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			if err := run.Phase("verifying_d1_sql", false); err != nil {
				return nil, err
			}
			if err := run.SnapshotResult(map[string]any{"entryId": entryID, "operationId": request.OperationID, "verifyRequired": true}); err != nil {
				return nil, err
			}
			return s.App.Apps.ResolveD1Mutation(ctx, id, entryID, request)
		})
		return
	}
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容操作正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	body, file, ok := d1MutationUpload(w, r)
	if !ok {
		return
	}
	input, err := apps.PrepareD1Mutation(body, file)
	if err != nil {
		errorResponse(w, err)
		return
	}
	if action == "preview" {
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		preview, err := s.App.Apps.PreviewD1Mutation(ctx, id, entryID, input)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, preview)
		return
	}
	if !apps.ValidFingerprint(body.Fingerprint) || !body.ConfirmImpact || body.ConfirmName == "" {
		errorResponse(w, cloudflareapi.ErrD1Input)
		return
	}
	// SQL and upload URLs stay in memory. The idempotency identity includes every confirmation.
	params := map[string]any{"entryId": entryID, "request": input.Request, "sha256": input.SHA256}
	s.startTask(w, r, "apps.resources.d1.execute", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := run.Deadline(deadline); err != nil {
			return nil, err
		}
		return s.App.Apps.MutateD1(ctx, id, entryID, input, run)
	})
}
