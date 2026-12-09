package cloudflareapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxWorkerModules = 128
const MaxWorkerArchiveSize = 20 << 20

var ErrWorkerBundle = errors.New("Worker 产物无效：请检查入口、相对路径、模块类型、文件数量和大小")

type WorkerModule struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content []byte `json:"content"`
}

type WorkerBundle struct {
	MainModule string         `json:"mainModule"`
	Modules    []WorkerModule `json:"modules"`
}

var workerModuleMIME = map[string]string{
	"esm": "application/javascript+module", "commonjs": "application/javascript",
	"wasm": "application/wasm", "text": "text/plain", "data": "application/octet-stream",
}

func SingleWorkerBundle(name, source string) WorkerBundle {
	return WorkerBundle{MainModule: name, Modules: []WorkerModule{{Name: name, Type: "esm", Content: []byte(source)}}}
}

func ValidateWorkerBundle(bundle WorkerBundle) error {
	if !ValidWorkerModuleName(bundle.MainModule) || len(bundle.Modules) == 0 || len(bundle.Modules) > MaxWorkerModules {
		return ErrWorkerBundle
	}
	seen, size, entry := map[string]bool{}, 0, false
	for _, module := range bundle.Modules {
		if !ValidWorkerModuleName(module.Name) || seen[module.Name] || workerModuleMIME[module.Type] == "" {
			return ErrWorkerBundle
		}
		seen[module.Name] = true
		size += len(module.Content)
		if size > MaxWorkerSourceSize {
			return ErrWorkerBundle
		}
		if module.Type == "esm" || module.Type == "commonjs" || module.Type == "text" {
			if !utf8.Valid(module.Content) {
				return ErrWorkerBundle
			}
		}
		if module.Name == bundle.MainModule {
			entry = module.Type == "esm" && len(bytes.TrimSpace(module.Content)) > 0
		}
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return ErrWorkerBundle
			}
		}
	}
	if !entry {
		return ErrWorkerBundle
	}
	return nil
}

// Digest includes the entrypoint, module names, types and content hashes; order is immaterial.
func WorkerBundleHash(bundle WorkerBundle) string {
	type item struct{ Name, Type, SHA256 string }
	items := make([]item, 0, len(bundle.Modules))
	for _, module := range bundle.Modules {
		items = append(items, item{module.Name, module.Type, fmt.Sprintf("%x", sha256.Sum256(module.Content))})
	}
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.Name, b.Name) })
	return workerDigest(struct {
		MainModule string
		Modules    []item
	}{bundle.MainModule, items})
}

func WorkerBundleEntry(bundle WorkerBundle) string {
	for _, module := range bundle.Modules {
		if module.Name == bundle.MainModule {
			return string(module.Content)
		}
	}
	return ""
}

func (c *Client) ReadWorkerBundle(ctx context.Context, token, accountID, name string) (WorkerBundle, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return WorkerBundle{}, err
	}
	res, err := c.request(ctx, token, http.MethodGet, endpoint+"/content/v2", "", nil, http.Header{"Accept": {"*/*"}})
	if err != nil {
		return WorkerBundle{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return WorkerBundle{}, &Error{Status: res.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxWorkerSourceSize+(1<<20)+1))
	if err != nil || len(data) > MaxWorkerSourceSize+(1<<20) {
		return WorkerBundle{}, ErrWorkerBundle
	}
	media, params, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return WorkerBundle{}, ErrWorkerBundle
	}
	bundle := WorkerBundle{MainModule: res.Header.Get("cf-entrypoint")}
	if media == "multipart/form-data" {
		reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil || len(bundle.Modules) >= MaxWorkerModules {
				return WorkerBundle{}, ErrWorkerBundle
			}
			kind, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if err != nil {
				return WorkerBundle{}, ErrWorkerBundle
			}
			moduleType := ""
			for key, value := range workerModuleMIME {
				if value == kind {
					moduleType = key
				}
			}
			if kind == "text/javascript+module" {
				moduleType = "esm"
			}
			if kind == "text/javascript" {
				moduleType = "commonjs"
			}
			content, err := io.ReadAll(part)
			if err != nil || moduleType == "" {
				return WorkerBundle{}, ErrWorkerBundle
			}
			bundle.Modules = append(bundle.Modules, WorkerModule{Name: part.FormName(), Type: moduleType, Content: content})
		}
		if bundle.MainModule == "" && len(bundle.Modules) == 1 {
			bundle.MainModule = bundle.Modules[0].Name
		}
	} else if media == "application/javascript" || media == "text/javascript" || media == "application/javascript+module" {
		if bundle.MainModule == "" {
			bundle.MainModule = "index.js"
		}
		bundle.Modules = []WorkerModule{{Name: bundle.MainModule, Type: "esm", Content: data}}
	} else {
		return WorkerBundle{}, ErrWorkerBundle
	}
	if err := ValidateWorkerBundle(bundle); err != nil {
		return WorkerBundle{}, err
	}
	return bundle, nil
}

func workerBundleForm(metadata any, bundle WorkerBundle) (*bytes.Buffer, string, error) {
	if err := ValidateWorkerBundle(bundle); err != nil {
		return nil, "", err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormField("metadata")
	if err != nil {
		return nil, "", err
	}
	if err := json.NewEncoder(part).Encode(metadata); err != nil {
		return nil, "", err
	}
	for _, module := range bundle.Modules {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": module.Name, "filename": module.Name}))
		header.Set("Content-Type", workerModuleMIME[module.Type])
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(module.Content); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return &body, writer.FormDataContentType(), nil
}

func (c *Client) uploadWorkerBundle(ctx context.Context, token, endpoint string, metadata any, bundle WorkerBundle, headers http.Header) error {
	return c.uploadWorkerBundleResult(ctx, token, endpoint, metadata, bundle, headers, nil)
}

func (c *Client) uploadWorkerBundleResult(ctx context.Context, token, endpoint string, metadata any, bundle WorkerBundle, headers http.Header, result any) error {
	body, contentType, err := workerBundleForm(metadata, bundle)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, token, http.MethodPut, endpoint, contentType, body, headers, result)
	return err
}

// ZIP input is decoded entirely in bounded memory and is never extracted on the host.
// Unknown extensions require an explicit module type in the preview before deployment.
func ParseWorkerArchive(data []byte) (WorkerBundle, error) {
	if len(data) == 0 || len(data) > MaxWorkerArchiveSize {
		return WorkerBundle{}, ErrWorkerBundle
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) > MaxWorkerModules*4 {
		return WorkerBundle{}, ErrWorkerBundle
	}
	bundle, seen, total := WorkerBundle{Modules: []WorkerModule{}}, map[string]bool{}, 0
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			if !ValidWorkerModuleName(strings.TrimSuffix(file.Name, "/")) {
				return WorkerBundle{}, ErrWorkerBundle
			}
			continue
		}
		if !file.Mode().IsRegular() || file.Flags&1 != 0 || !ValidWorkerModuleName(file.Name) || seen[file.Name] || len(bundle.Modules) >= MaxWorkerModules || file.UncompressedSize64 > uint64(MaxWorkerSourceSize-total) {
			return WorkerBundle{}, ErrWorkerBundle
		}
		seen[file.Name] = true
		reader, err := file.Open()
		if err != nil {
			return WorkerBundle{}, ErrWorkerBundle
		}
		content, readErr := io.ReadAll(io.LimitReader(reader, int64(MaxWorkerSourceSize-total)+1))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || len(content) > MaxWorkerSourceSize-total {
			return WorkerBundle{}, ErrWorkerBundle
		}
		total += len(content)
		kind := ""
		switch strings.ToLower(path.Ext(file.Name)) {
		case ".js", ".mjs":
			kind = "esm"
		case ".cjs":
			kind = "commonjs"
		case ".wasm":
			kind = "wasm"
		case ".txt", ".html", ".css", ".json", ".svg":
			kind = "text"
		case ".bin":
			kind = "data"
		}
		bundle.Modules = append(bundle.Modules, WorkerModule{Name: file.Name, Type: kind, Content: content})
	}
	if len(bundle.Modules) == 0 {
		return WorkerBundle{}, ErrWorkerBundle
	}
	slices.SortFunc(bundle.Modules, func(a, b WorkerModule) int { return strings.Compare(a.Name, b.Name) })
	for _, file := range bundle.Modules {
		if file.Type == "esm" {
			bundle.MainModule = file.Name
			break
		}
	}
	return bundle, nil
}
