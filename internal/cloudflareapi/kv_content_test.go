package cloudflareapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKVContentRawValuesAndCursor(t *testing.T) {
	account, namespace := strings.Repeat("a", 32), strings.Repeat("b", 32)
	key := "路径/../x%?#\\:"
	mode := "value"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer kv-fixture" {
			t.Error("unexpected write or credential")
		}
		if strings.HasSuffix(r.URL.Path, "/keys") {
			if r.URL.Query().Get("prefix") != "pre/" || r.URL.Query().Get("limit") != "100" || r.URL.Query().Get("cursor") != "opaque+/=" {
				t.Error("cursor/prefix were not preserved")
			}
			switch mode {
			case "repeat":
				fmt.Fprint(w, `{"success":true,"result":[],"result_info":{"cursor":"opaque+/="}}`)
			case "null":
				fmt.Fprint(w, `{"success":true,"result":null}`)
			case "missing-cursor":
				fmt.Fprint(w, `{"success":true,"result":[]}`)
			case "duplicate":
				fmt.Fprint(w, `{"success":true,"result":[{"name":"pre/a"},{"name":"pre/a"}]}`)
			default:
				fmt.Fprint(w, `{"success":true,"result":[{"name":"pre/a","metadata":{"n":9007199254740993}}],"result_info":{"cursor":"next"}}`)
			}
			return
		}
		if r.URL.Path != "/accounts/"+account+"/storage/kv/namespaces/"+namespace+"/values/"+key || r.URL.RawQuery != "" || !strings.Contains(r.RequestURI, "%2F") {
			t.Error("key was not encoded as one path segment", r.RequestURI)
		}
		switch mode {
		case "error":
			w.WriteHeader(403)
			fmt.Fprint(w, `{"success":false,"errors":[{"message":"secret-fixture"}]}`)
		case "redirect":
			w.Header().Set("Location", "/must-not-follow")
			w.WriteHeader(302)
		case "binary":
			w.Header().Set("Expiration", "1900000000")
			_, _ = w.Write([]byte{0, 255, 1})
		case "large":
			fmt.Fprint(w, "1234")
		default:
			fmt.Fprint(w, `{"success":false,"result":"this is stored data"}`)
		}
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	ctx := context.Background()
	for _, next := range []string{"value", "binary", "large", "error", "redirect"} {
		mode = next
		limit := int64(KVValueLimit)
		if mode == "large" {
			limit = 3
		}
		value, err := client.ReadKVValue(ctx, "kv-fixture", account, namespace, key, limit)
		switch mode {
		case "value":
			if err != nil || !strings.Contains(string(value.Data), "this is stored data") {
				t.Fatal("raw JSON mistaken for API envelope", err)
			}
		case "binary":
			if err != nil || !bytes.Equal(value.Data, []byte{0, 255, 1}) || value.Expiration == nil || *value.Expiration != 1900000000 {
				t.Fatal("binary/expiration changed", value, err)
			}
		case "large":
			if !errors.Is(err, ErrKVValueLimit) || value.Data != nil {
				t.Fatal("oversize returned partial content", err)
			}
		default:
			if err == nil || strings.Contains(err.Error(), "secret-fixture") || value.Data != nil {
				t.Fatal("error leaked content or redirect followed", err)
			}
		}
	}
	for _, next := range []string{"normal", "repeat", "null", "duplicate", "missing-cursor"} {
		mode = next
		page, err := client.ListKVKeys(ctx, "kv-fixture", account, namespace, "pre/", "opaque+/=")
		if mode == "normal" {
			if err != nil || page.Cursor != "next" || len(page.Items) != 1 || string(page.Items[0].Metadata) != `{"n":9007199254740993}` {
				t.Fatal("metadata precision/cursor changed", page, err)
			}
		} else if err == nil {
			t.Fatal("incomplete page accepted", mode)
		}
	}
}
