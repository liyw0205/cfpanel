package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) workerHistoryAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 5 && r.Method == http.MethodPost {
		var body apps.WorkerConfigurationRequest
		if !decode(w, r, &body) {
			return
		}
		id, name := parts[1], parts[3]
		if body.ConfirmName != name || body.Revision < 1 {
			fail(w, 400, "invalid_input", "请确认完整名称及当前管理记录")
			return
		}
		s.startTask(w, r, "apps.worker.history.save", "account:"+id, body, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			return s.App.Apps.SaveWorkerConfiguration(ctx, id, name, body, run)
		})
		return
	}
	if r.Method != http.MethodGet || len(parts) < 5 || len(parts) > 7 || len(parts) == 7 && parts[6] != "download" && parts[6] != "preview" {
		fail(w, 404, "not_found", "Worker 历史接口不存在")
		return
	}
	id, name := parts[1], parts[3]
	if len(parts) == 7 && parts[6] == "preview" {
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		preview, err := s.App.Apps.PreviewWorkerConfiguration(ctx, id, name, parts[5])
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, http.StatusOK, preview)
		return
	}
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
	if detail.Deletion == nil && detail.Configuration == nil {
		excluded = append(excluded, "domains and routes")
	}
	manifestFields := map[string]any{"schema": detail.Schema, "entry": detail.Entry, "scriptType": detail.ScriptType, "mainModule": detail.Bundle.MainModule, "modules": modules, "deletion": detail.Deletion, "excluded": excluded}
	if detail.Version != nil {
		manifestFields["version"] = map[string]any{"number": detail.Version.Number, "createdAt": detail.Version.CreatedAt}
		manifestFields["sourceMaps"] = sourceMaps
	}
	if detail.Configuration != nil {
		manifestFields["configuration"] = map[string]any{"workerFingerprint": detail.Configuration.WorkerFingerprint, "contentFingerprint": detail.Configuration.ContentFingerprint, "routing": "routing.json", "crons": "cron-state.json"}
		manifestFields["excluded"] = append(excluded, "unrecognized remote fields")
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
	if err == nil && detail.Configuration != nil {
		for _, item := range []struct {
			name string
			data any
		}{{"routing.json", detail.Configuration.Routing}, {"cron-state.json", detail.Configuration.Crons}} {
			data, marshalErr := json.MarshalIndent(item.data, "", "  ")
			err = marshalErr
			if err == nil {
				err = add(item.name, data)
			}
			if err != nil {
				break
			}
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
