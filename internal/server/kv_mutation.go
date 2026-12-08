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
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func kvMutationUpload(w http.ResponseWriter, r *http.Request) (apps.KVMutationRequest, []byte, bool) {
	var body apps.KVMutationRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		fail(w, 400, "invalid_input", "KV 请求类型无效")
		return body, nil, false
	}
	if media != "multipart/form-data" {
		ok := decodeLimit(w, r, &body, 96<<20)
		return body, nil, ok
	}
	r.Body = http.MaxBytesReader(w, r.Body, 73<<20)
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, 400, "invalid_input", "KV 导入请求无效")
		return body, nil, false
	}
	var archive, request []byte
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
		switch part.FormName() {
		case "request":
			if request == nil && part.FileName() == "" {
				limit = 64 << 10
			}
		case "file":
			if archive == nil && part.FileName() != "" {
				limit = 72 << 20
			}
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
			archive = data
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(request))
	decoder.DisallowUnknownFields()
	var extra any
	if !valid || archive == nil || decoder.Decode(&body) != nil || decoder.Decode(&extra) != io.EOF || body.Mode != "import" {
		fail(w, 400, "invalid_input", "请选择 CFPanel KV 导出 ZIP 并提交导入参数")
		return body, nil, false
	}
	return body, archive, true
}

func (s *Server) kvMutationAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, entryID, action := parts[1], parts[4], parts[6]
	if action == "resolve" {
		var request apps.KVResolutionRequest
		if !decode(w, r, &request) {
			return
		}
		if request.Revision < 1 || !apps.ValidResourceEntryID(request.OperationID) || request.ConfirmName == "" {
			fail(w, 400, "invalid_input", "请确认资源名称和待核验操作")
			return
		}
		s.startTask(w, r, "apps.resources.kv.resolve", "account:"+id, map[string]any{"entryId": entryID, "request": request}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := run.Phase("verifying_kv_data", false); err != nil {
				return nil, err
			}
			return s.App.Apps.ResolveKVMutation(ctx, id, entryID, request)
		})
		return
	}
	if action != "preview" && action != "apply" {
		fail(w, 404, "not_found", "KV 变更接口不存在")
		return
	}
	if !s.resourceContentMu.TryLock() {
		fail(w, 429, "resource_content_busy", "已有资源内容操作正在进行，请稍后重试")
		return
	}
	defer s.resourceContentMu.Unlock()
	body, archive, ok := kvMutationUpload(w, r)
	if !ok {
		return
	}
	input, err := apps.PrepareKVMutation(body, archive, time.Now())
	if err != nil {
		errorResponse(w, err)
		return
	}
	if action == "preview" {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		preview, err := s.App.Apps.PreviewKVMutation(ctx, id, entryID, input)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, preview)
		return
	}
	if !apps.ValidFingerprint(body.Fingerprint) || !body.ConfirmDataLoss || body.ConfirmName == "" {
		fail(w, 400, "invalid_input", "请先预览并确认名称及数据变更")
		return
	}
	// Values, metadata and uploaded archives remain only in this task's memory closure.
	serialized, _ := json.Marshal(struct {
		Request apps.KVMutationRequest
		Hash    string
	}{body, input.SHA256})
	params := map[string]any{"entryId": entryID, "mode": body.Mode, "requestSha256": fmt.Sprintf("%x", sha256.Sum256(serialized))}
	s.startTask(w, r, "apps.resources.kv."+body.Mode, "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return s.App.Apps.MutateKV(ctx, id, entryID, input, run)
	})
}
