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

func (s *Server) workerAssetsPreview(w http.ResponseWriter, r *http.Request) {
	data, ok := singleFileUpload(w, r, cloudflareapi.MaxPagesArtifactSize, "Worker 资源 ZIP")
	if !ok {
		return
	}
	artifact, err := cloudflareapi.ParsePagesArchive(data, r.URL.Query().Get("root"))
	if err == nil {
		err = cloudflareapi.ValidateWorkerAssetFiles(artifact)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_input", cloudflareapi.ErrWorkerAssets.Error())
		return
	}
	respond(w, http.StatusOK, artifact)
}
