package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) queuesAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 4 && parts[3] == "consumer-targets" || len(parts) >= 5 && parts[4] == "consumers" {
		s.queueConsumersAPI(w, r, parts)
		return
	}
	if len(parts) >= 3 && r.Method == http.MethodPost {
		s.queueWriteAPI(w, r, parts)
		return
	}
	if r.Method == http.MethodGet && len(parts) == 4 && parts[3] == "operations" {
		file, err := s.App.Apps.ListQueueOperations(parts[1])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, file)
		return
	}
	if r.Method == http.MethodGet && len(parts) == 5 && parts[4] == "delete-preview" {
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		result, err := s.App.Apps.PreviewQueueDelete(ctx, parts[1], queueProvider(r), parts[3])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if r.Method != http.MethodGet || len(parts) < 3 || len(parts) > 4 {
		fail(w, 404, "not_found", "Queues endpoint not found")
		return
	}
	queueID := ""
	if len(parts) == 4 {
		queueID = parts[3]
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	result, err := s.App.Apps.ReadQueues(ctx, parts[1], r.URL.Query().Get("provider"), queueID)
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, 200, result)
}

func queueProvider(r *http.Request) string {
	if value := r.URL.Query().Get("provider"); value != "" {
		return value
	}
	return "workers"
}

func (s *Server) queueWriteAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[1]
	start := func(kind string, body any, action func(context.Context, *tasks.Run) (map[string]any, error)) {
		s.startTask(w, r, "apps.queues."+kind, "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
			defer cancel()
			return action(ctx, run)
		})
	}
	if len(parts) == 3 {
		var body apps.QueueCreateRequest
		if !decode(w, r, &body) {
			return
		}
		if !apps.ValidQueueCreateRequest(body) {
			fail(w, 400, "invalid_input", "请确认队列名称、区域和配置；创建时不能设置投递暂停")
			return
		}
		start("create", body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return s.App.Apps.CreateQueue(ctx, id, body, run)
		})
		return
	}
	if len(parts) == 5 && parts[3] == "operations" && parts[4] == "resolve" {
		var body apps.QueueResolution
		if !decode(w, r, &body) {
			return
		}
		if body.IntentID == "" || body.ConfirmName == "" || body.CandidateID != "" && (!cloudflareapi.ValidAccountID(body.CandidateID) || body.Abandon) {
			fail(w, 400, "invalid_input", "请确认队列操作与完整名称")
			return
		}
		start("resolve", body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("verifying_queue", false); err != nil {
				return nil, err
			}
			return s.App.Apps.ResolveQueueOperation(ctx, id, body)
		})
		return
	}
	if len(parts) == 5 && cloudflareapi.ValidAccountID(parts[3]) && (parts[4] == "update" || parts[4] == "delete") {
		var body apps.QueueUpdateRequest
		if !decode(w, r, &body) {
			return
		}
		if !apps.ValidQueueUpdateRequest(body) || parts[4] == "delete" && (!body.ConfirmDataLoss || body.Settings.DeliveryDelay != nil || body.Settings.DeliveryPaused != nil || body.Settings.MessageRetentionPeriod != nil) || parts[4] == "update" && body.Settings.DeliveryDelay == nil && body.Settings.DeliveryPaused == nil && body.Settings.MessageRetentionPeriod == nil {
			fail(w, 400, "invalid_input", "请重新读取队列配置并确认完整名称和变更")
			return
		}
		start(parts[4], body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if parts[4] == "update" {
				return s.App.Apps.UpdateQueue(ctx, id, parts[3], body, run)
			}
			return s.App.Apps.DeleteQueue(ctx, id, parts[3], body, run)
		})
		return
	}
	fail(w, 404, "not_found", "Queues endpoint not found")
}
