package panelupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSourceUsesOfficialMetadataAndSelectedPackage(t *testing.T) {
	for _, option := range Sources() {
		for _, selection := range []struct{ tag, channel, current, version, endpoint string }{
			{"", "stable", "v0.1.0", "v0.3.0", "/releases/latest"},
			{"v0.2.0", "stable", "v0.1.0", "v0.2.0", "/releases/tags/v0.2.0"},
			{"", "prerelease", "v0.1.0", "v0.4.0-rc.1", "/releases?per_page=20&page=1"},
			{"", "auto", "v0.1.0-rc.1", "v0.4.0-rc.1", "/releases?per_page=20&page=1"},
		} {
			t.Run(option.ID+"/"+selection.channel+"/"+selection.tag, func(t *testing.T) {
				archive := makePackage(t, selection.version, "")
				asset := Asset{Name: "cfpanel-linux-arm64.zip", Size: int64(len(archive)), Digest: "sha256:" + strings.Repeat("a", 64), URL: "https://github.com/" + Repository + "/releases/download/" + selection.version + "/cfpanel-linux-arm64.zip"}
				m := &Manager{apiBase: "https://api.github.com/repos/" + Repository, target: "linux-arm64", current: selection.current, Channel: selection.channel}
				requests := 0
				m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					requests++
					deadline, ok := r.Context().Deadline()
					if !ok || time.Until(deadline) > 10*time.Second || r.Method != http.MethodGet {
						t.Fatalf("unbounded or wrong request: %s", r.URL)
					}
					if requests == 1 {
						if r.URL.String() != m.apiBase+selection.endpoint || r.Header.Get("Range") != "" {
							t.Fatalf("metadata not official/selected: %s", r.URL)
						}
						release := Release{Tag: selection.version, Assets: []Asset{asset}}
						var body []byte
						if strings.Contains(selection.endpoint, "per_page") {
							release.Prerelease = true
							body, _ = json.Marshal([]Release{{Tag: "v0.3.0"}, release})
						} else {
							body, _ = json.Marshal(release)
						}
						return response(r, 200, body), nil
					}
					selected, _ := source(option.ID)
					if requests != 2 || r.URL.String() != selected.Base+asset.URL || r.Header.Get("Range") != fmt.Sprintf("bytes=0-%d", len(archive)-1) || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Accept") != "application/octet-stream" {
						t.Fatalf("wrong package probe: %s %v", r.URL, r.Header)
					}
					resp := response(r, 206, archive)
					resp.ContentLength = int64(len(archive))
					resp.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(archive)-1, len(archive)))
					return resp, nil
				})}
				result := m.TestSource(context.Background(), option.ID, selection.tag)
				if !result.OK || result.Version != selection.version || result.Asset != asset.Name || result.Bytes != int64(len(archive)) || result.ID != option.ID || requests != 2 {
					t.Fatalf("result %+v, requests %d", result, requests)
				}
			})
		}
	}
}

func TestSourceRejectsInvalidPackageMetadataBeforeProbe(t *testing.T) {
	for _, name := range []string{"unknown source", "invalid tag", "unsupported platform", "no release", "mismatched version", "draft", "missing asset", "duplicate asset", "missing digest", "bad digest", "invalid size", "forbidden URL"} {
		t.Run(name, func(t *testing.T) {
			asset := Asset{Name: "cfpanel-linux-arm64.zip", Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64), URL: "https://github.com/" + Repository + "/releases/download/v0.2.0/cfpanel-linux-arm64.zip"}
			release := Release{Tag: "v0.2.0", Assets: []Asset{asset}}
			m := &Manager{apiBase: "https://api.github.com/repos/" + Repository, target: "linux-arm64", current: "v0.1.0", Channel: "stable"}
			id, version, expectedRequests := "ghfast", release.Tag, 1
			switch name {
			case "unknown source":
				id, expectedRequests = "https://untrusted.invalid", 0
			case "invalid tag":
				version, expectedRequests = "../evil", 0
			case "unsupported platform":
				m.target, expectedRequests = "android-arm64", 0
			case "mismatched version":
				release.Tag = "v0.3.0"
			case "draft":
				release.Draft = true
			case "missing asset":
				release.Assets = nil
			case "duplicate asset":
				release.Assets = append(release.Assets, asset)
			case "missing digest":
				release.Assets[0].Digest = ""
			case "bad digest":
				release.Assets[0].Digest = "sha256:invalid"
			case "invalid size":
				release.Assets[0].Size = maxPackageSize + 1
			case "forbidden URL":
				release.Assets[0].URL = "http://github.com/unsafe"
			}
			requests := 0
			m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests > expectedRequests || r.URL.Host != "api.github.com" {
					t.Fatalf("unexpected request: %s", r.URL)
				}
				if name == "no release" {
					return response(r, 404, nil), nil
				}
				body, _ := json.Marshal(release)
				return response(r, 200, body), nil
			})}
			result := m.TestSource(context.Background(), id, version)
			if result.OK || result.Error == "" || result.Bytes != 0 || requests != expectedRequests {
				t.Fatalf("result %+v, requests %d", result, requests)
			}
		})
	}
}

func TestSourceRejectsHTMLRedirectEscapeAndBodyTimeout(t *testing.T) {
	for _, name := range []string{"HTML", "redirect", "timeout"} {
		t.Run(name, func(t *testing.T) {
			asset := Asset{Name: "cfpanel-linux-arm64.zip", Size: 8192, Digest: "sha256:" + strings.Repeat("a", 64), URL: "https://github.com/" + Repository + "/releases/download/v0.2.0/cfpanel-linux-arm64.zip"}
			m := &Manager{apiBase: "https://api.github.com/repos/" + Repository, target: "linux-arm64", Channel: "stable"}
			requests := 0
			m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					body, _ := json.Marshal(Release{Tag: "v0.2.0", Assets: []Asset{asset}})
					return response(r, 200, body), nil
				}
				if requests != 2 {
					t.Fatalf("redirect escaped: %s", r.URL)
				}
				if name == "timeout" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				resp := response(r, 200, []byte(strings.Repeat("<html>proxy error</html>", 400)))
				resp.ContentLength = -1
				if name == "redirect" {
					resp.StatusCode = 302
					resp.Header.Set("Location", "https://untrusted.invalid/package")
				}
				return resp, nil
			})}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			result := m.TestSource(ctx, "ghfast", "v0.2.0")
			if result.OK || result.Error == "" || requests != 2 {
				t.Fatalf("unsafe package accepted: %+v, requests %d", result, requests)
			}
		})
	}
}
