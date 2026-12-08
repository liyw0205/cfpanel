package cloudflareapi

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const D1ExportLimit = 64 << 20

var ErrD1Export = errors.New("D1 云端导出失败；详情请在 Cloudflare 查看，不会自动重新发起导出")
var ErrD1Download = errors.New("D1 导出下载失败或链接已失效，可重新下载；过期后需重新导出")
var ErrD1ExportLimit = errors.New("D1 导出超过 64 MiB，请选择单表或仅结构导出；未返回不完整文件")

type D1ExportOptions struct {
	Table string `json:"table"`
	Mode  string `json:"mode"`
}

func (o D1ExportOptions) Valid() bool {
	return (o.Table == "" || ValidD1Table(o.Table)) && (o.Mode == "full" || o.Mode == "schema" || o.Mode == "data")
}

func ValidD1Bookmark(bookmark string) bool {
	return bookmark != "" && len(bookmark) <= 4096 && utf8.ValidString(bookmark) && !strings.ContainsAny(bookmark, "\x00\r\n")
}

type D1ExportStatus struct {
	Bookmark string `json:"at_bookmark"`
	Status   string `json:"status"`
	Type     string `json:"type"`
	Success  bool   `json:"success"`
	Result   struct {
		SignedURL string `json:"signed_url"`
	} `json:"result"`
}

func (c *Client) D1Export(ctx context.Context, token, accountID, databaseID string, options D1ExportOptions, bookmark string) (D1ExportStatus, error) {
	endpoint, err := d1Endpoint(accountID, databaseID)
	if err != nil {
		return D1ExportStatus{}, err
	}
	if !options.Valid() || bookmark != "" && !ValidD1Bookmark(bookmark) {
		return D1ExportStatus{}, ErrD1Input
	}
	tables := []string{}
	if options.Table != "" {
		tables = append(tables, options.Table)
	}
	body := map[string]any{"output_format": "polling", "dump_options": map[string]any{"compatibility": "d1", "no_data": options.Mode == "schema", "no_schema": options.Mode == "data", "tables": tables}}
	if bookmark != "" {
		body["current_bookmark"] = bookmark
	}
	var result D1ExportStatus
	_, err = c.JSON(ctx, token, http.MethodPost, endpoint+"/export", body, &result)
	if err != nil {
		return D1ExportStatus{}, err
	}
	if !result.Success || result.Status == "error" {
		return D1ExportStatus{}, ErrD1Export
	}
	if result.Type != "export" || !ValidD1Bookmark(result.Bookmark) || result.Status != "active" && result.Status != "complete" || result.Status == "complete" && !validD1DownloadURL(result.Result.SignedURL) {
		return D1ExportStatus{}, &Error{Status: 200, InvalidResponse: true}
	}
	return result, nil
}

func validD1DownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 16384 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate()) {
		return false
	}
	return true
}

// The URL comes exclusively from the authenticated export response, never from a panel request.
// Signed URLs and upstream bodies must not reach task logs, errors, or configuration backups.
func (c *Client) DownloadD1Export(ctx context.Context, signedURL string) ([]byte, error) {
	if !validD1DownloadURL(signedURL) {
		return nil, ErrD1Download
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		return nil, ErrD1Download
	}
	client := *c.HTTP
	client.Timeout, client.Jar = 2*time.Minute, nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, ErrD1Download
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ErrD1Download
	}
	if res.ContentLength > D1ExportLimit {
		return nil, ErrD1ExportLimit
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, D1ExportLimit+1))
	if err != nil || len(data) == 0 {
		return nil, ErrD1Download
	}
	if len(data) > D1ExportLimit {
		return nil, ErrD1ExportLimit
	}
	return data, nil
}
