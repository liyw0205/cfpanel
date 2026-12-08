package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrR2Metadata = errors.New("R2 对象含无法通过已确认 REST 协议原样写回的元数据或存储类型，请保留原对象；不自动丢弃元数据")

type R2Write struct {
	Key          string
	Data         []byte
	HTTPMetadata json.RawMessage
	StorageClass string
}

// Only the documented Wrangler HTTP headers are writable through this REST API.
func NormalizeR2Metadata(raw json.RawMessage) (json.RawMessage, http.Header, error) {
	values := map[string]string{}
	if len(raw) != 0 && (len(raw) > 16<<10 || json.Unmarshal(raw, &values) != nil || values == nil) {
		return nil, nil, ErrR2Metadata
	}
	headers := http.Header{}
	names := map[string]string{"contentType": "Content-Type", "contentDisposition": "Content-Disposition", "contentEncoding": "Content-Encoding", "contentLanguage": "Content-Language", "cacheControl": "Cache-Control", "cacheExpiry": "Expires"}
	for key, value := range values {
		name := names[key]
		if name == "" || value == "" {
			return nil, nil, ErrR2Metadata
		}
		for _, c := range value {
			if c < 0x20 || c > 0x7e {
				return nil, nil, ErrR2Metadata
			}
		}
		if key == "cacheExpiry" {
			date, err := time.Parse(time.RFC3339Nano, value)
			if err != nil || date.Nanosecond() != 0 {
				return nil, nil, ErrR2Metadata
			}
			values[key] = date.UTC().Format(time.RFC3339)
			value = date.UTC().Format(http.TimeFormat)
		}
		headers.Set(name, value)
	}
	canonical, _ := json.Marshal(values)
	return canonical, headers, nil
}

func R2WritableMetadata(object R2Object) (json.RawMessage, error) {
	if object.SSEC {
		return nil, ErrR2Encrypted
	}
	if object.StorageClass != "Standard" && object.StorageClass != "InfrequentAccess" {
		return nil, ErrR2Metadata
	}
	if len(object.CustomMetadata) > 0 {
		var values map[string]json.RawMessage
		if json.Unmarshal(object.CustomMetadata, &values) != nil || values == nil || len(values) != 0 {
			return nil, ErrR2Metadata
		}
	}
	raw, _, err := NormalizeR2Metadata(object.HTTPMetadata)
	return raw, err
}

func r2ObjectKeyPath(key string) string {
	key = url.PathEscape(key)
	if key == "." || key == ".." {
		key = strings.ReplaceAll(key, ".", "%2E")
	}
	return key
}

func (c *Client) WriteR2Object(ctx context.Context, token, account, bucket, jurisdiction string, value R2Write) error {
	endpoint, err := r2ObjectsEndpoint(account, bucket, jurisdiction)
	if err != nil {
		return err
	}
	if !ValidR2Key(value.Key) || len(value.Data) > R2ObjectLimit {
		return ErrR2Input
	}
	_, headers, err := NormalizeR2Metadata(value.HTTPMetadata)
	if err != nil {
		return err
	}
	if value.StorageClass != "Standard" && value.StorageClass != "InfrequentAccess" {
		return ErrR2Metadata
	}
	for key, values := range resourceHeaders("r2_bucket", jurisdiction) {
		headers[key] = values
	}
	headers.Set("Cf-R2-Storage-Class", value.StorageClass)
	headers.Set("Cf-R2-Data-Catalog-Check", "true")
	// Do not inject a default content type: an absent stored value must remain absent.
	_, err = c.do(ctx, token, http.MethodPut, endpoint+"/"+r2ObjectKeyPath(value.Key), "", bytes.NewReader(value.Data), headers, nil)
	return err
}

func (c *Client) DeleteR2Object(ctx context.Context, token, account, bucket, jurisdiction, key string) error {
	endpoint, err := r2ObjectsEndpoint(account, bucket, jurisdiction)
	if err != nil {
		return err
	}
	if !ValidR2Key(key) {
		return ErrR2Input
	}
	headers := http.Header{"Cf-R2-Data-Catalog-Check": {"true"}}
	for name, values := range resourceHeaders("r2_bucket", jurisdiction) {
		headers[name] = values
	}
	_, err = c.do(ctx, token, http.MethodDelete, endpoint+"/"+r2ObjectKeyPath(key), "", nil, headers, nil)
	return err
}
