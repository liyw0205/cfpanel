package server

import (
	"context"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) queueConsumersAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method == http.MethodGet && (len(parts) == 4 && parts[3] == "consumer-targets" || len(parts) == 5 || len(parts) == 6) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		var result any
		var err error
		if len(parts) == 4 {
			result, err = s.App.Apps.ReadQueueConsumerTargets(ctx, parts[1], queueProvider(r), r.URL.Query().Get("type"))
		} else {
			consumerID := ""
			if len(parts) == 6 {
				consumerID = parts[5]
			}
			result, err = s.App.Apps.ReadQueueConsumers(ctx, parts[1], queueProvider(r), parts[3], consumerID)
		}
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, result)
		return
	}
	if r.Method != http.MethodPost || len(parts) != 5 && len(parts) != 7 || !cloudflareapi.ValidAccountID(parts[3]) {
		fail(w, 404, "not_found", "Queues consumer endpoint not found")
		return
	}
	action, consumerID := "create", ""
	if len(parts) == 7 {
		action, consumerID = parts[6], parts[5]
		if (action != "update" && action != "delete") || !cloudflareapi.ValidAccountID(consumerID) {
			fail(w, 404, "not_found", "Queues consumer endpoint not found")
			return
		}
	}
	var body apps.QueueConsumerRequest
	if !decode(w, r, &body) {
		return
	}
	if !apps.ValidQueueConsumerRequest(body, action) {
		fail(w, 400, "invalid_input", "请重新读取消费者配置，确认队列名称、影响和目标")
		return
	}
	s.startTask(w, r, "apps.queues.consumer."+action, "account:"+parts[1], body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		return s.App.Apps.WriteQueueConsumer(ctx, parts[1], parts[3], consumerID, action, body, run)
	})
}
