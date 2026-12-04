package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/panelupdate"
)

type sourceTransport func(*http.Request) (*http.Response, error)

func (f sourceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSourceAPIProbesSelectedCloudflaredVersionWithoutTasks(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	a.Cloudflared.AssetName = "cloudflared-linux-arm64"
	requests := 0
	a.Cloudflared.Releases.Client = &http.Client{Transport: sourceTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		var data []byte
		status := 200
		headers := make(http.Header)
		if requests == 1 {
			if r.URL.String() != "https://api.github.com/repos/cloudflare/cloudflared/releases/tags/2026.11.2" {
				t.Fatalf("wrong metadata: %s", r.URL)
			}
			data, _ = json.Marshal(cloudflared.Release{Tag: "2026.11.2", Assets: []cloudflared.Asset{{Name: a.Cloudflared.AssetName, Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64), URL: "https://github.com/cloudflare/cloudflared/releases/download/2026.11.2/cloudflared-linux-arm64"}}})
		} else {
			if requests != 2 || r.URL.String() != "https://ghfast.top/https://github.com/cloudflare/cloudflared/releases/download/2026.11.2/cloudflared-linux-arm64" || r.Method != http.MethodGet || r.Header.Get("Range") != "bytes=0-4095" {
				t.Fatalf("wrong asset request: %s", r.URL)
			}
			data = make([]byte, 4096)
			copy(data, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
			status = 206
			headers.Set("Content-Range", "bytes 0-4095/8192")
		}
		return &http.Response{StatusCode: status, Header: headers, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
	})}
	w := call(s, "POST", "/api/update/sources/test", `{"target":"cloudflared","version":"2026.11.2","source":"ghfast"}`, cookie, csrf, "")
	var result cloudflared.SourceTest
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || !result.OK || result.Version != "2026.11.2" || result.Bytes != 4096 || requests != 2 || len(a.Tasks.List()) != 0 {
		t.Fatalf("source probe %d: %s, requests %d", w.Code, w.Body, requests)
	}
}

func TestSourceAPIsRejectParametersAuthAndCSRFBeforeNetwork(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	a.Cloudflared.Releases.Client = &http.Client{Transport: sourceTransport(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("invalid request reached network: %s", r.URL)
		return nil, nil
	})}
	for _, endpoint := range []string{"/api/update/sources/test", "/api/panel-update/sources/test"} {
		prefix := ""
		if strings.Contains(endpoint, "/api/update/") {
			prefix = `"target":"cloudflared",`
		}
		for _, fields := range []string{`"source":"unknown"`, `"source":"direct","version":"../evil"`, `"source":"https://arbitrary.invalid"`, `"source":"direct","version":42`, `"source":"direct","url":"https://arbitrary.invalid"`} {
			w := call(s, "POST", endpoint, "{"+prefix+fields+"}", cookie, csrf, "")
			if w.Code != 400 {
				t.Fatalf("invalid input %s: %d %s", endpoint, w.Code, w.Body)
			}
		}
		body := "{" + prefix + `"source":"direct","version":"v0.2.0"}`
		if w := call(s, "POST", endpoint, body, nil, "", ""); w.Code != 401 {
			t.Fatalf("anonymous probe: %d", w.Code)
		}
		if w := call(s, "POST", endpoint, body, cookie, "", ""); w.Code != 403 {
			t.Fatalf("probe without CSRF: %d", w.Code)
		}
	}
	a.Cloudflared.AssetName = ""
	if w := call(s, "POST", "/api/update/sources/test", `{"target":"cloudflared","source":"direct"}`, cookie, csrf, ""); w.Code != 422 {
		t.Fatalf("unsupported cloudflared probe: %d %s", w.Code, w.Body)
	}
	if !panelupdate.SupportedTarget(panelupdate.Target()) {
		if w := call(s, "POST", "/api/panel-update/sources/test", `{"source":"direct","version":"v0.2.0"}`, cookie, csrf, ""); w.Code != 422 {
			t.Fatalf("unsupported panel probe: %d %s", w.Code, w.Body)
		}
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("source probes created tasks")
	}
}
