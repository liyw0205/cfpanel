package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path"
	"strings"
)

var ErrWorkerAssets = errors.New("Worker 静态资源无效：请选择已构建资源并检查路径、大小、绑定名称及路由设置")

type WorkerAssetsConfig struct {
	HTMLHandling     string `json:"html_handling"`
	NotFoundHandling string `json:"not_found_handling"`
	RunWorkerFirst   bool   `json:"run_worker_first"`
}

type WorkerAssets struct {
	Artifact PagesArtifact      `json:"artifact"`
	Binding  string             `json:"binding"`
	Config   WorkerAssetsConfig `json:"config"`
}

// Only this summary is durable; upload JWTs and asset contents remain private inputs.
type WorkerAssetsSummary struct {
	SHA256  string             `json:"sha256"`
	Binding string             `json:"binding"`
	Config  WorkerAssetsConfig `json:"config"`
}

func ValidWorkerAssetsSettings(binding string, config WorkerAssetsConfig) bool {
	if binding != "" && !ValidWorkerBindingName(binding) {
		return false
	}
	switch config.HTMLHandling {
	case "auto-trailing-slash", "force-trailing-slash", "drop-trailing-slash", "none":
	default:
		return false
	}
	switch config.NotFoundHandling {
	case "none", "404-page", "single-page-application":
		return true
	default:
		return false
	}
}

func ValidateWorkerAssets(assets WorkerAssets) error {
	if !ValidWorkerAssetsSettings(assets.Binding, assets.Config) || ValidateWorkerAssetFiles(assets.Artifact) != nil {
		return ErrWorkerAssets
	}
	return nil
}

func ValidateWorkerAssetFiles(artifact PagesArtifact) error {
	if ValidatePagesArtifact(artifact) != nil {
		return ErrWorkerAssets
	}
	for _, file := range artifact.Files {
		if pagesSpecialFile(file.Name) {
			return ErrWorkerAssets
		}
	}
	return nil
}

func SummarizeWorkerAssets(assets WorkerAssets) WorkerAssetsSummary {
	return WorkerAssetsSummary{SHA256: PagesArtifactHash(assets.Artifact), Binding: assets.Binding, Config: assets.Config}
}

func validAssetsJWT(value string) bool {
	return value != "" && len(value) <= 16384 && !strings.ContainsAny(value, " \r\n\t\x00")
}

func singleWorkerAssetUpload(jwt string) bool {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Single bool `json:"wrangler_single_asset_uploads"`
	}
	return err == nil && json.Unmarshal(data, &claims) == nil && claims.Single
}

// Workers uses the same verified BLAKE3(base64(file)+extension) hash as Pages.
// Asset uploads do not deploy a script; only the final script PUT associates the JWT.
func (c *Client) UploadWorkerAssets(ctx context.Context, token, accountID, name string, assets WorkerAssets, progress func(int, int) error) (string, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || token == "" || ValidateWorkerAssets(assets) != nil {
		return "", ErrWorkerAssets
	}
	type entry struct {
		Hash string `json:"hash"`
		Size int    `json:"size"`
	}
	manifest := map[string]entry{}
	files := map[string]PagesFile{}
	for _, file := range assets.Artifact.Files {
		hash := PagesAssetHash(file)
		manifest["/"+file.Name] = entry{Hash: hash, Size: len(file.Content)}
		files[hash] = file
	}
	var session struct {
		JWT     string          `json:"jwt"`
		Buckets json.RawMessage `json:"buckets"`
	}
	if _, err := c.JSON(ctx, token, http.MethodPost, endpoint+"/assets-upload-session", map[string]any{"manifest": manifest}, &session); err != nil {
		return "", err
	}
	var buckets [][]string
	if !validAssetsJWT(session.JWT) || json.Unmarshal(session.Buckets, &buckets) != nil || buckets == nil || len(buckets) > len(files) {
		return "", &Error{Status: 200}
	}
	seen, count := map[string]bool{}, 0
	activeBuckets := make([][]string, 0, len(buckets))
	for _, bucket := range buckets {
		if len(bucket) > len(files) {
			return "", &Error{Status: 200}
		}
		if len(bucket) == 0 {
			continue
		}
		activeBuckets = append(activeBuckets, bucket)
		for _, hash := range bucket {
			if _, ok := files[hash]; !ok || seen[hash] {
				return "", &Error{Status: 200}
			}
			seen[hash], count = true, count+1
		}
	}
	buckets = activeBuckets
	if progress != nil {
		if err := progress(0, count); err != nil {
			return "", err
		}
	}
	if count == 0 {
		return session.JWT, ctx.Err()
	}
	single := singleWorkerAssetUpload(session.JWT)
	if single {
		var individual [][]string
		for _, bucket := range buckets {
			for _, hash := range bucket {
				individual = append(individual, []string{hash})
			}
		}
		buckets = individual
	}
	completed, completion := 0, ""
	for _, bucket := range buckets {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		uploadURL := "/accounts/" + accountID + "/workers/assets/upload"
		var body io.Reader
		var contentType string
		if single {
			file := files[bucket[0]]
			body, contentType = bytes.NewReader(file.Content), workerAssetContentType(file.Name)
			uploadURL += "/" + bucket[0]
		} else {
			var data bytes.Buffer
			writer := multipart.NewWriter(&data)
			for _, hash := range bucket {
				file := files[hash]
				header := make(textproto.MIMEHeader)
				header.Set("Content-Disposition", `form-data; name="`+hash+`"; filename="`+hash+`"`)
				header.Set("Content-Type", workerAssetContentType(file.Name))
				part, err := writer.CreatePart(header)
				if err != nil {
					return "", ErrWorkerAssets
				}
				encoder := base64.NewEncoder(base64.StdEncoding, part)
				if _, err := encoder.Write(file.Content); err != nil {
					return "", ErrWorkerAssets
				}
				if err := encoder.Close(); err != nil {
					return "", ErrWorkerAssets
				}
			}
			if err := writer.Close(); err != nil {
				return "", ErrWorkerAssets
			}
			body, contentType = &data, writer.FormDataContentType()
			uploadURL += "?base64=true"
		}
		var result struct {
			JWT string `json:"jwt"`
		}
		if _, err := c.Do(ctx, session.JWT, http.MethodPost, uploadURL, contentType, body, &result); err != nil {
			return "", err
		}
		if result.JWT != "" {
			if !validAssetsJWT(result.JWT) {
				return "", &Error{Status: 200}
			}
			completion = result.JWT
		}
		completed += len(bucket)
		if progress != nil {
			if err := progress(completed, count); err != nil {
				return "", err
			}
		}
	}
	if completion == "" {
		return "", &Error{Status: 200}
	}
	return completion, ctx.Err()
}

func workerAssetContentType(name string) string {
	if value := mime.TypeByExtension(path.Ext(name)); value != "" {
		return value
	}
	return "application/null"
}

func workerAssetsMetadata(assets WorkerAssets, jwt string) map[string]any {
	return map[string]any{"jwt": jwt, "config": assets.Config}
}
