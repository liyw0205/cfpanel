package panelupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/web"
)

type uiTransport func(*http.Request) (*http.Response, error)

func (f uiTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type uiBody struct {
	io.Reader
	read   int
	closed bool
}

func (b *uiBody) Read(data []byte) (int, error) {
	n, err := b.Reader.Read(data)
	b.read += n
	return n, err
}

func (b *uiBody) Close() error { b.closed = true; return nil }

func TestStaticAssetResponseIsBoundedPrivateAndAlwaysClosed(t *testing.T) {
	for _, scenario := range []string{"valid", "root", "oversized", "truncated", "changed", "wrong MIME", "status", "length", "encoding"} {
		t.Run(scenario, func(t *testing.T) {
			data := "expected bytes"
			hash := sha256.Sum256([]byte(data))
			asset := web.Asset{Path: "assets/app.js", Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:])}
			contentType, wantPath := "text/javascript; charset=utf-8", "/assets/app.js"
			if scenario == "root" {
				asset.Path, contentType, wantPath = "index.html", "text/html; charset=utf-8", "/"
			}
			actual := data
			switch scenario {
			case "oversized":
				actual += strings.Repeat("x", 1<<20)
			case "truncated":
				actual = actual[:len(actual)-1]
			case "changed":
				actual = strings.Repeat("x", len(actual))
			case "wrong MIME":
				contentType = "text/html"
			}
			body := &uiBody{Reader: strings.NewReader(actual)}
			client := &http.Client{Transport: uiTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != "http://127.0.0.1:19119"+wantPath || r.Header.Get("X-CFPanel-Control") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Cache-Control") != "no-cache" {
					t.Errorf("unsafe static request: %s %v", r.URL, r.Header)
				}
				resp := &http.Response{StatusCode: 200, Body: body, ContentLength: -1, Header: http.Header{"Content-Type": {contentType}}}
				switch scenario {
				case "status":
					resp.StatusCode = 404
				case "length":
					resp.ContentLength = asset.Size + 1
				case "encoding":
					resp.Header.Set("Content-Encoding", "gzip")
				}
				return resp, nil
			})}
			err := verifyStaticAsset(context.Background(), client, "127.0.0.1:19119", asset)
			valid := scenario == "valid" || scenario == "root"
			if valid && err != nil || !valid && err == nil {
				t.Fatalf("unexpected static result: %v", err)
			}
			if !body.closed || int64(body.read) > asset.Size+1 {
				t.Fatalf("response not closed or read exceeded bound: closed=%v bytes=%d", body.closed, body.read)
			}
		})
	}
}
