package tunnel

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const LegacyUploadLimit = 2 << 20
const LegacyUploadFiles = 128

func ValidLegacyUploadName(name string) bool {
	if name == "" || len(name) > 255 || strings.ContainsAny(name, "/\\:*?\"<>|\x00\r\n") || name == "." || name == ".." {
		return false
	}
	if name == "cert.pem" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".json" {
		return cloudflared.ValidUUID(strings.TrimSuffix(name, ext))
	}
	return ext == ".yml" || ext == ".yaml"
}

func uploadedCredentialPath(dir, raw, id string) (string, error) {
	// Absolute paths in a copied config belong to the source host, never this host.
	name := filepath.Base(strings.ReplaceAll(raw, `\`, "/"))
	if raw != "" && name != id+".json" {
		return "", errors.New("上传配置的凭据文件名必须与隧道 UUID 匹配")
	}
	return filepath.Join(dir, id+".json"), nil
}

func (m *Manager) legacyUploadPath(id string) (string, error) {
	b, err := hex.DecodeString(id)
	if err != nil || len(b) != 12 || strings.ToLower(id) != id {
		return "", ErrInvalidInput
	}
	return filepath.Join("uploads", "migration", id), nil
}

func (m *Manager) StageLegacyUpload(files map[string][]byte) (string, LegacyPreview, error) {
	m.uploadMu.Lock()
	defer m.uploadMu.Unlock()
	if len(files) == 0 || len(files) > LegacyUploadFiles {
		return "", LegacyPreview{}, ErrInvalidInput
	}
	total := 0
	for name, data := range files {
		total += len(data)
		limit := legacyConfigLimit
		if name == "cert.pem" || strings.HasSuffix(name, ".json") {
			limit = cloudflared.CredentialLimit
		}
		if !ValidLegacyUploadName(name) || len(data) == 0 || len(data) > limit || total > LegacyUploadLimit {
			return "", LegacyPreview{}, ErrInvalidInput
		}
	}
	root, err := m.store.Mkdir("uploads/migration")
	if err != nil {
		return "", LegacyPreview{}, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", LegacyPreview{}, err
	}
	count := 0
	for _, entry := range entries {
		path, err := m.legacyUploadPath(entry.Name())
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			if err := m.store.RemoveTree(path); err != nil {
				return "", LegacyPreview{}, err
			}
		} else {
			count++
		}
	}
	if count >= 16 {
		return "", LegacyPreview{}, errors.New("上传目录暂存已满，请清除不再使用的上传目录")
	}
	id := store.Secret()[:24]
	path, _ := m.legacyUploadPath(id)
	for name, data := range files {
		if err := m.store.Write(filepath.Join(path, name), data); err != nil {
			_ = m.store.RemoveTree(path)
			return "", LegacyPreview{}, err
		}
	}
	preview, err := m.previewLegacy(m.store.Path(path), true)
	if err != nil {
		_ = m.store.RemoveTree(path)
		return "", LegacyPreview{}, err
	}
	return id, preview, nil
}

func (m *Manager) DiscardLegacyUpload(id string) error {
	m.uploadMu.Lock()
	defer m.uploadMu.Unlock()
	path, err := m.legacyUploadPath(id)
	if err != nil {
		return err
	}
	return m.store.RemoveTree(path)
}

func (m *Manager) ImportUploadedLegacy(ctx context.Context, run *tasks.Run, uploadID, id, fingerprint string, confirmStopped bool) (map[string]any, error) {
	path, err := m.legacyUploadPath(uploadID)
	if err != nil {
		return nil, err
	}
	return m.importLegacy(ctx, run, m.store.Path(path), id, fingerprint, confirmStopped, true)
}
