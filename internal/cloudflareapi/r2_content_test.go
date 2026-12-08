package cloudflareapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestR2RawObjectsPaginationAndIdentity(t *testing.T) {
	account, key, mode := strings.Repeat("a", 32), "目录/../%?#\\name", "normal"
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	_, _ = zw.Write([]byte("stored-compressed-content"))
	_ = zw.Close()
	object := R2Object{Key: key, Size: int64(compressed.Len()), ETag: "aabb-2", LastModified: "2026-12-09T12:00:00Z", StorageClass: "InfrequentAccess", HTTPMetadata: json.RawMessage(`{"contentEncoding":"gzip"}`), CustomMetadata: json.RawMessage(`{"source":"fixture"}`)}
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer r2-fixture" || r.Header.Get("Cf-R2-Jurisdiction") != "eu" {
			t.Error("incorrect scoped read")
		}
		if strings.HasSuffix(r.URL.Path, "/objects") {
			if r.URL.Query().Get("prefix") != "目录/" || r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("cursor") != "opaque+/=" {
				t.Error("pagination protocol changed", r.URL.RawQuery)
			}
			data, _ := json.Marshal(object)
			var item map[string]any
			_ = json.Unmarshal(data, &item)
			cursor := "next"
			switch mode {
			case "missing-size":
				delete(item, "size")
			case "negative-size":
				item["size"] = -1
			case "missing-etag":
				delete(item, "etag")
			case "wrong-prefix":
				item["key"] = "other"
			case "repeat":
				cursor = "opaque+/="
			}
			items := []any{item}
			if mode == "duplicate" {
				items = append(items, item)
			}
			result := map[string]any{"success": true, "result": items, "result_info": map[string]string{"cursor": cursor}}
			if mode == "last-page" {
				result["result_info"] = map[string]any{"count": 1}
			}
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		if r.URL.Path != "/accounts/"+account+"/r2/buckets/test-bucket/objects/"+key || r.URL.RawQuery != "" || !strings.Contains(r.RequestURI, "%2F") || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("object identity/encoding changed", r.RequestURI)
		}
		if mode == "denied" {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"secret":"must-not-leak"}`)
			return
		}
		if mode == "redirect" {
			w.Header().Set("Location", "/must-not-follow")
			w.WriteHeader(302)
			return
		}
		w.Header().Set("ETag", `"aabb-2"`)
		if mode == "changed" {
			w.Header().Set("ETag", `"other"`)
		}
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(compressed.Bytes())
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	for _, next := range []string{"normal", "last-page", "missing-size", "negative-size", "missing-etag", "wrong-prefix", "repeat", "duplicate"} {
		mode = next
		page, err := client.ListR2Objects(context.Background(), "r2-fixture", account, "test-bucket", "eu", "目录/", "opaque+/=")
		if mode == "normal" || mode == "last-page" {
			if err != nil || len(page.Items) != 1 || page.Items[0].Size != object.Size || string(page.Items[0].CustomMetadata) != string(object.CustomMetadata) || (mode == "last-page" && page.Cursor != "") {
				t.Fatal("invalid page", page, err)
			}
		} else if err == nil {
			t.Fatal("invalid list accepted", mode)
		}
	}
	for _, next := range []string{"normal", "changed", "denied", "redirect"} {
		mode = next
		data, err := client.ReadR2Object(context.Background(), "r2-fixture", account, "test-bucket", "eu", object, R2ObjectLimit)
		if mode == "normal" {
			if err != nil || !bytes.Equal(data, compressed.Bytes()) {
				t.Fatal("object automatically decompressed", err)
			}
		} else if err == nil || data != nil || strings.Contains(err.Error(), "must-not-leak") {
			t.Fatal("failed read returned body", mode, err)
		}
	}
	before := requests
	if _, err := client.ReadR2Object(context.Background(), "r2-fixture", account, "test-bucket", "eu", object, 1); !errors.Is(err, ErrR2Limit) || requests != before {
		t.Fatal("limit not checked before read", err)
	}
	object.SSEC = true
	if _, err := client.ReadR2Object(context.Background(), "r2-fixture", account, "test-bucket", "eu", object, R2ObjectLimit); !errors.Is(err, ErrR2Encrypted) || requests != before {
		t.Fatal("SSEC should not be read", err)
	}
}
