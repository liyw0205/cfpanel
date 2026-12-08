package apps

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

var ErrKVArchive = errors.New("无效的 KV 导出 ZIP，清单、键名、文件或摘要不匹配")
var ErrKVExpiration = errors.New("KV 包含已过期或将在 60 秒内过期的键，请明确选择跳过后重新预览")

// Import only the versioned export format; no arbitrary ZIP paths are extracted to disk.
func ParseKVImport(data []byte, skipExpired bool, now time.Time) ([]cloudflareapi.KVWrite, []string, error) {
	if len(data) == 0 || len(data) > 72<<20 {
		return nil, nil, ErrKVArchive
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) < 1 || len(reader.File) > KVExportKeyLimit+1 {
		return nil, nil, ErrKVArchive
	}
	files := map[string]*zip.File{}
	var manifest KVExportManifest
	for _, file := range reader.File {
		if !file.Mode().IsRegular() || file.Flags&1 != 0 || files[file.Name] != nil {
			return nil, nil, ErrKVArchive
		}
		files[file.Name] = file
	}
	read := func(file *zip.File, limit int64) ([]byte, error) {
		if file == nil || file.UncompressedSize64 > uint64(limit) {
			return nil, ErrKVArchive
		}
		src, err := file.Open()
		if err != nil {
			return nil, ErrKVArchive
		}
		defer src.Close()
		value, err := io.ReadAll(io.LimitReader(src, limit+1))
		if err != nil || int64(len(value)) > limit {
			return nil, ErrKVArchive
		}
		return value, nil
	}
	raw, err := read(files["manifest.json"], 2<<20)
	if err != nil {
		return nil, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || manifest.Format != "cfpanel-kv-export" || manifest.Schema != 1 || manifest.Atomic || !cloudflareapi.ValidAccountID(manifest.AccountID) || !cloudflareapi.ValidResourceReference("kv_namespace", manifest.Namespace.ID, "") || manifest.Namespace.Type != "kv_namespace" || !cloudflareapi.ValidResourceName("kv_namespace", manifest.Namespace.Name) || manifest.Namespace.Jurisdiction != "" || manifest.StartedAt.IsZero() || manifest.CompletedAt.Before(manifest.StartedAt) || !cloudflareapi.ValidKVPrefix(manifest.Prefix) || manifest.Items == nil || len(files) != len(manifest.Items)+1 || len(manifest.Items) > KVExportKeyLimit {
		return nil, nil, ErrKVArchive
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, nil, ErrKVArchive
	}
	seen, total := map[string]bool{}, 0
	writes, skipped := []cloudflareapi.KVWrite{}, []string{}
	for index, item := range manifest.Items {
		if !cloudflareapi.ValidKVKey(item.Name) || !strings.HasPrefix(item.Name, manifest.Prefix) || seen[item.Name] || item.File != fmt.Sprintf("values/%06d.bin", index+1) || item.Size < 0 || item.Size > cloudflareapi.KVValueLimit || !ValidFingerprint(item.SHA256) || item.ReadAt.Before(manifest.StartedAt) || item.ReadAt.After(manifest.CompletedAt) {
			return nil, nil, ErrKVArchive
		}
		seen[item.Name] = true
		value, err := read(files[item.File], cloudflareapi.KVValueLimit)
		if err != nil || len(value) != item.Size || fmt.Sprintf("%x", sha256.Sum256(value)) != item.SHA256 {
			return nil, nil, ErrKVArchive
		}
		total += len(value)
		if total > KVExportByteLimit {
			return nil, nil, ErrKVArchive
		}
		metadata, err := canonicalKVMetadata(item.Metadata)
		if err != nil {
			return nil, nil, ErrKVArchive
		}
		if (item.Expiration == nil) != (item.ValueExpiration == nil) || item.Expiration != nil && *item.Expiration != *item.ValueExpiration {
			return nil, nil, ErrKVArchive
		}
		if item.Expiration != nil && (*item.Expiration < 1 || *item.Expiration > 1<<53-1) {
			return nil, nil, ErrKVArchive
		}
		if item.Expiration != nil && *item.Expiration < now.Unix()+60 {
			if !skipExpired {
				return nil, nil, ErrKVExpiration
			}
			skipped = append(skipped, item.Name)
			continue
		}
		writes = append(writes, cloudflareapi.KVWrite{Key: item.Name, Data: value, Metadata: metadata, Expiration: item.Expiration})
	}
	return writes, skipped, nil
}
