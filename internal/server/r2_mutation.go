package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func r2MutationUpload(w http.ResponseWriter, r *http.Request) (apps.R2MutationRequest, []byte, bool) {
	var body apps.R2MutationRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		errorResponse(w, cloudflareapi.ErrR2Input)
		return body, nil, false
	}
	if media != "multipart/form-data" {
		ok := decodeLimit(w, r, &body, 64<<10)
		return body, nil, ok
	}
	r.Body = http.MaxBytesReader(w, r.Body, 81<<20)
	reader, err := r.MultipartReader()
	if err != nil {
		errorResponse(w, cloudflareapi.ErrR2Input)
		return body, nil, false
	}
	var file, request []byte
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
			limit = 64 << 10
		}
		if part.FormName() == "file" && file == nil && part.FileName() != "" {
			limit = 80 << 20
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
			file = data
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(request))
	decoder.DisallowUnknownFields()
	var extra any
	if !valid || file == nil || decoder.Decode(&body) != nil || decoder.Decode(&extra) != io.EOF || body.Mode != "write" && body.Mode != "import" {
		errorResponse(w, cloudflareapi.ErrR2Input)
		return body, nil, false
	}
	return body, file, true
}

func (s *Server) r2MutationAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, entryID, action := parts[1], parts[4], parts[6]
	if action == "resolve" {
		var request apps.R2ResolutionRequest
		if !decode(w, r, &request) {
			return
		}
		if request.Revision < 1 || !apps.ValidResourceEntryID(request.OperationID) || request.ConfirmName == "" {
			errorResponse(w, cloudflareapi.ErrR2Input)
			return
		}
		s.startTask(w, r, "apps.resources.r2.resolve", "account:"+id, map[string]any{"entryId": entryID, "request": request}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			if err := run.Phase("verifying_r2_objects", false); err != nil {
				return nil, err
			}
			return s.App.Apps.ResolveR2Mutation(ctx, id, entryID, request)
		})
		return
	}
	if action != "preview" && action != "apply" {
		fail(w, 404, "not_found", "R2 变更接口不存在")
		return
	}
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容操作正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	body, file, ok := r2MutationUpload(w, r)
	if !ok {
		return
	}
	input, err := apps.PrepareR2Mutation(body, file)
	if err != nil {
		errorResponse(w, err)
		return
	}
	if action == "preview" {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		preview, err := s.App.Apps.PreviewR2Mutation(ctx, id, entryID, input)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, preview)
		return
	}
	if !apps.ValidFingerprint(body.Fingerprint) || !body.ConfirmImpact || body.ConfirmName == "" {
		errorResponse(w, cloudflareapi.ErrR2Input)
		return
	}
	raw, _ := json.Marshal(struct {
		Request apps.R2MutationRequest
		Hash    string
	}{body, input.SHA256})
	params := map[string]any{"entryId": entryID, "mode": body.Mode, "requestSha256": fmt.Sprintf("%x", sha256.Sum256(raw))}
	s.startTask(w, r, "apps.resources.r2."+body.Mode, "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := run.Deadline(deadline); err != nil {
			return nil, err
		}
		return s.App.Apps.MutateR2(ctx, id, entryID, input, run)
	})
}
