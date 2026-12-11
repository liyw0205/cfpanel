package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/prometheus/common/expfmt"
)

type metricsEndpoint struct {
	ID      string `json:"id"`
	DataDir string `json:"dataDir"`
	Address string `json:"address"`
}

func validMetricsAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	n, parseErr := strconv.Atoi(port)
	return err == nil && parseErr == nil && host == "127.0.0.1" && n >= 1024 && n <= 65535
}

func prepareRuntimeMetrics(s *store.Store, id string, data []byte, reuse bool) ([]byte, error) {
	var c map[string]json.RawMessage
	if !validID(id) || json.Unmarshal(data, &c) != nil || c == nil {
		return nil, ErrInvalidInput
	}
	address := ""
	if reuse {
		var endpoint metricsEndpoint
		if s.ReadJSON(filepath.Join("tunnels", id, "metrics.json"), &endpoint) == nil && endpoint.ID == id && endpoint.DataDir == s.Dir && validMetricsAddress(endpoint.Address) {
			address = endpoint.Address
		}
	}
	if address == "" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		address = listener.Addr().String()
		if err := listener.Close(); err != nil {
			return nil, err
		}
	}
	c["metrics"], _ = json.Marshal(address)
	if err := s.WriteJSON(filepath.Join("tunnels", id, "metrics.json"), metricsEndpoint{id, s.Dir, address}); err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

type metricValues struct {
	At       time.Time
	Endpoint string
	Values   map[string]float64
}

var metricNames = []string{"cloudflared_tunnel_total_requests", "cloudflared_tunnel_request_errors", "cloudflared_tunnel_ha_connections", "quic_client_sent_bytes", "quic_client_receive_bytes"}

func parseMetrics(data []byte) (map[string]float64, error) {
	parser := expfmt.TextParser{}
	families, err := parser.TextToMetricFamilies(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("invalid cloudflared metrics response")
	}
	values := map[string]float64{}
	for _, name := range metricNames {
		family := families[name]
		if family == nil {
			continue
		}
		for _, metric := range family.Metric {
			var value float64
			switch {
			case metric.Counter != nil:
				value = metric.Counter.GetValue()
			case metric.Gauge != nil:
				value = metric.Gauge.GetValue()
			default:
				continue
			}
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return nil, errors.New("invalid cloudflared metric value")
			}
			values[name] += value
		}
	}
	if len(values) == 0 {
		return nil, errors.New("cloudflared monitoring metrics are unavailable")
	}
	return values, nil
}

func (m *Manager) readMetrics(ctx context.Context, id string) (metricValues, error) {
	var endpoint metricsEndpoint
	if err := m.store.ReadJSON(filepath.Join("tunnels", id, "metrics.json"), &endpoint); err != nil {
		return metricValues{}, err
	}
	if endpoint.ID != id || endpoint.DataDir != m.store.Dir || !validMetricsAddress(endpoint.Address) {
		return metricValues{}, ErrInvalidInput
	}
	// Only the runtime-generated loopback endpoint is eligible, never a request URL.
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+endpoint.Address+"/metrics", nil)
	if err != nil {
		return metricValues{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return metricValues{}, errors.New("local cloudflared metrics are not reachable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return metricValues{}, errors.New("local cloudflared metrics are not ready")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return metricValues{}, errors.New("cloudflared metrics exceed the response limit")
	}
	values, err := parseMetrics(data)
	if err != nil {
		return metricValues{}, err
	}
	return metricValues{time.Now().UTC(), endpoint.Address, values}, nil
}

type TrafficSample struct {
	At          time.Time `json:"at"`
	Requests    *float64  `json:"requestsPerSecond"`
	Errors      *float64  `json:"errorsPerSecond"`
	Sent        *float64  `json:"sentBytesPerSecond"`
	Received    *float64  `json:"receivedBytesPerSecond"`
	Connections *float64  `json:"connections"`
}

func metricRate(before, after metricValues, name string) *float64 {
	b, bok := before.Values[name]
	a, aok := after.Values[name]
	seconds := after.At.Sub(before.At).Seconds()
	if !bok || !aok || after.Endpoint != before.Endpoint || seconds <= 0 || seconds > 90 || a < b {
		return nil
	}
	v := (a - b) / seconds
	return &v
}

func trafficSample(before, after metricValues) TrafficSample {
	s := TrafficSample{At: after.At, Requests: metricRate(before, after, metricNames[0]), Errors: metricRate(before, after, metricNames[1]), Sent: metricRate(before, after, metricNames[3]), Received: metricRate(before, after, metricNames[4])}
	if value, ok := after.Values[metricNames[2]]; ok {
		s.Connections = &value
	}
	return s
}
