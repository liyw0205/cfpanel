package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"path"
	"regexp"
	"time"
	"unicode/utf8"
)

const workerVersionResponseLimit = 4*((MaxWorkerSourceSize+2)/3) + (1 << 20)

var exactWorkerVersionID = regexp.MustCompile(`(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var ErrWorkerVersionContent = errors.New("无法完整读取指定 Worker 版本的代码或配置，未使用最新上传版本代替")

// Code is for an explicit editor read, never a task result. Metadata stays private
// and excludes the derived env map, secret values and asset upload tokens.
type WorkerVersionContent struct {
	ID             string          `json:"id"`
	Number         int             `json:"number"`
	CreatedAt      time.Time       `json:"createdAt"`
	Bundle         WorkerBundle    `json:"bundle"`
	SourceMaps     []WorkerModule  `json:"sourceMaps"`
	BundleSHA256   string          `json:"bundleSha256"`
	ArtifactSHA256 string          `json:"artifactSha256"`
	HasAssets      bool            `json:"hasAssets"`
	Metadata       json.RawMessage `json:"-"`
}

// The script content endpoint is not version-addressed. Only this Workers API
// read may supply code for a version that differs from the latest upload.
func (c *Client) ReadWorkerVersionContent(ctx context.Context, token, accountID, name, versionID string) (WorkerVersionContent, error) {
	if !ValidAccountID(accountID) || !ValidWorkerName(name) || !exactWorkerVersionID.MatchString(versionID) {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	endpoint := "/accounts/" + accountID + "/workers/workers/" + name + "/versions/" + versionID + "?include=modules,sourcemaps"
	var result map[string]json.RawMessage
	if _, err := c.doWithResponseLimit(ctx, token, http.MethodGet, endpoint, "application/json", nil, nil, &result, workerVersionResponseLimit); err != nil {
		return WorkerVersionContent{}, err
	}
	return readWorkerVersionContent(result, versionID)
}

func readWorkerVersionContent(result map[string]json.RawMessage, versionID string) (WorkerVersionContent, error) {
	var identity struct {
		ID        string    `json:"id"`
		Number    int       `json:"number"`
		CreatedAt time.Time `json:"created_on"`
		Main      string    `json:"main_module"`
		Date      string    `json:"compatibility_date"`
		Flags     []string  `json:"compatibility_flags"`
	}
	metadata := make(map[string]json.RawMessage, len(result))
	for key, value := range result {
		if key != "modules" && key != "env" {
			metadata[key] = value
		}
	}
	data, err := json.Marshal(metadata)
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &identity) != nil || identity.ID != versionID || !exactWorkerVersionID.MatchString(identity.ID) || identity.Number < 1 || identity.CreatedAt.IsZero() || validateWorkerCompatibility(identity.Date, identity.Flags) != nil {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	content := WorkerVersionContent{ID: identity.ID, Number: identity.Number, CreatedAt: identity.CreatedAt, Bundle: WorkerBundle{MainModule: identity.Main, Modules: []WorkerModule{}}, SourceMaps: []WorkerModule{}}
	var modules []struct {
		Name    string  `json:"name"`
		Type    string  `json:"content_type"`
		Content *string `json:"content_base64"`
	}
	if json.Unmarshal(result["modules"], &modules) != nil || len(modules) == 0 || len(modules) > MaxWorkerModules {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	seen, total := map[string]bool{}, 0
	for _, module := range modules {
		if !ValidWorkerModuleName(module.Name) || seen[module.Name] || module.Content == nil {
			return WorkerVersionContent{}, ErrWorkerVersionContent
		}
		seen[module.Name] = true
		data, err := base64.StdEncoding.Strict().DecodeString(*module.Content)
		if err != nil || len(data) > MaxWorkerSourceSize-total {
			return WorkerVersionContent{}, ErrWorkerVersionContent
		}
		total += len(data)
		media, _, err := mime.ParseMediaType(module.Type)
		if err != nil {
			return WorkerVersionContent{}, ErrWorkerVersionContent
		}
		if media == "application/source-map" {
			var sourceMap map[string]json.RawMessage
			if !utf8.Valid(data) || json.Unmarshal(data, &sourceMap) != nil || sourceMap == nil {
				return WorkerVersionContent{}, ErrWorkerVersionContent
			}
			content.SourceMaps = append(content.SourceMaps, WorkerModule{Name: module.Name, Type: "sourcemap", Content: data})
			continue
		}
		kind := ""
		for candidate, value := range workerModuleMIME {
			if media == value {
				kind = candidate
			}
		}
		if media == "text/javascript+module" {
			kind = "esm"
		} else if media == "text/javascript" {
			kind = "commonjs"
		}
		if kind == "" {
			return WorkerVersionContent{}, ErrWorkerVersionContent
		}
		content.Bundle.Modules = append(content.Bundle.Modules, WorkerModule{Name: module.Name, Type: kind, Content: data})
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return WorkerVersionContent{}, ErrWorkerVersionContent
			}
		}
	}
	if ValidateWorkerBundle(content.Bundle) != nil {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	if raw, exists := metadata["assets"]; exists && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var assets map[string]json.RawMessage
		if json.Unmarshal(raw, &assets) != nil || assets == nil {
			return WorkerVersionContent{}, ErrWorkerVersionContent
		}
		delete(assets, "jwt")
		metadata["assets"], _ = json.Marshal(assets)
		content.HasAssets = true
	}
	data, err = json.Marshal(metadata)
	if err != nil {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	content.Metadata, err = WorkerSnapshotSettings(data)
	if err != nil {
		return WorkerVersionContent{}, ErrWorkerVersionContent
	}
	content.BundleSHA256 = WorkerBundleHash(content.Bundle)
	allModules := append(append([]WorkerModule{}, content.Bundle.Modules...), content.SourceMaps...)
	content.ArtifactSHA256 = WorkerBundleHash(WorkerBundle{MainModule: content.Bundle.MainModule, Modules: allModules})
	return content, nil
}
