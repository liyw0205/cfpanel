package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestR2WriteHeadersKeyAndNoReplay(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasSuffix(r.RequestURI, "/objects/%2E%2E") || r.Header.Get("Cf-R2-Jurisdiction") != "eu" || r.Header.Get("Cf-R2-Data-Catalog-Check") != "true" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unsafe request", r.RequestURI)
		}
		if r.Method == "PUT" {
			data, _ := io.ReadAll(r.Body)
			if string(data) != "raw" || r.Header.Get("Content-Type") != "" || r.Header.Get("Cf-R2-Storage-Class") != "Standard" {
				t.Error("altered upload")
			}
		}
		w.WriteHeader(503)
		fmt.Fprint(w, `{"success":false,"errors":[{"message":"private-upstream"}]}`)
	}))
	defer upstream.Close()
	c := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	if err := c.WriteR2Object(context.Background(), "fixture", strings.Repeat("a", 32), "site-data", "eu", R2Write{Key: "..", Data: []byte("raw"), StorageClass: "Standard"}); err == nil || strings.Contains(err.Error(), "private-upstream") {
		t.Fatal("write error", err)
	}
	if err := c.DeleteR2Object(context.Background(), "fixture", strings.Repeat("a", 32), "site-data", "eu", ".."); err == nil {
		t.Fatal("delete succeeded")
	}
	if calls != 2 {
		t.Fatal("retried remote mutation", calls)
	}
	for _, raw := range []string{`null`, `{"unknown":"x"}`, `{"contentType":"x\r\ny"}`, `{"contentType":123}`, `{"cacheExpiry":"2030-01-01T00:00:00.001Z"}`} {
		if _, _, err := NormalizeR2Metadata(json.RawMessage(raw)); err == nil {
			t.Fatal("unsupported headers accepted", raw)
		}
	}
	raw, headers, err := NormalizeR2Metadata(json.RawMessage(`{"cacheExpiry":"2030-01-01T08:00:00+08:00","contentLanguage":"en","contentDisposition":"attachment"}`))
	if err != nil || headers.Get("Expires") != "Tue, 01 Jan 2030 00:00:00 GMT" || !strings.Contains(string(raw), "2030-01-01T00:00:00Z") {
		t.Fatal("header mapping", string(raw), headers, err)
	}
}
