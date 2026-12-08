package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const D1ImportLimit = 64 << 20

var ErrD1Import = errors.New("D1 云端 SQL 执行失败，请在 Cloudflare 查看详情；未自动重试")
var ErrD1Upload = errors.New("D1 SQL 文件上传或校验失败，尚未提交执行")

type D1ImportResult struct {
	Queries int64 `json:"num_queries"`
	Meta    struct {
		RowsRead    int64 `json:"rows_read"`
		RowsWritten int64 `json:"rows_written"`
	} `json:"meta"`
}

type D1ImportStatus struct {
	Bookmark  string         `json:"at_bookmark"`
	Status    string         `json:"status"`
	Type      string         `json:"type"`
	Success   bool           `json:"success"`
	Filename  string         `json:"filename,omitempty"`
	UploadURL string         `json:"upload_url,omitempty"`
	Result    D1ImportResult `json:"result"`
}

func D1ImportETag(data []byte) string { return fmt.Sprintf("%x", md5.Sum(data)) }

// init can start execution when Cloudflare already has the file. Never retry it automatically.
func (c *Client) D1Import(ctx context.Context, token, accountID, databaseID, action, etag, filename, bookmark string) (D1ImportStatus, error) {
	endpoint, err := d1Endpoint(accountID, databaseID)
	if err != nil {
		return D1ImportStatus{}, err
	}
	body := map[string]string{"action": action}
	switch action {
	case "init", "ingest":
		if !idPattern.MatchString(etag) || action == "ingest" && (filename == "" || len(filename) > 4096 || strings.ContainsAny(filename, "\x00\r\n")) {
			return D1ImportStatus{}, ErrD1Input
		}
		body["etag"] = etag
		if action == "ingest" {
			body["filename"] = filename
		}
	case "poll":
		if !ValidD1Bookmark(bookmark) {
			return D1ImportStatus{}, ErrD1Input
		}
		body["current_bookmark"] = bookmark
	default:
		return D1ImportStatus{}, ErrD1Input
	}
	var raw json.RawMessage
	_, err = c.JSON(ctx, token, http.MethodPost, endpoint+"/import", body, &raw)
	if err != nil {
		return D1ImportStatus{}, err
	}
	var result D1ImportStatus
	if json.Unmarshal(raw, &result) != nil {
		return result, &Error{Status: 200, InvalidResponse: true}
	}
	if result.Status == "complete" {
		var completion struct {
			Result *struct {
				Queries *int64 `json:"num_queries"`
				Meta    *struct {
					RowsRead    *int64 `json:"rows_read"`
					RowsWritten *int64 `json:"rows_written"`
				} `json:"meta"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &completion) != nil || completion.Result == nil || completion.Result.Queries == nil || completion.Result.Meta == nil || completion.Result.Meta.RowsRead == nil || completion.Result.Meta.RowsWritten == nil {
			return D1ImportStatus{}, &Error{Status: 200, InvalidResponse: true}
		}
	}
	if action == "init" && result.UploadURL != "" && result.Status == "" && result.Bookmark == "" && result.Filename != "" && len(result.Filename) <= 4096 && !strings.ContainsAny(result.Filename, "\x00\r\n") && validD1DownloadURL(result.UploadURL) {
		return result, nil
	}
	if result.Type != "import" || !ValidD1Bookmark(result.Bookmark) || action == "poll" && result.Bookmark != bookmark || result.UploadURL != "" || result.Status != "active" && result.Status != "complete" && result.Status != "error" || result.Status != "error" && !result.Success || result.Result.Queries < 0 || result.Result.Meta.RowsRead < 0 || result.Result.Meta.RowsWritten < 0 {
		return D1ImportStatus{}, &Error{Status: 200, InvalidResponse: true}
	}
	return result, nil
}

// The signed URL is only accepted from the authenticated init response and never persisted.
func (c *Client) UploadD1Import(ctx context.Context, signedURL string, data []byte) error {
	if !validD1DownloadURL(signedURL) || len(data) == 0 || len(data) > D1ImportLimit {
		return ErrD1Upload
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, signedURL, bytes.NewReader(data))
	if err != nil {
		return ErrD1Upload
	}
	client := *c.HTTP
	client.Timeout, client.Jar = 2*time.Minute, nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return ErrD1Upload
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Trim(res.Header.Get("ETag"), `"`) != D1ImportETag(data) {
		return ErrD1Upload
	}
	return nil
}
