package cloudflared

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/downloadprobe"
)

type probeTransport func(*http.Request) (*http.Response, error)

func (f probeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func probeResponse(r *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Request: r}
}

func TestSourceProbesSelectedOfficialAssetThroughEachSource(t *testing.T) {
	for _, option := range Sources() {
		for _, version := range []string{"", "2026.11.2"} {
			t.Run(option.ID+"/"+version, func(t *testing.T) {
				tag, endpoint := version, "/releases/tags/"+version
				if version == "" {
					tag, endpoint = "2026.12.1", "/releases/latest"
				}
				asset := Asset{Name: "cloudflared-linux-arm64", Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64), URL: "https://github.com/cloudflare/cloudflared/releases/download/" + tag + "/cloudflared-linux-arm64"}
				requests := 0
				m := &Manager{AssetName: asset.Name}
				m.Releases.Client = &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
					requests++
					deadline, ok := r.Context().Deadline()
					if !ok || time.Until(deadline) > 10*time.Second || r.Method != http.MethodGet {
						t.Fatalf("unbounded or wrong request: %s", r.URL)
					}
					if requests == 1 {
						if r.URL.String() != m.Releases.base()+endpoint || r.Header.Get("Range") != "" {
							t.Fatalf("metadata not direct/selected: %s", r.URL)
						}
						body, _ := json.Marshal(Release{Tag: tag, Assets: []Asset{asset, {Name: "other-platform", Size: 8192}}})
						return probeResponse(r, 200, body), nil
					}
					selected, _ := source(option.ID)
					if requests != 2 || r.URL.String() != selected.Prefix+asset.URL || r.Header.Get("Range") != "bytes=0-4095" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("If-None-Match") != "" {
						t.Fatalf("wrong binary probe: %s %v", r.URL, r.Header)
					}
					body := make([]byte, downloadprobe.SampleSize)
					copy(body, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
					resp := probeResponse(r, 206, body)
					resp.Header.Set("Content-Range", "bytes 0-4095/8192")
					return resp, nil
				})}
				m.Releases.cache = map[string]cachedMetadata{asset.URL: {ETag: "must-not-be-used"}}
				result := m.TestSource(context.Background(), option.ID, version)
				if !result.OK || result.Version != tag || result.Asset != asset.Name || result.Bytes != 4096 || result.ID != option.ID || requests != 2 {
					t.Fatalf("result %+v, requests %d", result, requests)
				}
			})
		}
	}
}

func TestSourceRejectsUntrustedMetadataAndInvalidInputBeforeAssetRequest(t *testing.T) {
	for _, name := range []string{"unknown source", "invalid tag", "unsupported platform", "no release", "mismatched version", "draft", "prerelease", "missing asset", "duplicate asset", "missing digest", "bad digest", "invalid size", "forbidden asset URL"} {
		t.Run(name, func(t *testing.T) {
			asset := Asset{Name: "cloudflared-linux-arm64", Size: 8192, URL: "https://github.com/cloudflare/cloudflared/releases/download/2026.11.2/cloudflared-linux-arm64", Digest: "sha256:" + strings.Repeat("a", 64)}
			release := Release{Tag: "2026.11.2", Assets: []Asset{asset}}
			m := &Manager{AssetName: asset.Name}
			id, tag, expectedRequests := "direct", release.Tag, 1
			switch name {
			case "unknown source":
				id, expectedRequests = "https://example.invalid", 0
			case "invalid tag":
				tag, expectedRequests = "../evil", 0
			case "unsupported platform":
				m.AssetName, expectedRequests = "", 0
			case "mismatched version":
				release.Tag = "2026.12.1"
			case "draft":
				release.Draft = true
			case "prerelease":
				release.Prerelease = true
			case "missing asset":
				release.Assets = nil
			case "duplicate asset":
				release.Assets = append(release.Assets, asset)
			case "missing digest":
				release.Assets[0].Digest = ""
			case "bad digest":
				release.Assets[0].Digest = "sha256:invalid"
			case "invalid size":
				release.Assets[0].Size = MaxBinarySize + 1
			case "forbidden asset URL":
				release.Assets[0].URL = "https://untrusted.invalid/binary"
			}
			requests := 0
			m.Releases.Client = &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests > expectedRequests || r.URL.Host != "api.github.com" {
					t.Fatalf("unexpected request: %s", r.URL)
				}
				if name == "no release" {
					return probeResponse(r, 404, nil), nil
				}
				body, _ := json.Marshal(release)
				return probeResponse(r, 200, body), nil
			})}
			result := m.TestSource(context.Background(), id, tag)
			if result.OK || result.Error == "" || result.Bytes != 0 || requests != expectedRequests {
				t.Fatalf("result %+v, requests %d", result, requests)
			}
		})
	}
}

func TestSourceRejectsHTMLRedirectEscapeAndTimeout(t *testing.T) {
	for _, name := range []string{"HTML", "redirect", "timeout"} {
		t.Run(name, func(t *testing.T) {
			asset := Asset{Name: "cloudflared-linux-arm64", Size: 8192, URL: "https://github.com/cloudflare/cloudflared/releases/download/2026.11.2/cloudflared-linux-arm64", Digest: "sha256:" + strings.Repeat("a", 64)}
			m := &Manager{AssetName: asset.Name}
			requests := 0
			m.Releases.Client = &http.Client{Transport: probeTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					body, _ := json.Marshal(Release{Tag: "2026.11.2", Assets: []Asset{asset}})
					return probeResponse(r, 200, body), nil
				}
				if requests != 2 {
					t.Fatalf("redirect escaped: %s", r.URL)
				}
				if name == "timeout" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				resp := probeResponse(r, 200, []byte(strings.Repeat("<html>proxy error</html>", 400)))
				resp.ContentLength = -1
				if name == "redirect" {
					resp.StatusCode = 302
					resp.Header.Set("Location", "https://untrusted.invalid/binary")
				}
				return resp, nil
			})}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			result := m.TestSource(ctx, "ghfast", "2026.11.2")
			if result.OK || result.Error == "" || requests != 2 {
				t.Fatalf("unsafe response accepted: %+v, requests %d", result, requests)
			}
		})
	}
}
