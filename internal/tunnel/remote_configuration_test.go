package tunnel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestCloudRoutingPreservesUnknownFieldsAndSeconds(t *testing.T) {
	raw := json.RawMessage(`{"warp-routing":{"enabled":true},"originRequest":{"connectTimeout":30,"tlsTimeout":10,"http2Origin":true},"ingress":[{"hostname":"app.example.com","service":"http://localhost:80","originRequest":{"access":{"required":true,"teamName":"fixture","audTag":["a"]},"noTLSVerify":false}},{"service":"http_status:404"}]}`)
	r, err := cloudRouting(raw)
	if err != nil || r.OriginRequest.ConnectTimeout != "30s" {
		t.Fatal(r, err)
	}
	r.Ingress.Rules[0].Service = "ssh://localhost:22"
	r.OriginRequest.ConnectTimeout = "5s"
	merged, err := mergeCloudRouting(raw, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"warp-routing":{"enabled":true}`, `"http2Origin":true`, `"access":{"audTag":["a"],"required":true,"teamName":"fixture"}`, `"connectTimeout":5`, `"service":"ssh://localhost:22"`} {
		if !bytes.Contains(merged, []byte(part)) {
			t.Fatal("lost cloud field", part, string(merged))
		}
	}
	if _, err := cloudRouting(json.RawMessage(`{}`)); err != nil {
		t.Fatal("empty remote tunnel cannot be configured", err)
	}
	if _, err := mergeCloudRouting(json.RawMessage(`{}`), Routing{ConfigMode: RoutingIngress, Ingress: &Ingress{Rules: []IngressRule{}, Fallback: IngressService{Service: "http_status:404"}}}); err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalCloudConfig(json.RawMessage(`{ "a": {"z":1,"b":2},"n":1234567890123456789 }`))
	if err != nil || string(canonical) != `{"a":{"b":2,"z":1},"n":1234567890123456789}` {
		t.Fatal(string(canonical), err)
	}
}

func TestRemoteTokenAdoptionAndUnknownWriteVerification(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	var mu sync.Mutex
	current := json.RawMessage(`{"ingress":[{"hostname":"app.example.com","service":"http://localhost:80"},{"service":"http_status:404"}]}`)
	version := int64(1)
	writes := 0
	reject := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/cfd_tunnel/"+testID+"/configurations" || r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("wrong account/API authorization", r.URL.Path, r.Header.Get("Authorization"))
			w.WriteHeader(400)
			return
		}
		if r.Method == http.MethodPut {
			writes++
			if reject {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000}]}`))
				return
			}
			var body struct {
				Config json.RawMessage `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			current = body.Config
			version++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"account_id": strings.Repeat("a", 32), "tunnel_id": testID, "source": "cloudflare", "version": version, "config": current}})
	}))
	defer upstream.Close()
	f.manager.account.DNSAPIBase = upstream.URL
	tokenData, _ := json.Marshal(map[string]string{"a": strings.Repeat("a", 32), "s": base64.StdEncoding.EncodeToString(make([]byte, 32)), "t": testID})
	token := base64.StdEncoding.EncodeToString(tokenData)
	credentials, err := cloudflared.ParseTunnelToken(token, testID)
	if err != nil || credentials.TunnelID != testID {
		t.Fatal(credentials, err)
	}
	if _, err := cloudflared.ParseTunnelToken(token, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"); err == nil {
		t.Fatal("foreign run token accepted")
	}
	requireSuccess(t, workTask(t, f, "tunnel.token.import", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportToken(ctx, run, testID, 1, token, true, "auto")
	}))
	state, _ := readState(f.store, testID)
	if state.ConfigSource != "cloudflare" || state.ConfigMode != RoutingRemote || f.manager.localConfigState(state) != "valid" {
		t.Fatal(state)
	}
	data, _ := f.store.Read("tunnels/"+testID+"/config.yml", RoutingLimit)
	if bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte(`"url"`)) || bytes.Contains(data, []byte(`"ingress"`)) {
		t.Fatal("run token leaked or local routing overrides cloud", string(data))
	}
	refresh := workTask(t, f, "tunnel.remote.refresh", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.RemoteConfiguration(ctx, run, testID)
	})
	requireSuccess(t, refresh)
	r, _ := cloudRouting(current)
	r.Ingress.Rules[0].Service = "http://localhost:9090"
	p := RemoteConfigurationPatch{Revision: state.Revision, Version: 1, Digest: refresh.Result["digest"].(string), Routing: r}
	write := func() tasks.Task {
		return workTask(t, f, "tunnel.remote.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return f.manager.WriteRemoteConfiguration(ctx, run, testID, p)
		})
	}
	first := write()
	if first.State != "partial" || first.Result["verifyRequired"] != true {
		t.Fatal(first)
	}
	if second := write(); second.State != "failed" || writes != 1 {
		t.Fatal("unknown write was replayed", second, writes)
	}
	intent, err := f.manager.remoteIntent(testID)
	if err != nil || intent == nil {
		t.Fatal("unknown intent not persisted", err)
	}
	mu.Lock()
	current = intent.Target
	version++
	mu.Unlock()
	requireSuccess(t, workTask(t, f, "tunnel.remote.verify", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.VerifyRemoteConfiguration(ctx, run, testID, "")
	}))
	if intent, _ := f.manager.remoteIntent(testID); intent != nil || writes != 1 {
		t.Fatal("verification rewrote cloud config")
	}
	if stale := write(); stale.State != "failed" || writes != 1 {
		t.Fatal("stale version wrote cloud config", stale)
	}
	mu.Lock()
	reject = false
	mu.Unlock()
	refresh = workTask(t, f, "tunnel.remote.refresh", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.RemoteConfiguration(ctx, run, testID)
	})
	requireSuccess(t, refresh)
	mu.Lock()
	r, _ = cloudRouting(current)
	mu.Unlock()
	r.Ingress.Rules[0].Service = "http://localhost:8080"
	p.Routing = r
	p.Version = int64(refresh.Result["version"].(float64))
	p.Digest = refresh.Result["digest"].(string)
	requireSuccess(t, write())
	if writes != 2 {
		t.Fatal(writes)
	}
}
