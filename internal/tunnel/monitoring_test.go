package tunnel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
)

func TestTunnelMonitoringCacheAndFailureRetainsConnectors(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	reads := 0
	fail := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/cfd_tunnel/"+testID+"/connections" {
			t.Error("unexpected endpoint", r.Method, r.URL.Path)
		}
		if fail {
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []cloudflared.TunnelConnector{{ID: testID, Version: "2026.11.2", Arch: "arm64", Connections: []cloudflared.TunnelConnection{{ID: testID, Colo: "SJC"}}}}})
	}))
	defer upstream.Close()
	f.manager.account.DNSAPIBase = upstream.URL
	first, err := f.manager.Monitoring(context.Background(), testID)
	if err != nil || first.Stale || len(first.Connectors) != 1 {
		t.Fatal(first, err)
	}
	first.Connectors[0].Connections[0].Colo = "mutated"
	second, err := f.manager.Monitoring(context.Background(), testID)
	if err != nil || reads != 1 || second.Connectors[0].Connections[0].Colo != "SJC" {
		t.Fatal(second, reads, err)
	}
	fail = true
	f.manager.monitor.entries[testID].AttemptAt = time.Time{}
	third, err := f.manager.Monitoring(context.Background(), testID)
	if err != nil || !third.Stale || third.Error == "" || len(third.Connectors) != 1 || third.CheckedAt != second.CheckedAt {
		t.Fatal(third, err)
	}
	_, _ = f.manager.Monitoring(context.Background(), testID)
	if reads != 2 {
		t.Fatal("failed request bypassed backoff", reads)
	}
}

func TestRuntimeMetricsParsingRatesAndEndpointProtection(t *testing.T) {
	f := newFixture(t)
	data := []byte("# TYPE cloudflared_tunnel_total_requests counter\ncloudflared_tunnel_total_requests{connection=\"0\"} 90\ncloudflared_tunnel_total_requests{connection=\"1\"} 30\n# TYPE quic_client_sent_bytes counter\nquic_client_sent_bytes 4096\n# TYPE quic_client_receive_bytes counter\nquic_client_receive_bytes 2048\n# TYPE cloudflared_tunnel_ha_connections gauge\ncloudflared_tunnel_ha_connections 4\n")
	values, err := parseMetrics(data)
	if err != nil || values[metricNames[0]] != 120 {
		t.Fatal(values, err)
	}
	at := time.Now().UTC()
	before := metricValues{at, "127.0.0.1:20241", map[string]float64{metricNames[0]: 60, metricNames[3]: 1024}}
	after := metricValues{at.Add(30 * time.Second), before.Endpoint, values}
	sample := trafficSample(before, after)
	if sample.Requests == nil || *sample.Requests != 2 || sample.Sent == nil || *sample.Sent != 102.4 || sample.Received != nil || sample.Connections == nil || *sample.Connections != 4 {
		t.Fatal(sample)
	}
	after.Endpoint = "127.0.0.1:20242"
	if trafficSample(before, after).Requests != nil {
		t.Fatal("restart generated false rate")
	}
	after.Endpoint = before.Endpoint
	after.Values[metricNames[0]] = 1
	if trafficSample(before, after).Requests != nil {
		t.Fatal("counter reset generated false rate")
	}
	if _, err := parseMetrics([]byte("# TYPE cloudflared_tunnel_total_requests counter\ncloudflared_tunnel_total_requests NaN\n")); err == nil {
		t.Fatal("NaN metric accepted")
	}
	for _, address := range []string{"0.0.0.0:20241", "localhost:20241", "127.0.0.1:80", "example.com:20241", "[::1]:20241"} {
		if validMetricsAddress(address) {
			t.Fatal("unsafe metrics endpoint", address)
		}
	}
	prepared, err := prepareRuntimeMetrics(f.store, testID, []byte(`{"tunnel":"`+testID+`","protocol":"auto"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]string
	_ = json.Unmarshal(prepared, &config)
	if !validMetricsAddress(config["metrics"]) {
		t.Fatal(config)
	}
	reused, err := prepareRuntimeMetrics(f.store, testID, []byte(`{"tunnel":"`+testID+`","protocol":"quic"}`), true)
	var reusedConfig map[string]string
	_ = json.Unmarshal(reused, &reusedConfig)
	if err != nil || reusedConfig["metrics"] != config["metrics"] {
		t.Fatal("active service metrics endpoint changed", string(reused), err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			t.Error(r.URL.Path)
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	if err := f.store.WriteJSON("tunnels/"+testID+"/metrics.json", metricsEndpoint{testID, f.store.Dir, strings.TrimPrefix(server.URL, "http://")}); err != nil {
		t.Fatal(err)
	}
	got, err := f.manager.readMetrics(context.Background(), testID)
	if err != nil || got.Values[metricNames[3]] != 4096 {
		t.Fatal(got, err)
	}
}

func TestTunnelDisconnectEventsConfirmDedupePersistAndIgnoreStop(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	f.manager.runtime.states[testID] = "running"
	checked := time.Now().UTC()
	observe := func(state, message string) {
		checked = checked.Add(time.Millisecond)
		f.manager.ObserveRemoteSnapshot("legacy", cloudflared.RemoteSnapshot{CheckedAt: checked, Error: message, Items: []cloudflared.RemoteTunnel{{ID: testID, Name: "fixture", RemoteState: state}}})
	}
	observe("connected", "")
	observe("disconnected", "")
	if len(f.manager.TunnelEvents()) != 0 {
		t.Fatal("single disconnect caused alert")
	}
	observe("disconnected", "network unavailable")
	if len(f.manager.TunnelEvents()) != 0 {
		t.Fatal("failed refresh caused alert")
	}
	observe("disconnected", "")
	observe("disconnected", "")
	if events := f.manager.TunnelEvents(); len(events) != 1 || events[0].Kind != "disconnected" {
		t.Fatal(events)
	}
	observe("connected", "")
	observe("connected", "")
	if events := f.manager.TunnelEvents(); len(events) != 2 || events[0].Kind != "reconnected" {
		t.Fatal(events)
	}
	f.manager.runtime.states[testID] = "stopped"
	observe("disconnected", "")
	observe("disconnected", "")
	if len(f.manager.TunnelEvents()) != 2 {
		t.Fatal("manual stop caused alert")
	}
	if mon := newMonitoring(f.store); len(mon.events) != 2 {
		t.Fatal("connection log was not persisted")
	}
}
