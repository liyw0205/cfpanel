package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const R2PageSize = 100
const R2ObjectLimit = 64 << 20

var ErrR2Input = errors.New("R2 对象名称、前缀或分页参数无效")
var ErrR2Limit = errors.New("R2 读取或导出超限：最多 1000 个对象、64 MiB 原始内容、4 MiB 元数据，请缩小前缀范围")
var ErrR2Changed = errors.New("R2 对象或元数据在读取期间发生变化，请刷新后重试")
var ErrR2Encrypted = errors.New("此 R2 对象使用客户提供的加密密钥，面板暂不支持读取或导出")
var ErrR2Missing = errors.New("当前 R2 对象列表中未找到此对象，请刷新列表")

type R2Object struct {
	Key            string          `json:"key"`
	Size           int64           `json:"size"`
	ETag           string          `json:"etag"`
	LastModified   string          `json:"last_modified"`
	StorageClass   string          `json:"storage_class,omitempty"`
	SSEC           bool            `json:"ssec,omitempty"`
	HTTPMetadata   json.RawMessage `json:"http_metadata,omitempty"`
	CustomMetadata json.RawMessage `json:"custom_metadata,omitempty"`
}

type R2ObjectsPage struct {
	Items  []R2Object `json:"items"`
	Cursor string     `json:"cursor"`
}

func ValidR2Prefix(prefix string) bool {
	return utf8.ValidString(prefix) && len(prefix) <= 1024 && !strings.ContainsRune(prefix, 0)
}

func ValidR2Key(key string) bool { return key != "" && ValidR2Prefix(key) }

func ValidR2Cursor(cursor string) bool {
	return utf8.ValidString(cursor) && len(cursor) <= 4096 && !strings.ContainsAny(cursor, "\x00\r\n")
}

func r2ObjectsEndpoint(accountID, bucket, jurisdiction string) (string, error) {
	base, err := resourceEndpoint(accountID, "r2_bucket")
	if err != nil || !ValidResourceReference("r2_bucket", bucket, jurisdiction) {
		return "", ErrWorkerResource
	}
	return base + "/" + bucket + "/objects", nil
}

func validR2Metadata(data json.RawMessage) bool {
	if len(data) == 0 {
		return true
	}
	var values map[string]json.RawMessage
	return len(data) <= 64<<10 && json.Unmarshal(data, &values) == nil && values != nil
}

func validR2ETag(value string) bool {
	if len(value) == 0 || len(value) > 1024 {
		return false
	}
	for _, char := range value {
		if char < 0x21 || char > 0x7e || char == '"' || char == '\\' {
			return false
		}
	}
	return true
}

func (c *Client) ListR2Objects(ctx context.Context, token, accountID, bucket, jurisdiction, prefix, cursor string) (R2ObjectsPage, error) {
	endpoint, err := r2ObjectsEndpoint(accountID, bucket, jurisdiction)
	if err != nil {
		return R2ObjectsPage{}, err
	}
	if !ValidR2Prefix(prefix) || !ValidR2Cursor(cursor) {
		return R2ObjectsPage{}, ErrR2Input
	}
	query := url.Values{"per_page": {strconv.Itoa(R2PageSize)}, "prefix": {prefix}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var raw []struct {
		R2Object
		Size *int64 `json:"size"`
	}
	info, err := c.do(ctx, token, http.MethodGet, endpoint+"?"+query.Encode(), "", nil, resourceHeaders("r2_bucket", jurisdiction), &raw)
	if err != nil {
		return R2ObjectsPage{}, err
	}
	// The official CursorPagination protocol allows an omitted cursor on its final page.
	if raw == nil || len(raw) > R2PageSize || !ValidR2Cursor(info.Cursor) || info.Cursor != "" && info.Cursor == cursor {
		return R2ObjectsPage{}, ErrResourceListIncomplete
	}
	seen := map[string]bool{}
	objects := make([]R2Object, 0, len(raw))
	for _, item := range raw {
		if item.Size == nil {
			return R2ObjectsPage{}, ErrResourceListIncomplete
		}
		object := item.R2Object
		object.Size = *item.Size
		_, dateErr := time.Parse(time.RFC3339Nano, object.LastModified)
		if !ValidR2Key(object.Key) || !strings.HasPrefix(object.Key, prefix) || seen[object.Key] || object.Size < 0 || object.Size > 1<<53-1 || !validR2ETag(object.ETag) || dateErr != nil || !validR2Metadata(object.HTTPMetadata) || !validR2Metadata(object.CustomMetadata) {
			return R2ObjectsPage{}, ErrResourceListIncomplete
		}
		seen[object.Key] = true
		objects = append(objects, object)
	}
	return R2ObjectsPage{Items: objects, Cursor: info.Cursor}, nil
}

func (c *Client) FindR2Object(ctx context.Context, token, accountID, bucket, jurisdiction, key string) (R2Object, error) {
	if !ValidR2Key(key) {
		return R2Object{}, ErrR2Input
	}
	cursor, seen := "", map[string]bool{}
	for pageNumber := 0; pageNumber < 100; pageNumber++ {
		page, err := c.ListR2Objects(ctx, token, accountID, bucket, jurisdiction, key, cursor)
		if err != nil {
			return R2Object{}, err
		}
		for _, object := range page.Items {
			if object.Key == key {
				return object, nil
			}
		}
		if page.Cursor == "" {
			return R2Object{}, ErrR2Missing
		}
		if seen[page.Cursor] {
			return R2Object{}, ErrResourceListIncomplete
		}
		seen[page.Cursor], cursor = true, page.Cursor
	}
	return R2Object{}, ErrResourceListIncomplete
}

// Compare the raw body with the listing identity; compressed objects stay compressed.
func (c *Client) ReadR2Object(ctx context.Context, token, accountID, bucket, jurisdiction string, object R2Object, limit int64) ([]byte, error) {
	endpoint, err := r2ObjectsEndpoint(accountID, bucket, jurisdiction)
	if err != nil {
		return nil, err
	}
	if !ValidR2Key(object.Key) || !validR2ETag(object.ETag) || object.Size < 0 || limit < 0 || limit > R2ObjectLimit {
		return nil, ErrR2Input
	}
	if object.SSEC {
		return nil, ErrR2Encrypted
	}
	if object.Size > limit {
		return nil, ErrR2Limit
	}
	headers := http.Header{"Accept": {"application/octet-stream"}, "Accept-Encoding": {"identity"}}
	for name, values := range resourceHeaders("r2_bucket", jurisdiction) {
		headers[name] = values
	}
	key := url.PathEscape(object.Key)
	if key == "." || key == ".." {
		key = strings.ReplaceAll(key, ".", "%2E")
	}
	res, err := c.request(ctx, token, http.MethodGet, endpoint+"/"+key, "", nil, headers)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Status: res.StatusCode}
	}
	if res.Uncompressed || res.Header.Get("ETag") != `"`+object.ETag+`"` || res.ContentLength >= 0 && res.ContentLength != object.Size {
		return nil, ErrR2Changed
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, min(limit, object.Size)+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{Status: res.StatusCode, InvalidResponse: true}
	}
	if int64(len(data)) != object.Size {
		return nil, ErrR2Changed
	}
	return data, nil
}
