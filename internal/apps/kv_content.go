package apps

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

const KVExportKeyLimit = 1000
const KVExportByteLimit = 64 << 20
const kvPreviewLimit = 64 << 10

var ErrKVExportLimit = errors.New("KV 导出最多包含 1000 个键、64 MiB 原始值，请缩小前缀范围后重试")
var ErrKVChanged = errors.New("KV 数据在读取期间发生变化，请刷新后重新导出")

type kvContentAccess struct {
	profileID  string
	accountID  string
	entry      ManagedResource
	credential Credential
}

func (m *Manager) kvContentAccess(id, entryID string, revision int64) (kvContentAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, index, err := m.managedResource(id, entryID, revision)
	if err != nil {
		return kvContentAccess{}, err
	}
	entry := file.Resources[index]
	if entry.Resource.Type != "kv_namespace" {
		return kvContentAccess{}, ErrInput
	}
	if entry.Delete != nil {
		return kvContentAccess{}, ErrResourceDeletePending
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	if err != nil {
		return kvContentAccess{}, err
	}
	if profile.AccountID != file.AccountID {
		return kvContentAccess{}, ErrRevision
	}
	if credential.Token == "" {
		return kvContentAccess{}, ErrTokenRequired
	}
	return kvContentAccess{profileID: id, accountID: file.AccountID, entry: entry, credential: credential}, nil
}

func (m *Manager) checkKVAccess(access kvContentAccess) error {
	current, err := m.kvContentAccess(access.profileID, access.entry.ID, access.entry.Revision)
	if err != nil {
		return err
	}
	if current.accountID != access.accountID || current.entry.Resource != access.entry.Resource || current.entry.Provider != access.entry.Provider || tokenFingerprint(current.credential) != tokenFingerprint(access.credential) {
		return ErrRevision
	}
	return nil
}

func (m *Manager) openKVContent(ctx context.Context, id, entryID string, revision int64) (kvContentAccess, error) {
	access, err := m.kvContentAccess(id, entryID, revision)
	if err != nil {
		return access, err
	}
	remote, err := m.Client.ReadWorkerResource(ctx, access.credential.Token, access.accountID, "kv_namespace", access.entry.Resource.ID, "")
	if err != nil {
		return access, err
	}
	if !sameManagedIdentity(access.entry.Resource, remote) {
		return access, ErrRevision
	}
	return access, m.checkKVAccess(access)
}

func (m *Manager) ListKVKeys(ctx context.Context, id, entryID string, revision int64, prefix, cursor string) (cloudflareapi.KVKeysPage, error) {
	access, err := m.openKVContent(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.KVKeysPage{}, err
	}
	page, err := m.Client.ListKVKeys(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, prefix, cursor)
	if err != nil {
		return cloudflareapi.KVKeysPage{}, err
	}
	return page, m.checkKVAccess(access)
}

func (m *Manager) ReadKVValue(ctx context.Context, id, entryID string, revision int64, key string) (cloudflareapi.KVValue, error) {
	access, err := m.openKVContent(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.KVValue{}, err
	}
	value, err := m.Client.ReadKVValue(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, key, cloudflareapi.KVValueLimit)
	if err != nil {
		return cloudflareapi.KVValue{}, err
	}
	return value, m.checkKVAccess(access)
}

// Editing uses the complete value, never the truncated detail preview.
func (m *Manager) ReadKVEditor(ctx context.Context, id, entryID string, revision int64, key string) (map[string]any, error) {
	access, err := m.openKVContent(ctx, id, entryID, revision)
	if err != nil {
		return nil, err
	}
	value, err := m.Client.ReadKVValue(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, key, cloudflareapi.KVValueLimit)
	if err != nil {
		return nil, err
	}
	metadata, err := m.Client.ReadKVMetadata(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, key)
	if err != nil {
		return nil, err
	}
	metadata, err = canonicalKVMetadata(metadata)
	if err != nil {
		return nil, err
	}
	encoding, data := "base64", base64.StdEncoding.EncodeToString(value.Data)
	if utf8.Valid(value.Data) && !bytes.ContainsRune(value.Data, 0) {
		encoding, data = "utf8", string(value.Data)
	}
	return map[string]any{"key": key, "encoding": encoding, "data": data, "metadataJSON": string(metadata), "expiration": value.Expiration}, m.checkKVAccess(access)
}

type KVValuePreview struct {
	Size       int    `json:"size"`
	Encoding   string `json:"encoding"`
	Data       string `json:"data"`
	Truncated  bool   `json:"truncated"`
	SHA256     string `json:"sha256"`
	Expiration *int64 `json:"expiration,omitempty"`
}

func PreviewKVValue(value cloudflareapi.KVValue) KVValuePreview {
	preview := KVValuePreview{Size: len(value.Data), Encoding: "base64", SHA256: fmt.Sprintf("%x", sha256.Sum256(value.Data)), Expiration: value.Expiration}
	data := value.Data
	if len(data) > kvPreviewLimit {
		data = data[:kvPreviewLimit]
		preview.Truncated = true
	}
	if utf8.Valid(value.Data) && !bytes.ContainsRune(value.Data, 0) {
		preview.Encoding = "utf8"
		for !utf8.Valid(data) {
			data = data[:len(data)-1]
		}
		preview.Data = string(data)
	} else {
		preview.Data = base64.StdEncoding.EncodeToString(data)
	}
	return preview
}

type KVExportItem struct {
	cloudflareapi.KVKey
	File            string    `json:"file"`
	Size            int       `json:"size"`
	SHA256          string    `json:"sha256"`
	ValueExpiration *int64    `json:"valueExpiration,omitempty"`
	ReadAt          time.Time `json:"readAt"`
}

type KVExportManifest struct {
	Format      string                       `json:"format"`
	Schema      int                          `json:"schema"`
	AccountID   string                       `json:"accountId"`
	Namespace   cloudflareapi.WorkerResource `json:"namespace"`
	Prefix      string                       `json:"prefix"`
	StartedAt   time.Time                    `json:"startedAt"`
	CompletedAt time.Time                    `json:"completedAt"`
	Atomic      bool                         `json:"atomicSnapshot"`
	Items       []KVExportItem               `json:"items"`
}

// Assemble the entire archive before returning it; a failed page/value is never a successful partial export.
func (m *Manager) ExportKV(ctx context.Context, id, entryID string, revision int64, prefix string) ([]byte, error) {
	if !cloudflareapi.ValidKVPrefix(prefix) {
		return nil, cloudflareapi.ErrKVInput
	}
	access, err := m.openKVContent(ctx, id, entryID, revision)
	if err != nil {
		return nil, err
	}
	manifest := KVExportManifest{Format: "cfpanel-kv-export", Schema: 1, AccountID: access.accountID, Namespace: access.entry.Resource, Prefix: prefix, StartedAt: time.Now().UTC(), Items: []KVExportItem{}}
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
	seenKeys, seenCursors := map[string]bool{}, map[string]bool{}
	cursor, total := "", 0
	for pageNumber := 0; ; pageNumber++ {
		if pageNumber >= 100 {
			return nil, cloudflareapi.ErrResourceListIncomplete
		}
		if err := m.checkKVAccess(access); err != nil {
			return nil, err
		}
		page, err := m.Client.ListKVKeys(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, prefix, cursor)
		if err != nil {
			return nil, err
		}
		if len(manifest.Items)+len(page.Items) > KVExportKeyLimit {
			return nil, ErrKVExportLimit
		}
		for _, key := range page.Items {
			if seenKeys[key.Name] {
				return nil, ErrKVChanged
			}
			seenKeys[key.Name] = true
			value, err := m.Client.ReadKVValue(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, key.Name, int64(min(cloudflareapi.KVValueLimit, KVExportByteLimit-total)))
			if err != nil {
				return nil, err
			}
			if (key.Expiration == nil) != (value.Expiration == nil) || key.Expiration != nil && *key.Expiration != *value.Expiration {
				return nil, ErrKVChanged
			}
			total += len(value.Data)
			item := KVExportItem{KVKey: key, File: fmt.Sprintf("values/%06d.bin", len(manifest.Items)+1), Size: len(value.Data), SHA256: fmt.Sprintf("%x", sha256.Sum256(value.Data)), ValueExpiration: value.Expiration, ReadAt: time.Now().UTC()}
			if err := add(item.File, value.Data); err != nil {
				return nil, err
			}
			manifest.Items = append(manifest.Items, item)
		}
		if page.Cursor == "" {
			break
		}
		if seenCursors[page.Cursor] {
			return nil, cloudflareapi.ErrResourceListIncomplete
		}
		seenCursors[page.Cursor] = true
		cursor = page.Cursor
	}
	if _, err := m.openKVContent(ctx, id, entryID, revision); err != nil {
		return nil, err
	}
	if err := m.checkKVAccess(access); err != nil {
		return nil, err
	}
	manifest.CompletedAt = time.Now().UTC()
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err == nil {
		err = add("manifest.json", data)
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
