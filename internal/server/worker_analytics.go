package server

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) workerAnalyticsAPI(w http.ResponseWriter, r *http.Request, id, name string) {
	window := r.URL.Query().Get("range")
	if window == "" {
		window = "24h"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := s.App.Apps.ReadWorkerAnalytics(ctx, id, name, window)
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, http.StatusOK, result)
}
