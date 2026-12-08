package apps

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

var ErrR2Archive = errors.New("无效的 R2 导出 ZIP，清单、对象名、文件或摘要不匹配")

func ParseR2Import(data []byte) ([]cloudflareapi.R2Write, error) {
	if len(data) == 0 || len(data) > 80<<20 {
		return nil, ErrR2Archive
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) < 2 || len(reader.File) > R2ExportObjectLimit+1 {
		return nil, ErrR2Archive
	}
	files := map[string]*zip.File{}
	for _, file := range reader.File {
		if !file.Mode().IsRegular() || file.Flags&1 != 0 || files[file.Name] != nil {
			return nil, ErrR2Archive
		}
		files[file.Name] = file
	}
	read := func(file *zip.File, limit int64) ([]byte, error) {
		if file == nil || file.UncompressedSize64 > uint64(limit) {
			return nil, ErrR2Archive
		}
		r, err := file.Open()
		if err != nil {
			return nil, ErrR2Archive
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil || int64(len(data)) > limit {
			return nil, ErrR2Archive
		}
		return data, nil
	}
	raw, err := read(files["manifest.json"], 16<<20)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var m R2ExportManifest
	var extra any
	if decoder.Decode(&m) != nil || decoder.Decode(&extra) != io.EOF || m.Format != "cfpanel-r2-export" || m.Schema != 1 || m.Atomic || !cloudflareapi.ValidAccountID(m.AccountID) || m.Bucket.Type != "r2_bucket" || m.Bucket.Name != m.Bucket.ID || !cloudflareapi.ValidResourceReference("r2_bucket", m.Bucket.ID, m.Bucket.Jurisdiction) || m.StartedAt.IsZero() || m.CompletedAt.Before(m.StartedAt) || !cloudflareapi.ValidR2Prefix(m.Prefix) || len(m.Items) == 0 || len(m.Items)+1 != len(files) {
		return nil, ErrR2Archive
	}
	writes := make([]cloudflareapi.R2Write, 0, len(m.Items))
	seen := map[string]bool{}
	total, metadataSize := int64(0), 0
	for i, item := range m.Items {
		if !cloudflareapi.ValidR2Key(item.Key) || !strings.HasPrefix(item.Key, m.Prefix) || seen[item.Key] || item.File != fmt.Sprintf("objects/%06d.bin", i+1) || item.Size < 0 || item.Size > cloudflareapi.R2ObjectLimit-total || !ValidFingerprint(item.SHA256) || item.ReadAt.Before(m.StartedAt) || item.ReadAt.After(m.CompletedAt) {
			return nil, ErrR2Archive
		}
		seen[item.Key] = true
		metadata, err := cloudflareapi.R2WritableMetadata(item.R2Object)
		if err != nil {
			return nil, err
		}
		metadataSize += len(item.HTTPMetadata) + len(item.CustomMetadata)
		if metadataSize > 4<<20 {
			return nil, ErrR2Archive
		}
		value, err := read(files[item.File], item.Size)
		if err != nil || int64(len(value)) != item.Size || kvHash(value) != item.SHA256 {
			return nil, ErrR2Archive
		}
		total += item.Size
		writes = append(writes, cloudflareapi.R2Write{Key: item.Key, Data: value, HTTPMetadata: metadata, StorageClass: item.StorageClass})
	}
	return writes, nil
}
