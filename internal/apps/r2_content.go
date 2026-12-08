package apps

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

const R2ExportObjectLimit = 1000

type r2ContentAccess struct {
	profileID  string
	accountID  string
	entry      ManagedResource
	credential Credential
}

func (m *Manager) r2ContentAccess(id, entryID string, revision int64) (r2ContentAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	file, index, err := m.managedResource(id, entryID, revision)
	if err != nil {
		return r2ContentAccess{}, err
	}
	entry := file.Resources[index]
	if entry.Resource.Type != "r2_bucket" {
		return r2ContentAccess{}, ErrInput
	}
	if entry.Delete != nil {
		return r2ContentAccess{}, ErrResourceDeletePending
	}
	profile, credential, _, _, err := m.resolveFor(id, entry.Provider)
	if err != nil {
		return r2ContentAccess{}, err
	}
	if profile.AccountID != file.AccountID {
		return r2ContentAccess{}, ErrRevision
	}
	if credential.Token == "" {
		return r2ContentAccess{}, ErrTokenRequired
	}
	return r2ContentAccess{profileID: id, accountID: file.AccountID, entry: entry, credential: credential}, nil
}

func (m *Manager) checkR2Access(access r2ContentAccess) error {
	current, err := m.r2ContentAccess(access.profileID, access.entry.ID, access.entry.Revision)
	if err != nil {
		return err
	}
	if current.accountID != access.accountID || current.entry.Resource != access.entry.Resource || current.entry.Provider != access.entry.Provider || tokenFingerprint(current.credential) != tokenFingerprint(access.credential) {
		return ErrRevision
	}
	return nil
}

func (m *Manager) openR2Content(ctx context.Context, id, entryID string, revision int64) (r2ContentAccess, error) {
	access, err := m.r2ContentAccess(id, entryID, revision)
	if err != nil {
		return access, err
	}
	remote, err := m.Client.ReadWorkerResource(ctx, access.credential.Token, access.accountID, "r2_bucket", access.entry.Resource.ID, access.entry.Resource.Jurisdiction)
	if err != nil {
		return access, err
	}
	if !sameManagedIdentity(access.entry.Resource, remote) {
		return access, ErrRevision
	}
	return access, m.checkR2Access(access)
}

func (m *Manager) ListR2Objects(ctx context.Context, id, entryID string, revision int64, prefix, cursor string) (cloudflareapi.R2ObjectsPage, error) {
	access, err := m.openR2Content(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.R2ObjectsPage{}, err
	}
	page, err := m.Client.ListR2Objects(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, prefix, cursor)
	if err != nil {
		return cloudflareapi.R2ObjectsPage{}, err
	}
	return page, m.checkR2Access(access)
}

func (m *Manager) readR2Object(ctx context.Context, access r2ContentAccess, object cloudflareapi.R2Object, limit int64) ([]byte, error) {
	if err := m.checkR2Access(access); err != nil {
		return nil, err
	}
	data, err := m.Client.ReadR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, object, limit)
	if err != nil {
		return nil, err
	}
	current, err := m.Client.FindR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, object.Key)
	if err != nil {
		return nil, err
	}
	if !sameR2Object(current, object) {
		return nil, cloudflareapi.ErrR2Changed
	}
	return data, m.checkR2Access(access)
}

func sameR2Object(a, b cloudflareapi.R2Object) bool {
	canonical := func(object cloudflareapi.R2Object) any {
		raw, _ := json.Marshal(object)
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		_ = decoder.Decode(&value)
		return value
	}
	return reflect.DeepEqual(canonical(a), canonical(b))
}

func (m *Manager) ReadR2Object(ctx context.Context, id, entryID string, revision int64, key string) (cloudflareapi.R2Object, []byte, error) {
	access, err := m.openR2Content(ctx, id, entryID, revision)
	if err != nil {
		return cloudflareapi.R2Object{}, nil, err
	}
	object, err := m.Client.FindR2Object(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, key)
	if err != nil {
		return object, nil, err
	}
	data, err := m.readR2Object(ctx, access, object, cloudflareapi.R2ObjectLimit)
	if err == nil {
		_, err = m.openR2Content(ctx, id, entryID, revision)
	}
	return object, data, err
}

type R2ExportItem struct {
	cloudflareapi.R2Object
	File   string    `json:"file"`
	SHA256 string    `json:"sha256"`
	ReadAt time.Time `json:"readAt"`
}

type R2ExportManifest struct {
	Format      string                       `json:"format"`
	Schema      int                          `json:"schema"`
	AccountID   string                       `json:"accountId"`
	Bucket      cloudflareapi.WorkerResource `json:"bucket"`
	Prefix      string                       `json:"prefix"`
	StartedAt   time.Time                    `json:"startedAt"`
	CompletedAt time.Time                    `json:"completedAt"`
	Atomic      bool                         `json:"atomicSnapshot"`
	Items       []R2ExportItem               `json:"items"`
}

// Object names never become archive paths. Failed reads never yield partial archives.
func (m *Manager) ExportR2(ctx context.Context, id, entryID string, revision int64, prefix string) ([]byte, error) {
	if !cloudflareapi.ValidR2Prefix(prefix) {
		return nil, cloudflareapi.ErrR2Input
	}
	access, err := m.openR2Content(ctx, id, entryID, revision)
	if err != nil {
		return nil, err
	}
	checkExport := func() error {
		if err := m.checkR2Access(access); err != nil {
			return err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.checkR2Peers(access.accountID, access.entry.Resource, "")
	}
	if err := checkExport(); err != nil {
		return nil, err
	}
	manifest := R2ExportManifest{Format: "cfpanel-r2-export", Schema: 1, AccountID: access.accountID, Bucket: access.entry.Resource, Prefix: prefix, StartedAt: time.Now().UTC(), Items: []R2ExportItem{}}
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
	cursor, total, metadataBytes := "", int64(0), 0
	for pageNumber := 0; ; pageNumber++ {
		if pageNumber >= 100 {
			return nil, cloudflareapi.ErrResourceListIncomplete
		}
		if err := checkExport(); err != nil {
			return nil, err
		}
		page, err := m.Client.ListR2Objects(ctx, access.credential.Token, access.accountID, access.entry.Resource.ID, access.entry.Resource.Jurisdiction, prefix, cursor)
		if err != nil {
			return nil, err
		}
		if len(manifest.Items)+len(page.Items) > R2ExportObjectLimit {
			return nil, cloudflareapi.ErrR2Limit
		}
		for _, object := range page.Items {
			if seenKeys[object.Key] {
				return nil, cloudflareapi.ErrR2Changed
			}
			seenKeys[object.Key] = true
			metadataBytes += len(object.HTTPMetadata) + len(object.CustomMetadata)
			if metadataBytes > 4<<20 {
				return nil, cloudflareapi.ErrR2Limit
			}
			data, err := m.readR2Object(ctx, access, object, cloudflareapi.R2ObjectLimit-total)
			if err != nil {
				return nil, err
			}
			total += int64(len(data))
			item := R2ExportItem{R2Object: object, File: fmt.Sprintf("objects/%06d.bin", len(manifest.Items)+1), SHA256: kvHash(data), ReadAt: time.Now().UTC()}
			if err := add(item.File, data); err != nil {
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
		seenCursors[page.Cursor], cursor = true, page.Cursor
	}
	if _, err := m.openR2Content(ctx, id, entryID, revision); err != nil {
		return nil, err
	}
	if err := checkExport(); err != nil {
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
