package server

import (
	"net/http"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func (s *Server) workerBundlePreview(w http.ResponseWriter, r *http.Request) {
	data, ok := singleFileUpload(w, r, cloudflareapi.MaxWorkerArchiveSize, "Worker ZIP")
	if !ok {
		return
	}
	bundle, err := cloudflareapi.ParseWorkerArchive(data)
	if err != nil {
		errorResponse(w, err)
		return
	}
	respond(w, http.StatusOK, bundle)
}
