package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestNavigationRoutesServeEmbeddedAppOnReload(t *testing.T) {
	s := &Server{Assets: fstest.MapFS{"index.html": {Data: []byte("<title>CFPanel</title>")}}}
	for _, route := range []string{"/", "/overview", "/tunnels", "/dns", "/dns/", "/dns?view=records", "/migration", "/backups", "/logs", "/cloudflare", "/cloudflared", "/panel-update", "/settings", "/account", "/login", "/setup"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := httptest.NewRecorder()
			s.static(w, httptest.NewRequest(method, route, nil))
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: HTTP %d, cache %q", method, route, w.Code, w.Header().Get("Cache-Control"))
			}
			if method == http.MethodHead && w.Body.Len() != 0 || method == http.MethodGet && w.Body.String() != "<title>CFPanel</title>" {
				t.Errorf("%s %s: unexpected body %q", method, route, w.Body)
			}
		}
	}
	for _, route := range []string{"/unknown", "/docs/README.md", "/.cfpanel/auth.json"} {
		w := httptest.NewRecorder()
		s.static(w, httptest.NewRequest(http.MethodGet, route, nil))
		if w.Code != 404 {
			t.Fatalf("unknown path %s: HTTP %d", route, w.Code)
		}
	}
}
