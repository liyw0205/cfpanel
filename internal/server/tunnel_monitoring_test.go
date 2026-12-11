package server

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestTunnelLocalSettingsAndMonitoringAPI(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", ConfigSource: "cloudflare", ConfigMode: "remote", Protocol: "auto", Ownership: "managed", Revision: 1, RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	cert, _ := json.Marshal(cloudflared.OriginCert{AccountID: strings.Repeat("a", 32), ZoneID: strings.Repeat("b", 32), APIToken: "fixture-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})); err != nil {
		t.Fatal(err)
	}
	credentials, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err := a.Store.Write("tunnels/"+tunnelID+"/credentials.json", credentials); err != nil {
		t.Fatal(err)
	}
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/connections") {
			t.Error("unexpected cloud mutation", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer upstream.Close()
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	path := "/api/tunnels/" + tunnelID
	for _, endpoint := range []string{path + "/monitoring", "/api/tunnel-events"} {
		if w := call(s, "GET", endpoint, "", nil, "", ""); w.Code != 401 {
			t.Fatal("anonymous monitoring exposed", endpoint, w.Code)
		}
	}
	body := `{"revision":1,"displayName":"remote-display","protocol":"http2"}`
	if w := call(s, "PATCH", path+"/local-settings", body, cookie, "", ""); w.Code != 403 {
		t.Fatal("missing CSRF accepted", w.Code)
	}
	w := call(s, "PATCH", path+"/local-settings", body, cookie, csrf, "")
	var task tasks.Task
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 202 || waitTask(t, a.Tasks, task.ID).State != "succeeded" {
		t.Fatal(w.Code, w.Body)
	}
	item, err := a.Tunnels.Get(tunnelID)
	if err != nil || item.Protocol != "http2" || item.ConfigSource != "cloudflare" || item.DisplayName != "remote-display" {
		t.Fatal(item, err)
	}
	for range 2 {
		w = call(s, "GET", path+"/monitoring", "", cookie, "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal(w.Code, w.Body)
		}
	}
	if reads != 1 {
		t.Fatal("monitoring cache was bypassed", reads)
	}
	w = call(s, "GET", "/api/tunnel-events", "", cookie, "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
}
