package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (s *Server) backupsAPI(w http.ResponseWriter, r *http.Request) {
	a := s.App
	switch {
	case r.URL.Path == "/api/backups" && r.Method == "GET":
		items, err := a.Backups.List()
		if err != nil {
			errorResponse(w, err)
			return
		}
		respond(w, 200, map[string]any{"items": items, "limit": backup.Limit})
	case r.URL.Path == "/api/backups" && r.Method == "POST":
		s.startTask(w, r, "backup.create", "backups", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			if err := run.Phase("packing_backup", false); err != nil {
				return nil, err
			}
			files, err := backup.Collect(a.Store)
			if err != nil {
				return nil, err
			}
			data, err := backup.Pack(files, a.Version)
			if err != nil {
				return nil, err
			}
			if _, err := a.ValidateBackup(data); err != nil {
				return nil, err
			}
			item, err := a.Backups.Save(data)
			return map[string]any{"backup": item}, err
		})
	case r.URL.Path == "/api/backups/upload" && r.Method == "POST":
		data, ok := backupUpload(w, r)
		if !ok {
			return
		}
		s.acceptBackup(w, r, data, r.URL.Query().Get("restore") == "true")
	case r.URL.Path == "/api/backups/import" && r.Method == "POST":
		var body struct {
			Path    string `json:"path"`
			Restore bool   `json:"restore"`
			Confirm bool   `json:"confirm"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.Restore && !body.Confirm {
			fail(w, 400, "invalid_input", "explicit restore confirmation required")
			return
		}
		data, err := localBackup(body.Path)
		if err != nil {
			fail(w, 400, "invalid_backup", "本地备份不可读取或不是有效 ZIP 文件")
			return
		}
		s.acceptBackup(w, r, data, body.Restore)
	case r.URL.Path == "/api/backups/browse" && r.Method == "GET":
		listing, err := listDirectories(r.URL.Query().Get("path"))
		if err != nil {
			fail(w, 400, "directory_unavailable", "目录不可访问")
			return
		}
		f, err := os.Open(listing.Path)
		if err != nil {
			fail(w, 400, "directory_unavailable", "目录不可访问")
			return
		}
		entries, err := f.ReadDir(4096)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			fail(w, 400, "directory_unavailable", "目录不可访问")
			return
		}
		files := []directoryEntry{}
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(entry.Name()), ".zip") {
				files = append(files, directoryEntry{Name: entry.Name(), Path: filepath.Join(listing.Path, entry.Name())})
			}
		}
		respond(w, 200, map[string]any{"path": listing.Path, "parent": listing.Parent, "roots": listing.Roots, "items": listing.Items, "files": files, "truncated": listing.Truncated})
	default:
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/backups/"), "/")
		if len(parts) == 2 && parts[1] == "download" && r.Method == "GET" {
			data, err := a.Backups.Read(parts[0])
			if err != nil {
				errorResponse(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "cfpanel-" + parts[0] + ".zip"}))
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(data)
			return
		}
		if len(parts) == 2 && parts[1] == "restore" && r.Method == "POST" {
			var body struct {
				Confirm bool `json:"confirm"`
			}
			if !decode(w, r, &body) {
				return
			}
			if !body.Confirm {
				fail(w, 400, "invalid_input", "explicit restore confirmation required")
				return
			}
			data, err := a.Backups.Read(parts[0])
			if err != nil {
				errorResponse(w, err)
				return
			}
			s.acceptBackup(w, r, data, true)
			return
		}
		if len(parts) == 1 && r.Method == "DELETE" {
			if a.Tasks.Busy("backups") {
				errorResponse(w, tasks.ErrBusy)
				return
			}
			if err := a.Backups.Delete(parts[0]); err != nil {
				errorResponse(w, err)
				return
			}
			respond(w, 200, map[string]bool{"deleted": true})
			return
		}
		fail(w, 404, "not_found", "backup endpoint not found")
	}
}

func (s *Server) acceptBackup(w http.ResponseWriter, r *http.Request, data []byte, restore bool) {
	if restore && r.URL.Path == "/api/backups/upload" && r.URL.Query().Get("confirm") != "true" {
		fail(w, 400, "invalid_input", "explicit restore confirmation required")
		return
	}
	if _, err := s.App.ValidateBackup(data); err != nil {
		errorResponse(w, backup.ErrInvalid)
		return
	}
	hash := sha256.Sum256(data)
	kind := "backup.upload"
	if restore {
		kind = "backup.restore"
	}
	s.startTask(w, r, kind, "backups", hex.EncodeToString(hash[:]), func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		if err := run.Phase("saving_backup", false); err != nil {
			return nil, err
		}
		if restore {
			if err := run.Phase("restoring_backup", false); err != nil {
				return nil, err
			}
			err := s.App.RestoreBackup(ctx, data)
			return map[string]any{"restored": err == nil, "tokenPreserved": true, "tunnelsStopped": true}, err
		}
		item, err := s.App.Backups.Save(data)
		return map[string]any{"backup": item}, err
	})
}

func backupUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxSize+(16<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, 415, "content_type", "multipart/form-data required")
		return nil, false
	}
	part, err := reader.NextPart()
	if err != nil {
		fail(w, 400, "invalid_backup", "请选择一个 ZIP 备份")
		return nil, false
	}
	defer part.Close()
	if part.FormName() != "file" || !strings.EqualFold(filepath.Ext(part.FileName()), ".zip") {
		fail(w, 400, "invalid_backup", "请选择一个 ZIP 备份")
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(part, backup.MaxSize+1))
	if err != nil || int64(len(data)) > backup.MaxSize {
		fail(w, 413, "upload_too_large", "ZIP 文件不能超过 32 MiB")
		return nil, false
	}
	if _, err := reader.NextPart(); err != io.EOF {
		fail(w, 400, "invalid_backup", "仅支持一个 ZIP 文件")
		return nil, false
	}
	return data, true
}

func localBackup(raw string) ([]byte, error) {
	if len(raw) > 4096 || !filepath.IsAbs(raw) || !strings.EqualFold(filepath.Ext(raw), ".zip") || strings.ContainsRune(raw, 0) {
		return nil, backup.ErrInvalid
	}
	dir, err := localDirectory(filepath.Dir(raw))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, filepath.Base(raw))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > backup.MaxSize {
		return nil, backup.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, backup.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, backup.MaxSize+1))
	if int64(len(data)) > backup.MaxSize {
		return nil, backup.ErrInvalid
	}
	return data, err
}
