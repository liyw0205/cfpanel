package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) createWorkerAPI(w http.ResponseWriter, r *http.Request, id string) {
	if s.App.Accounts.Account(id) == nil {
		fail(w, 404, "not_found", "账号不存在")
		return
	}
	var body struct {
		Name                 string                                   `json:"name"`
		ConfirmName          string                                   `json:"confirmName"`
		Source               string                                   `json:"source"`
		Bundle               *cloudflareapi.WorkerBundle              `json:"bundle,omitempty"`
		CompatibilityDate    string                                   `json:"compatibilityDate"`
		CompatibilityFlags   []string                                 `json:"compatibilityFlags"`
		Bindings             []cloudflareapi.UploadBinding            `json:"bindings"`
		Assets               *cloudflareapi.WorkerAssets              `json:"assets,omitempty"`
		SourceBuildID        string                                   `json:"sourceBuildId,omitempty"`
		DurableObjectClasses []cloudflareapi.WorkerDurableObjectClass `json:"durableObjectClasses,omitempty"`
	}
	if !decodeLimit(w, r, &body, 200<<20) {
		return
	}
	if body.Bundle != nil {
		if body.Source != "" || cloudflareapi.ValidateWorkerBundle(*body.Bundle) != nil {
			fail(w, 400, "invalid_input", cloudflareapi.ErrWorkerBundle.Error())
			return
		}
		body.Source = cloudflareapi.WorkerBundleEntry(*body.Bundle)
	}
	if body.SourceBuildID != "" && body.Bundle == nil {
		errorResponse(w, apps.ErrBuildSource)
		return
	}
	if body.ConfirmName != body.Name || cloudflareapi.ValidateWorkerUpload(body.Name, body.Source, body.CompatibilityDate, body.CompatibilityFlags, body.Bindings) != nil {
		fail(w, 400, "invalid_input", "请确认 Worker 名称，并检查 JavaScript、兼容日期和绑定配置")
		return
	}
	if body.Assets != nil {
		if cloudflareapi.ValidateWorkerAssets(*body.Assets) != nil {
			fail(w, http.StatusBadRequest, "invalid_input", cloudflareapi.ErrWorkerAssets.Error())
			return
		}
		for _, binding := range body.Bindings {
			if binding.Name == body.Assets.Binding {
				fail(w, http.StatusBadRequest, "invalid_input", "静态资源绑定名称与变量或资源绑定重复")
				return
			}
		}
	}
	assetsBinding := ""
	if body.Assets != nil {
		assetsBinding = body.Assets.Binding
	}
	if len(body.DurableObjectClasses) > 0 {
		if cloudflareapi.ValidateWorkerDurableObjectClasses(body.DurableObjectClasses, body.Bindings, assetsBinding) != nil {
			fail(w, http.StatusBadRequest, "invalid_input", cloudflareapi.ErrWorkerDurableObjectClass.Error())
			return
		}
		if body.Bundle == nil {
			bundle := cloudflareapi.SingleWorkerBundle("index.js", body.Source)
			body.Bundle = &bundle
		}
	}
	sourceHash := sha256.Sum256([]byte(body.Source))
	bindingsForLog := make([]map[string]any, 0, len(body.Bindings))
	for _, binding := range body.Bindings {
		valueHash := sha256.Sum256([]byte(binding.Value))
		item := map[string]any{"name": binding.Name, "type": binding.Type, "valueSha256": hex.EncodeToString(valueHash[:]), "resource": binding.Resource, "jurisdiction": binding.Jurisdiction}
		if binding.Type == "service" {
			item["service"] = binding.Service
			item["entrypoint"] = binding.Entrypoint
		}
		if binding.Type == "queue" {
			item["queueName"], item["queueId"] = binding.QueueName, binding.QueueID
			if binding.DeliveryDelay != nil {
				item["deliveryDelay"] = *binding.DeliveryDelay
			}
		}
		if binding.Type == "durable_object_namespace" {
			item["namespaceId"] = binding.NamespaceID
			item["className"] = binding.ClassName
			item["scriptName"] = binding.ScriptName
		}
		bindingsForLog = append(bindingsForLog, item)
	}
	params := map[string]any{"name": body.Name, "sourceSha256": hex.EncodeToString(sourceHash[:]), "compatibilityDate": body.CompatibilityDate, "compatibilityFlags": body.CompatibilityFlags, "bindings": bindingsForLog}
	params["sourceBuildId"] = body.SourceBuildID
	if len(body.DurableObjectClasses) > 0 {
		params["durableObjectClasses"] = body.DurableObjectClasses
	}
	if body.Bundle != nil {
		params["bundleSha256"] = cloudflareapi.WorkerBundleHash(*body.Bundle)
	}
	if body.Assets != nil {
		params["assets"] = cloudflareapi.SummarizeWorkerAssets(*body.Assets)
	}
	s.startTask(w, r, "apps.worker.create", "account:"+id, params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if err := run.Phase("checking_worker_name", true); err != nil {
			return nil, err
		}
		var record apps.Record
		var err error
		if len(body.DurableObjectClasses) > 0 {
			record, err = s.App.Apps.CreateWorkerBundleWithDurableObjects(ctx, id, body.Name, *body.Bundle, body.CompatibilityDate, body.CompatibilityFlags, body.Bindings, body.Assets, body.DurableObjectClasses, run.ID(), run, body.SourceBuildID)
		} else if body.Assets != nil {
			bundle := body.Bundle
			if bundle == nil {
				value := cloudflareapi.SingleWorkerBundle("index.js", body.Source)
				bundle = &value
			}
			record, err = s.App.Apps.CreateWorkerBundleWithAssets(ctx, id, body.Name, *bundle, body.CompatibilityDate, body.CompatibilityFlags, body.Bindings, *body.Assets, run.ID(), run, body.SourceBuildID)
		} else if body.Bundle != nil {
			record, err = s.App.Apps.CreateWorkerBundle(ctx, id, body.Name, *body.Bundle, body.CompatibilityDate, body.CompatibilityFlags, body.Bindings, run.ID(), run, body.SourceBuildID)
		} else {
			record, err = s.App.Apps.CreateWorker(ctx, id, body.Name, body.Source, body.CompatibilityDate, body.CompatibilityFlags, body.Bindings, run.ID(), run)
		}
		if err != nil {
			var partial *tasks.PartialError
			if errors.As(err, &partial) {
				return partial.Result, err
			}
			return map[string]any{"profileId": id, "name": body.Name}, err
		}
		result := map[string]any{"profileId": id, "name": body.Name, "ownership": record.Ownership, "revision": record.Revision, "workerListed": true, "settingsVerified": true, "sourceVerified": true, "assetsAccepted": body.Assets != nil}
		if len(body.DurableObjectClasses) > 0 {
			result["durableObjectClasses"] = body.DurableObjectClasses
			result["exportsReconciliation"] = record.Intent.ExportsReconciliation
			result["durableObjectsVerified"] = true
		}
		return result, nil
	})
}

func (s *Server) workerAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id, name := parts[1], parts[3]
	if s.App.Accounts.Account(id) == nil || !cloudflareapi.ValidWorkerName(name) {
		fail(w, 404, "not_found", "应用或账号不存在")
		return
	}
	if len(parts) >= 5 && parts[4] == "domains" {
		s.workerDomainsAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "access" {
		s.workerAccessAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "routing" {
		s.workerRoutingAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "crons" {
		s.workerCronsAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "deletion" {
		s.workerDeleteAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "history" {
		s.workerHistoryAPI(w, r, parts)
		return
	}
	if len(parts) >= 5 && parts[4] == "deployments" {
		s.workerDeploymentsAPI(w, r, parts)
		return
	}
	if len(parts) == 5 && parts[4] == "analytics" && r.Method == http.MethodGet {
		s.workerAnalyticsAPI(w, r, id, name)
		return
	}
	if len(parts) == 5 && (parts[4] == "edit" || parts[4] == "update") {
		s.workerUpdateAPI(w, r, id, name, parts[4])
		return
	}
	if len(parts) == 4 && r.Method == http.MethodGet {
		result, err := s.App.Apps.CachedWorker(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if len(parts) == 5 && parts[4] == "forget" && r.Method == http.MethodPost {
		var body struct {
			ConfirmName string `json:"confirmName"`
			Revision    int64  `json:"revision"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ConfirmName != name || body.Revision < 1 {
			fail(w, 400, "invalid_input", "请确认完整名称及当前管理记录")
			return
		}
		s.startTask(w, r, "apps.worker.forget", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("releasing_worker_reference", false); err != nil {
				return nil, err
			}
			err := s.App.Apps.ForgetWorker(ctx, id, name, body.Revision)
			return map[string]any{"profileId": id, "name": name, "remoteChanged": false}, err
		})
		return
	}
	if len(parts) == 5 && parts[4] == "refresh" && r.Method == http.MethodPost {
		var body struct {
			Automatic bool `json:"automatic"`
		}
		if !decode(w, r, &body) {
			return
		}
		s.startDNSRefresh(w, r, body.Automatic, "apps.worker.refresh", "account:"+id, map[string]any{"name": name, "automatic": body.Automatic}, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("reading_worker_settings", true); err != nil {
				return nil, err
			}
			_, err := s.App.Apps.RefreshWorker(ctx, id, name)
			return map[string]any{"profileId": id, "name": name}, err
		})
		return
	}
	if len(parts) == 5 && parts[4] == "adopt" && r.Method == http.MethodPost {
		var body struct {
			ConfirmName string `json:"confirmName"`
			Fingerprint string `json:"fingerprint"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ConfirmName != name || !apps.ValidFingerprint(body.Fingerprint) {
			fail(w, 400, "invalid_input", "请确认完整 Worker 名称，并先读取当前配置")
			return
		}
		s.startTask(w, r, "apps.worker.adopt", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err := run.Phase("adopting_worker", false); err != nil {
				return nil, err
			}
			record, err := s.App.Apps.AdoptWorker(ctx, id, name, body.Fingerprint)
			if err != nil {
				return map[string]any{"profileId": id, "name": name}, err
			}
			return map[string]any{"profileId": id, "name": name, "ownership": record.Ownership, "revision": record.Revision, "remoteChanged": false}, nil
		})
		return
	}
	fail(w, 404, "not_found", "Worker 管理接口不存在")
}
