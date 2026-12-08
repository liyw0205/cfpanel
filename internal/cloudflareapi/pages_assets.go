package cloudflareapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zeebo/blake3"
)

const MaxPagesFiles = 20000
const MaxPagesAssetSize = 25 << 20
const MaxPagesArtifactSize = 64 << 20

var ErrPagesArtifact = errors.New("Pages 产物无效：请检查路径、文件数量、大小和编译后的 _worker.js；Functions 源码和依赖须先构建")

type PagesFile struct {
	Name    string `json:"name"`
	Content []byte `json:"content"`
}
type PagesArtifact struct {
	Files []PagesFile `json:"files"`
}

func validPagesPath(name string) bool {
	if name == "" || len(name) > 1024 || !utf8.ValidString(name) || strings.HasPrefix(name, "/") || path.Clean(name) != name || strings.ContainsAny(name, "\\:\x00\r\n\t") {
		return false
	}
	for _, char := range name {
		if char < 32 || char == 127 {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || part == "" || len(part) > 255 {
			return false
		}
	}
	return true
}

func ValidatePagesArtifact(artifact PagesArtifact) error {
	if len(artifact.Files) == 0 || len(artifact.Files) > MaxPagesFiles {
		return ErrPagesArtifact
	}
	seen, total := map[string]bool{}, 0
	for _, file := range artifact.Files {
		if !validPagesPath(file.Name) || seen[file.Name] || len(file.Content) > MaxPagesAssetSize {
			return ErrPagesArtifact
		}
		for index, part := range strings.Split(file.Name, "/") {
			if part == "functions" || part == "node_modules" || strings.HasPrefix(part, ".") && part != ".well-known" || strings.HasPrefix(part, "_worker.") && (index != 0 || part != "_worker.js") {
				return ErrPagesArtifact
			}
		}
		base := path.Base(file.Name)
		if base == "package.json" || base == "package-lock.json" || base == "pnpm-lock.yaml" || strings.HasPrefix(base, "wrangler.") || strings.HasSuffix(base, ".ts") || strings.HasSuffix(base, ".tsx") || strings.HasSuffix(base, ".vue") || base == "_routes.json" && file.Name != "_routes.json" || base == "functions-filepath-routing-config.json" {
			return ErrPagesArtifact
		}
		seen[file.Name] = true
		total += len(file.Content)
		if total > MaxPagesArtifactSize {
			return ErrPagesArtifact
		}
		if (file.Name == "_headers" || file.Name == "_redirects") && !utf8.Valid(file.Content) {
			return ErrPagesArtifact
		}
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return ErrPagesArtifact
			}
		}
	}
	bundle, err := PagesWorkerBundle(artifact)
	if err != nil {
		return ErrPagesArtifact
	}
	for _, file := range artifact.Files {
		if file.Name == "_routes.json" && (bundle.MainModule == "" || ValidatePagesRoutes(file.Content) != nil) {
			return ErrPagesArtifact
		}
	}
	return nil
}

// The Pages protocol hashes base64(file) + extension with BLAKE3, truncated to 128 bits.
func PagesAssetHash(file PagesFile) string {
	value := base64.StdEncoding.EncodeToString(file.Content) + strings.TrimPrefix(path.Ext(file.Name), ".")
	return fmt.Sprintf("%x", blake3.Sum256([]byte(value)))[:32]
}

func PagesArtifactHash(artifact PagesArtifact) string {
	type entry struct{ Name, SHA256 string }
	entries := make([]entry, 0, len(artifact.Files))
	for _, file := range artifact.Files {
		entries = append(entries, entry{file.Name, fmt.Sprintf("%x", sha256.Sum256(file.Content))})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return workerDigest(entries)
}

func ParsePagesArchive(data []byte, root string) (PagesArtifact, error) {
	if len(data) == 0 || len(data) > MaxPagesArtifactSize || root != "" && !validPagesPath(root) {
		return PagesArtifact{}, ErrPagesArtifact
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) > MaxPagesFiles*2 {
		return PagesArtifact{}, ErrPagesArtifact
	}
	artifact, total, seen := PagesArtifact{Files: []PagesFile{}}, 0, map[string]bool{}
	for _, file := range archive.File {
		name := strings.TrimSuffix(file.Name, "/")
		if !validPagesPath(name) || seen[file.Name] || file.Flags&1 != 0 || !file.Mode().IsRegular() && !file.FileInfo().IsDir() {
			return PagesArtifact{}, ErrPagesArtifact
		}
		seen[file.Name] = true
		if file.FileInfo().IsDir() {
			continue
		}
		if root != "" {
			if !strings.HasPrefix(name, root+"/") {
				continue
			}
			name = strings.TrimPrefix(name, root+"/")
		}
		if file.UncompressedSize64 > MaxPagesAssetSize || file.UncompressedSize64 > uint64(MaxPagesArtifactSize-total) || len(artifact.Files) >= MaxPagesFiles {
			return PagesArtifact{}, ErrPagesArtifact
		}
		reader, err := file.Open()
		if err != nil {
			return PagesArtifact{}, ErrPagesArtifact
		}
		content, err := io.ReadAll(io.LimitReader(reader, int64(MaxPagesArtifactSize-total)+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || len(content) > MaxPagesAssetSize || len(content) > MaxPagesArtifactSize-total {
			return PagesArtifact{}, ErrPagesArtifact
		}
		total += len(content)
		artifact.Files = append(artifact.Files, PagesFile{Name: name, Content: content})
	}
	if err := ValidatePagesArtifact(artifact); err != nil {
		return PagesArtifact{}, err
	}
	return artifact, nil
}

func (c *Client) UploadPagesAssets(ctx context.Context, token, accountID, name string, artifact PagesArtifact, progress func(int, int) error) (map[string]string, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil {
		return nil, err
	}
	if err := ValidatePagesArtifact(artifact); err != nil {
		return nil, err
	}
	manifest, files := map[string]string{}, map[string]PagesFile{}
	for _, file := range artifact.Files {
		if pagesSpecialFile(file.Name) {
			continue
		}
		hash := PagesAssetHash(file)
		manifest["/"+file.Name], files[hash] = hash, file
	}
	if len(files) == 0 {
		if progress != nil {
			if err := progress(0, 0); err != nil {
				return nil, err
			}
		}
		return manifest, ctx.Err()
	}
	var auth struct {
		JWT string `json:"jwt"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/upload-token", nil, &auth); err != nil {
		return nil, err
	}
	if auth.JWT == "" || len(auth.JWT) > 16384 || strings.ContainsAny(auth.JWT, " \r\n\t\x00") {
		return nil, &Error{Status: 200}
	}
	hashes := make([]string, 0, len(files))
	for hash := range files {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	var missing []string
	if _, err := c.JSON(ctx, auth.JWT, http.MethodPost, "/pages/assets/check-missing", map[string]any{"hashes": hashes}, &missing); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, hash := range missing {
		if _, ok := files[hash]; !ok || seen[hash] {
			return nil, &Error{Status: 200}
		}
		seen[hash] = true
	}
	completed := len(hashes) - len(missing)
	if progress != nil {
		if err := progress(completed, len(hashes)); err != nil {
			return nil, err
		}
	}
	// Bounded batches avoid keeping all base64 payloads in memory at once.
	for start := 0; start < len(missing); {
		batch, size := []map[string]any{}, 0
		for start < len(missing) && len(batch) < 1000 {
			hash := missing[start]
			file := files[hash]
			if size > 0 && size+len(file.Content) > 26<<20 {
				break
			}
			kind := mime.TypeByExtension(path.Ext(file.Name))
			if kind == "" {
				kind = "application/octet-stream"
			}
			batch = append(batch, map[string]any{"key": hash, "value": base64.StdEncoding.EncodeToString(file.Content), "metadata": map[string]string{"contentType": kind}, "base64": true})
			size += len(file.Content)
			start++
		}
		if _, err := c.JSON(ctx, auth.JWT, http.MethodPost, "/pages/assets/upload", batch, nil); err != nil {
			return nil, err
		}
		completed += len(batch)
		if progress != nil {
			if err := progress(completed, len(hashes)); err != nil {
				return nil, err
			}
		}
	}
	if len(hashes) > 0 {
		if _, err := c.JSON(ctx, auth.JWT, http.MethodPost, "/pages/assets/upsert-hashes", map[string]any{"hashes": hashes}, nil); err != nil {
			return nil, err
		}
	}
	return manifest, nil
}

func (c *Client) CreatePagesDeployment(ctx context.Context, token, accountID, name, branch, marker, digest string, manifest map[string]string, artifact PagesArtifact) (PagesDeployment, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesBranch(branch) || marker == "" || len(marker) > 384 || len(digest) != 64 {
		return PagesDeployment{}, ErrPagesInput
	}
	if err := ValidatePagesArtifact(artifact); err != nil {
		return PagesDeployment{}, err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	data, err := json.Marshal(manifest)
	if err != nil {
		return PagesDeployment{}, err
	}
	for key, value := range map[string]string{"manifest": string(data), "branch": branch, "commit_message": marker, "commit_hash": digest[:40], "commit_dirty": "true"} {
		if err := writer.WriteField(key, value); err != nil {
			return PagesDeployment{}, err
		}
	}
	for _, file := range artifact.Files {
		if file.Name != "_headers" && file.Name != "_redirects" && file.Name != "_routes.json" {
			continue
		}
		part, err := writer.CreateFormFile(file.Name, file.Name)
		if err != nil {
			return PagesDeployment{}, err
		}
		if _, err := part.Write(file.Content); err != nil {
			return PagesDeployment{}, err
		}
	}
	bundle, err := PagesWorkerBundle(artifact)
	if err != nil {
		return PagesDeployment{}, err
	}
	if bundle.MainModule != "" {
		contents, _, err := workerBundleForm(map[string]string{"main_module": bundle.MainModule}, bundle)
		if err != nil {
			return PagesDeployment{}, err
		}
		part, err := writer.CreateFormFile("_worker.bundle", "_worker.bundle")
		if err != nil {
			return PagesDeployment{}, err
		}
		if _, err := part.Write(contents.Bytes()); err != nil {
			return PagesDeployment{}, err
		}
	}
	if err := writer.Close(); err != nil {
		return PagesDeployment{}, err
	}
	var result PagesDeployment
	_, err = c.Do(ctx, token, http.MethodPost, endpoint+"/deployments", writer.FormDataContentType(), &body, &result)
	if err != nil {
		return result, err
	}
	if !ValidPagesID(result.ID) {
		return PagesDeployment{}, &Error{Status: 200}
	}
	result.URL = safePagesURL(result.URL)
	return result, nil
}
