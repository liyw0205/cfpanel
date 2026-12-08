package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type d1Transport func(*http.Request) (*http.Response, error)

func (f d1Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestD1ExportProtocolAndPrivateDownload(t *testing.T) {
	account, database, signed := strings.Repeat("a", 32), "11111111-2222-4333-8444-555555555555", "https://download.example.test/result.sql?signature=private-fixture"
	mode, calls := "active", 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Output   string `json:"output_format"`
			Bookmark string `json:"current_bookmark"`
			Options  struct {
				Compatibility string   `json:"compatibility"`
				NoData        bool     `json:"no_data"`
				NoSchema      bool     `json:"no_schema"`
				Tables        []string `json:"tables"`
			} `json:"dump_options"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.Method != "POST" || body.Output != "polling" || body.Options.Compatibility != "d1" || !body.Options.NoData || body.Options.NoSchema || len(body.Options.Tables) != 1 || body.Options.Tables[0] != "users" {
			t.Error("wrong export protocol")
		}
		if mode != "active" && body.Bookmark != "opaque-bookmark" {
			t.Error("poll omitted bookmark")
		}
		if mode == "error" {
			fmt.Fprint(w, `{"success":true,"result":{"success":true,"type":"export","status":"error","error":"private-sql"}}`)
			return
		}
		result := map[string]any{"success": true, "type": "export", "status": mode, "at_bookmark": "opaque-bookmark", "messages": []string{"private-message"}}
		if mode == "complete" {
			result["result"] = map[string]string{"signed_url": signed, "filename": "../../untrusted.sql"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	c := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	options := D1ExportOptions{Table: "users", Mode: "schema"}
	for _, next := range []string{"active", "complete", "error", "unknown"} {
		mode = next
		bookmark := "opaque-bookmark"
		if next == "active" {
			bookmark = ""
		}
		result, err := c.D1Export(context.Background(), "d1-fixture", account, database, options, bookmark)
		if next == "active" || next == "complete" {
			if err != nil || result.Status != next {
				t.Fatal(result, err)
			}
		} else if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("unsafe export status", result, err)
		}
	}
	if calls != 4 {
		t.Fatal("export retried")
	}
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(signed)
	jar.SetCookies(u, []*http.Cookie{{Name: "secret", Value: "cookie-fixture"}})
	downloadCalls := 0
	c.HTTP = &http.Client{Jar: jar, Transport: d1Transport(func(r *http.Request) (*http.Response, error) {
		downloadCalls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.String() != signed {
			t.Error("download leaked credentials or changed signed URL")
		}
		if mode == "transport" {
			return nil, fmt.Errorf("do not expose %s", signed)
		}
		res := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("CREATE TABLE t(id INTEGER);")), ContentLength: -1, Request: r}
		if mode == "redirect" {
			res.StatusCode = 302
			res.Header.Set("Location", "https://must-not-follow.test/")
		}
		if mode == "large" {
			res.ContentLength = D1ExportLimit + 1
		}
		return res, nil
	})}
	for _, next := range []string{"ok", "redirect", "large", "transport"} {
		mode = next
		data, err := c.DownloadD1Export(context.Background(), signed)
		if next == "ok" {
			if err != nil || string(data) != "CREATE TABLE t(id INTEGER);" {
				t.Fatal(err)
			}
		} else if err == nil || len(data) != 0 || strings.Contains(err.Error(), "signature") {
			t.Fatal("unsafe/incomplete download", err)
		}
		if next == "large" && !errors.Is(err, ErrD1ExportLimit) {
			t.Fatal(err)
		}
	}
	if downloadCalls != 4 {
		t.Fatal("download retried or followed redirect")
	}
	for _, invalid := range []string{"http://example.test/a", "https://user:pass@example.test/a", "https://127.0.0.1/a", "https://localhost/a", "https://example.test:444/a", signed + "#fragment"} {
		if _, err := c.DownloadD1Export(context.Background(), invalid); err == nil {
			t.Fatal("invalid URL accepted")
		}
	}
	if downloadCalls != 4 {
		t.Fatal("invalid URL reached transport")
	}
}
