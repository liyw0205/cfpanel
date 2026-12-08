package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
)

type KVWrite struct {
	Key        string          `json:"key"`
	Data       []byte          `json:"-"`
	Metadata   json.RawMessage `json:"metadata"`
	Expiration *int64          `json:"expiration,omitempty"`
}

func (c *Client) ReadKVMetadata(ctx context.Context, token, accountID, namespaceID, key string) (json.RawMessage, error) {
	endpoint, err := kvEndpoint(accountID, namespaceID)
	if err != nil || !ValidKVKey(key) {
		return nil, ErrKVInput
	}
	res, err := c.request(ctx, token, http.MethodGet, endpoint+"/metadata/"+url.PathEscape(key), "", nil, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	var envelope struct {
		Success *bool           `json:"success"`
		Result  json.RawMessage `json:"result"`
	}
	if err != nil || len(data) > responseLimit || json.Unmarshal(data, &envelope) != nil || envelope.Success == nil || !*envelope.Success || res.StatusCode != 200 {
		return nil, &Error{Status: res.StatusCode, InvalidResponse: res.StatusCode == 200}
	}
	if len(envelope.Result) == 0 || len(envelope.Result) > 1024 {
		return nil, &Error{Status: 200, InvalidResponse: true}
	}
	return envelope.Result, nil
}

// One bulk request, with no implicit retry or splitting into partially repeated batches.
func (c *Client) WriteKV(ctx context.Context, token, accountID, namespaceID string, writes []KVWrite) error {
	endpoint, err := kvEndpoint(accountID, namespaceID)
	if err != nil {
		return err
	}
	if len(writes) < 1 || len(writes) > 1000 {
		return ErrKVInput
	}
	items := make([]map[string]any, len(writes))
	total := 0
	seen := map[string]bool{}
	for index, write := range writes {
		total += len(write.Data)
		if !ValidKVKey(write.Key) || seen[write.Key] || len(write.Data) > KVValueLimit || total > 64<<20 || !json.Valid(write.Metadata) || len(write.Metadata) > 1024 {
			return ErrKVInput
		}
		seen[write.Key] = true
		items[index] = map[string]any{"key": write.Key, "value": base64.StdEncoding.EncodeToString(write.Data), "base64": true, "metadata": write.Metadata}
		if write.Expiration != nil {
			items[index]["expiration"] = *write.Expiration
		}
	}
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return c.kvBulk(ctx, token, http.MethodPut, endpoint+"/bulk", data, len(writes))
}

func (c *Client) DeleteKVKeys(ctx context.Context, token, accountID, namespaceID string, keys []string) error {
	endpoint, err := kvEndpoint(accountID, namespaceID)
	if err != nil {
		return err
	}
	if len(keys) < 1 || len(keys) > 1000 {
		return ErrKVInput
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if !ValidKVKey(key) || seen[key] {
			return ErrKVInput
		}
		seen[key] = true
	}
	data, _ := json.Marshal(keys)
	return c.kvBulk(ctx, token, http.MethodPost, endpoint+"/bulk/delete", data, len(keys))
}

func (c *Client) kvBulk(ctx context.Context, token, method, endpoint string, data []byte, count int) error {
	var result struct {
		Count  *int     `json:"successful_key_count"`
		Failed []string `json:"unsuccessful_keys"`
	}
	_, err := c.Do(ctx, token, method, endpoint, "application/json", bytes.NewReader(data), &result)
	if err != nil {
		return err
	}
	if result.Count == nil || *result.Count != count || result.Failed == nil || len(result.Failed) != 0 {
		return &Error{Status: 200, InvalidResponse: true}
	}
	return nil
}
