package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSourceUpdatesRequiresSessionAndCSRFWithoutCloudCredentials(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	called := 0
	sha := strings.Repeat("a", 40)
	a.SourceBuild.HTTP.Transport = updateTransport(func(r *http.Request) (*http.Response, error) {
		called++
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Method != "GET" {
			t.Fatal("unexpected request", r.URL)
		}
		code, body := 200, `{"full_name":"owner/repo","default_branch":"main","private":false}`
		if strings.Contains(r.URL.Path, "/commits/") {
			body = sha
		}
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			code, body = 404, `{}`
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	body := `{"origin":{"type":"github","repository":"owner/repo","ref":"main","commit":"` + sha + `"}}`
	for _, auth := range []struct {
		cookie *http.Cookie
		csrf   string
		code   int
	}{{nil, "", 401}, {cookie, "", 403}} {
		response := call(s, "POST", "/api/apps/source-build/updates", body, auth.cookie, auth.csrf, "http://panel.test")
		if response.Code != auth.code || called != 0 {
			t.Fatal(response.Code, response.Body.String(), called)
		}
	}
	response := call(s, "POST", "/api/apps/source-build/updates", body, cookie, csrf, "http://panel.test")
	var result sourcebuild.UpdateCheck
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Error != "" || !result.NoRelease || result.Candidates[0].Comparison != "identical" || called != 3 {
		t.Fatal(response.Code, response.Body.String(), called)
	}
	response = call(s, "POST", "/api/apps/source-build/updates", `{"origin":{"type":"zip"}}`, cookie, csrf, "http://panel.test")
	if response.Code != 400 || called != 3 {
		t.Fatal(response.Code, response.Body.String())
	}
}
