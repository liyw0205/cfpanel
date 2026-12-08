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
	"unicode/utf8"
)

const KVPageSize = 100
const KVValueLimit = 25 << 20

var ErrKVInput = errors.New("KV 键名、前缀、值、元数据或分页参数无效")
var ErrKVValueLimit = errors.New("KV 值超出读取或导出大小限制，请缩小导出前缀范围")

type KVKey struct {
	Name       string          `json:"name"`
	Expiration *int64          `json:"expiration,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type KVKeysPage struct {
	Items  []KVKey `json:"items"`
	Cursor string  `json:"cursor"`
}

func ValidKVKey(key string) bool {
	return key != "" && key != "." && key != ".." && ValidKVPrefix(key)
}

func ValidKVPrefix(prefix string) bool {
	return utf8.ValidString(prefix) && len(prefix) <= 512 && !strings.ContainsRune(prefix, 0)
}

func ValidKVCursor(cursor string) bool {
	return utf8.ValidString(cursor) && len(cursor) <= 4096 && !strings.ContainsAny(cursor, "\x00\r\n")
}

func kvEndpoint(accountID, namespaceID string) (string, error) {
	base, err := resourceEndpoint(accountID, "kv_namespace")
	if err != nil || !ValidResourceReference("kv_namespace", namespaceID, "") {
		return "", ErrWorkerResource
	}
	return base + "/" + namespaceID, nil
}

func (c *Client) ListKVKeys(ctx context.Context, token, accountID, namespaceID, prefix, cursor string) (KVKeysPage, error) {
	endpoint, err := kvEndpoint(accountID, namespaceID)
	if err != nil {
		return KVKeysPage{}, err
	}
	if !ValidKVPrefix(prefix) || !ValidKVCursor(cursor) {
		return KVKeysPage{}, ErrKVInput
	}
	query := url.Values{"limit": {strconv.Itoa(KVPageSize)}, "prefix": {prefix}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var keys []KVKey
	info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/keys?"+query.Encode(), nil, &keys)
	if err != nil {
		return KVKeysPage{}, err
	}
	if keys == nil || len(keys) > KVPageSize || !info.cursorPresent || !ValidKVCursor(info.Cursor) || info.Cursor != "" && info.Cursor == cursor {
		return KVKeysPage{}, ErrResourceListIncomplete
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if !ValidKVKey(key.Name) || !strings.HasPrefix(key.Name, prefix) || seen[key.Name] || len(key.Metadata) > 1024 || key.Expiration != nil && (*key.Expiration < 1 || *key.Expiration > 1<<53-1) {
			return KVKeysPage{}, ErrResourceListIncomplete
		}
		seen[key.Name] = true
	}
	return KVKeysPage{Items: keys, Cursor: info.Cursor}, nil
}

type KVValue struct {
	Data       []byte
	Expiration *int64
}

// The value endpoint returns raw bytes, even when those bytes look like an API error.
func (c *Client) ReadKVValue(ctx context.Context, token, accountID, namespaceID, key string, limit int64) (KVValue, error) {
	endpoint, err := kvEndpoint(accountID, namespaceID)
	if err != nil {
		return KVValue{}, err
	}
	if !ValidKVKey(key) || limit < 0 || limit > KVValueLimit {
		return KVValue{}, ErrKVInput
	}
	res, err := c.request(ctx, token, http.MethodGet, endpoint+"/values/"+url.PathEscape(key), "", nil, http.Header{"Accept": {"application/octet-stream"}})
	if err != nil {
		return KVValue{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return KVValue{}, &Error{Status: res.StatusCode}
	}
	if res.ContentLength > limit {
		return KVValue{}, ErrKVValueLimit
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return KVValue{}, ctx.Err()
		}
		return KVValue{}, &Error{Status: res.StatusCode, InvalidResponse: true}
	}
	if int64(len(data)) > limit {
		return KVValue{}, ErrKVValueLimit
	}
	value := KVValue{Data: data}
	if raw := res.Header.Get("Expiration"); raw != "" {
		expires, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || expires < 1 || expires > 1<<53-1 {
			return KVValue{}, &Error{Status: res.StatusCode, InvalidResponse: true}
		}
		value.Expiration = &expires
	}
	return value, nil
}
