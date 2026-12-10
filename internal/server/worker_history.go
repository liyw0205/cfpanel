package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/liyw0205/cfpanel/internal/apps"
)

func (s *Server) workerHistoryAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodGet || len(parts) < 5 || len(parts) > 7 || len(parts) == 7 && parts[6] != "download" {
		fail(w, 404, "not_found", "Worker 历史接口不存在")
		return
	}
	id, name := parts[1], parts[3]
	if len(parts) == 5 {
		items, err := s.App.Apps.WorkerHistory(id, name)
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]any{"items": items, "limit": apps.WorkerHistoryLimit})
		return
	}
	detail, err := s.App.Apps.ReadWorkerHistory(id, name, parts[5])
	if err != nil {
		errorResponse(w, err)
		return
	}
	if len(parts) == 6 {
		respond(w, http.StatusOK, detail)
		return
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	add := func(name string, data []byte) error {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0600)
		file, err := writer.CreateHeader(header)
		if err == nil {
			_, err = file.Write(data)
		}
		return err
	}
	modules := make([]map[string]string, 0, len(detail.Bundle.Modules))
	for _, module := range detail.Bundle.Modules {
		modules = append(modules, map[string]string{"name": module.Name, "type": module.Type})
		if err := add("modules/"+module.Name, module.Content); err != nil {
			errorResponse(w, err)
			return
		}
	}
	sourceMaps := []map[string]string{}
	if detail.Version != nil {
		for _, module := range detail.Version.SourceMaps {
			sourceMaps = append(sourceMaps, map[string]string{"name": module.Name, "type": module.Type})
			if err := add("sourcemaps/"+module.Name, module.Content); err != nil {
				errorResponse(w, err)
				return
			}
		}
	}
	excluded := []string{"secret values", "static asset files", "KV/D1/R2 data"}
	if detail.Deletion == nil {
		excluded = append(excluded, "domains and routes")
	}
	manifestFields := map[string]any{"schema": detail.Schema, "entry": detail.Entry, "scriptType": detail.ScriptType, "mainModule": detail.Bundle.MainModule, "modules": modules, "deletion": detail.Deletion, "excluded": excluded}
	if detail.Version != nil {
		manifestFields["version"] = map[string]any{"number": detail.Version.Number, "createdAt": detail.Version.CreatedAt}
		manifestFields["sourceMaps"] = sourceMaps
	}
	manifest, err := json.MarshalIndent(manifestFields, "", "  ")
	if err == nil {
		err = add("manifest.json", manifest)
	}
	if err == nil {
		err = add("settings.json", detail.Settings)
	}
	if err == nil && detail.Version != nil {
		err = add("version-metadata.json", detail.VersionMetadata)
		if err == nil {
			err = add("script-settings.json", detail.VersionScriptSettings)
		}
	}
	if err == nil && detail.Crons != nil {
		data, marshalErr := json.MarshalIndent(map[string]any{"triggers": map[string]any{"crons": *detail.Crons}}, "", "  ")
		err = marshalErr
		if err == nil {
			err = add("crons.json", data)
		}
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		errorResponse(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.zip"`, name, detail.ID))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buffer.Bytes())
}
