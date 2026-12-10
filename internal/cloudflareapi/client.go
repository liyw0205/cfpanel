package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const BaseURL = "https://api.cloudflare.com/client/v4"
const responseLimit = 16 << 20

var idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func ValidAccountID(id string) bool { return idPattern.MatchString(id) }

// Error deliberately excludes upstream messages, which may echo submitted secrets.
type Error struct {
	Status          int
	Codes           []int
	InvalidResponse bool
}

func (e *Error) Error() string {
	if e.InvalidResponse {
		return "Cloudflare API 返回了不完整或无效响应，请稍后重试"
	}
	message := "Cloudflare API 返回了无效响应"
	switch e.Status {
	case 401:
		message = "Cloudflare API Token 无效或已失效"
	case 403:
		message = "Cloudflare API Token 缺少所选账号或操作的权限"
		for _, code := range e.Codes {
			if code == 10000 {
				message = "Cloudflare 拒绝了所选账号或操作的 API 访问，请检查 Token 的账号资源范围及对应服务权限"
				break
			}
		}
	case 404:
		message = "Cloudflare 资源不存在或当前 Token 无权访问"
	case 429:
		message = "Cloudflare API 请求过于频繁，请稍后重试"
	case 0:
		message = "暂时无法连接 Cloudflare API，请稍后重试"
	default:
		if e.Status >= 500 {
			message = "Cloudflare API 暂时不可用，请稍后重试"
		}
	}
	if len(e.Codes) > 0 {
		return fmt.Sprintf("%s（代码 %v）", message, e.Codes)
	}
	return message
}

type PageInfo struct {
	Cursor        string `json:"cursor"`
	Page          int    `json:"page"`
	PerPage       int    `json:"per_page"`
	TotalPages    int    `json:"total_pages"`
	TotalCount    int    `json:"total_count"`
	cursorPresent bool
}

func (p *PageInfo) UnmarshalJSON(data []byte) error {
	type plain PageInfo
	var raw struct {
		plain
		Cursor *string `json:"cursor"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = PageInfo(raw.plain)
	p.cursorPresent = raw.Cursor != nil
	if raw.Cursor != nil {
		p.Cursor = *raw.Cursor
	}
	return nil
}

type Client struct {
	HTTP    *http.Client
	BaseURL string
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, BaseURL: BaseURL}
}

// Do never retries mutations and never follows redirects with a bearer token.
func (c *Client) Do(ctx context.Context, token, method, endpoint, contentType string, body io.Reader, dst any) (PageInfo, error) {
	return c.do(ctx, token, method, endpoint, contentType, body, nil, dst)
}

func (c *Client) request(ctx context.Context, token, method, endpoint, contentType string, body io.Reader, headers http.Header) (*http.Response, error) {
	if !strings.HasPrefix(endpoint, "/") || strings.HasPrefix(endpoint, "//") || strings.ContainsAny(endpoint, "\\\r\n#") {
		return nil, errors.New("invalid Cloudflare API path")
	}
	base, err := url.Parse(c.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, errors.New("invalid Cloudflare API base URL")
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.BaseURL, "/")+endpoint, body)
	if err != nil {
		return nil, &Error{}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for name, values := range headers {
		req.Header[name] = values
	}
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{}
	}
	return res, nil
}

func (c *Client) do(ctx context.Context, token, method, endpoint, contentType string, body io.Reader, headers http.Header, dst any) (PageInfo, error) {
	return c.doWithResponseLimit(ctx, token, method, endpoint, contentType, body, headers, dst, responseLimit)
}

func (c *Client) doWithResponseLimit(ctx context.Context, token, method, endpoint, contentType string, body io.Reader, headers http.Header, dst any, limit int64) (PageInfo, error) {
	var page PageInfo
	if limit < 1 {
		return page, &Error{InvalidResponse: true}
	}
	res, err := c.request(ctx, token, method, endpoint, contentType, body, headers)
	if err != nil {
		return page, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return page, &Error{Status: res.StatusCode, InvalidResponse: true}
	}
	var envelope struct {
		Success *bool           `json:"success"`
		Result  json.RawMessage `json:"result"`
		Info    PageInfo        `json:"result_info"`
		Errors  []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	parseErr := json.Unmarshal(data, &envelope)
	if parseErr != nil || envelope.Success == nil || !*envelope.Success || res.StatusCode < 200 || res.StatusCode >= 300 {
		apiErr := &Error{Status: res.StatusCode, InvalidResponse: parseErr != nil || envelope.Success == nil || *envelope.Success}
		for _, item := range envelope.Errors {
			if len(apiErr.Codes) < 8 {
				apiErr.Codes = append(apiErr.Codes, item.Code)
			}
		}
		return page, apiErr
	}
	if dst != nil {
		if len(envelope.Result) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Result), []byte("null")) || json.Unmarshal(envelope.Result, dst) != nil {
			return page, &Error{Status: res.StatusCode}
		}
	}
	return envelope.Info, nil
}

func (c *Client) JSON(ctx context.Context, token, method, endpoint string, body, dst any) (PageInfo, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return PageInfo{}, err
		}
		reader = bytes.NewReader(data)
	}
	return c.Do(ctx, token, method, endpoint, "application/json", reader, dst)
}
