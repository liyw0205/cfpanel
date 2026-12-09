package server

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) queuesAPI(w http.ResponseWriter, r *http.Request, parts []string) {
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
