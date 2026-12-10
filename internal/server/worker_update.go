package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerUpdateAPI(w http.ResponseWriter, r *http.Request, id, name, action string) {
	if action == "edit" && r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		mode := r.URL.Query().Get("mode")
		if mode != "" && mode != "version" {
			fail(w, 400, "invalid_input", "Worker 编辑模式无效")
			return
		}
		var state apps.WorkerEditor
		var err error
		if mode == "version" {
			state, err = s.App.Apps.ReadWorkerVersionEditor(ctx, id, name)
		} else {
			state, err = s.App.Apps.ReadWorkerEditor(ctx, id, name)
		}
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, state)
		return
	}
	if action != "update" || r.Method != http.MethodPost {
		fail(w, 404, "not_found", "Worker 更新接口不存在")
		return
	}
	var body apps.WorkerUpdateRequest
	if !decodeLimit(w, r, &body, 200<<20) {
		return
	}
	if body.ConfirmName != name || body.Revision < 1 || !apps.ValidFingerprint(body.Fingerprint) || apps.ValidateWorkerUpdateRequest(body) != nil {
		fail(w, 400, "invalid_input", "请确认名称、最新配置及代码或配置更改；兼容日期须有效，标记最多 32 项且不能重复")
		return
	}
	// Only the combined request hash enters task identity; source and secret values never enter logs.
	serialized, err := json.Marshal(body)
	if err != nil {
		fail(w, 400, "invalid_input", "Worker 更新参数无效")
		return
	}
	params := map[string]any{"name": name, "requestSha256": fmt.Sprintf("%x", sha256.Sum256(serialized))}
	s.startTask(w, r, "apps.worker.update", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		record, err := s.App.Apps.UpdateWorker(ctx, id, name, body, run)
		if err != nil {
			var partial *tasks.PartialError
			if errors.As(err, &partial) {
				return partial.Result, err
			}
			return map[string]any{"profileId": id, "name": name}, err
		}
		result := map[string]any{"profileId": id, "name": name, "revision": record.Revision, "versionId": record.Update.ResultVersionID, "deploymentId": record.Update.ResultDeploymentID, "snapshotId": run.ID(), "settingsVerified": true, "sourceVerified": true, "assetsAccepted": body.Assets != nil}
		if record.Update.LiveExports != nil {
			result["durableObjectClasses"] = record.Update.LiveExports.AddedClasses
			result["liveExportsPreserved"] = true
			result["liveExports"] = record.Update.LiveExports.Exports
			result["liveNamespaces"] = record.Update.LiveExports.Namespaces
			result["exportsReconciliation"] = record.Update.LiveExports.Reconciliation
		}
		return result, nil
	})
}
