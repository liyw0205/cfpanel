package tunnel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type DiagnosticStep struct {
	Layer      string `json:"layer"`
	State      string `json:"state"`
	Message    string `json:"message"`
	DurationMS int64  `json:"durationMs,omitempty"`
	StatusCode int    `json:"statusCode,omitempty"`
}

type DiagnosticResult struct {
	ID        string           `json:"id"`
	Revision  int64            `json:"revision"`
	RuleID    string           `json:"ruleId,omitempty"`
	CheckedAt time.Time        `json:"checkedAt"`
	Origin    string           `json:"origin,omitempty"`
	Reachable bool             `json:"reachable"`
	Steps     []DiagnosticStep `json:"steps"`
}

func diagnosticOrigin(r Routing, ruleID string) (string, OriginRequest, error) {
	if r.ConfigMode == RoutingSimple {
		if ruleID != "" {
			return "", OriginRequest{}, ErrInvalidInput
		}
		return r.OriginURL, effectiveOrigin(r.OriginRequest, nil), nil
	}
	if ruleID == "" {
		return r.Ingress.Fallback.Service, effectiveOrigin(r.OriginRequest, r.Ingress.Fallback.OriginRequest), nil
	}
	for _, rule := range r.Ingress.Rules {
		if rule.ID == ruleID {
			return rule.Service, effectiveOrigin(r.OriginRequest, rule.OriginRequest), nil
		}
	}
	return "", OriginRequest{}, ErrInvalidInput
}

func diagnosticError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "检测超时"
	}
	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		return "检测超时"
	}
	var certError *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	if errors.As(err, &certError) || errors.As(err, &authority) || errors.As(err, &hostname) {
		return "源站证书校验失败，请核对 SNI 和证书信任链"
	}
	return "连接失败，请检查源站地址、监听端口和防火墙；未修改配置"
}

func diagnosticTimeout(value string) time.Duration {
	if d, err := time.ParseDuration(value); err == nil && d > 0 {
		return min(d, 3*time.Second)
	}
	return 3 * time.Second
}

func probeOrigin(ctx context.Context, service string, options OriginRequest, result *DiagnosticResult, phase func(string) error) error {
	if strings.HasPrefix(service, "http_status:") {
		result.Steps = append(result.Steps, DiagnosticStep{Layer: "origin", State: "skipped", Message: "固定状态码服务，无需连接源站"})
		return nil
	}
	if validService(service) && !config.ValidOrigin(service) {
		network, address := "tcp", ""
		if strings.HasPrefix(service, "unix:") || strings.HasPrefix(service, "unix+tls:") {
			network, address = "unix", service[strings.IndexByte(service, ':')+1:]
		} else {
			u, _ := url.Parse(service)
			address = u.Host
		}
		if err := phase("diagnosing_tcp"); err != nil {
			return err
		}
		started := time.Now()
		dialCtx, cancel := context.WithTimeout(ctx, diagnosticTimeout(options.ConnectTimeout))
		defer cancel()
		conn, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
		step := DiagnosticStep{Layer: "tcp", State: "passed", Message: "源站连接成功；未发送应用协议数据", DurationMS: time.Since(started).Milliseconds()}
		if err != nil {
			step.State, step.Message = "failed", diagnosticError(err)
		} else {
			_ = conn.Close()
			result.Reachable = true
		}
		result.Origin = service
		result.Steps = append(result.Steps, step, DiagnosticStep{Layer: "http", State: "skipped", Message: "非 HTTP 地址，仅检测端口或 socket 连通性"})
		return ctx.Err()
	}
	u, err := url.Parse(service)
	if err != nil || !config.ValidOrigin(service) {
		return ErrInvalidInput
	}
	result.Origin = u.Scheme + "://" + u.Host
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	step := func(layer string, started time.Time, err error, message string) {
		state := "passed"
		if err != nil {
			state, message = "failed", diagnosticError(err)
		}
		result.Steps = append(result.Steps, DiagnosticStep{Layer: layer, State: state, Message: message, DurationMS: time.Since(started).Milliseconds()})
	}
	if err := phase("diagnosing_dns"); err != nil {
		return err
	}
	started := time.Now()
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	addresses, err := net.DefaultResolver.LookupIPAddr(lookupCtx, u.Hostname())
	cancel()
	if err == nil && len(addresses) == 0 {
		err = errors.New("no addresses")
	}
	step("dns", started, err, "源站地址解析成功")
	if err != nil {
		return ctx.Err()
	}
	if err := phase("diagnosing_tcp"); err != nil {
		return err
	}
	started = time.Now()
	dialCtx, cancel := context.WithTimeout(ctx, diagnosticTimeout(options.ConnectTimeout))
	var conn net.Conn
	for _, address := range addresses[:min(len(addresses), 4)] {
		host := address.IP.String()
		if address.Zone != "" {
			host += "%" + address.Zone
		}
		conn, err = (&net.Dialer{}).DialContext(dialCtx, "tcp", net.JoinHostPort(host, port))
		if err == nil {
			break
		}
	}
	cancel()
	step("tcp", started, err, "源站 TCP 连接成功")
	if err != nil {
		return ctx.Err()
	}
	defer conn.Close()
	if u.Scheme == "https" {
		if err := phase("diagnosing_tls"); err != nil {
			return err
		}
		started = time.Now()
		serverName := u.Hostname()
		if options.OriginServerName != nil && *options.OriginServerName != "" {
			serverName = *options.OriginServerName
		}
		skipVerify := options.NoTLSVerify != nil && *options.NoTLSVerify
		var roots *x509.CertPool
		if options.CAPEM != nil && *options.CAPEM != "" {
			roots, _ = x509.SystemCertPool()
			if roots == nil {
				roots = x509.NewCertPool()
			}
			if !roots.AppendCertsFromPEM([]byte(*options.CAPEM)) {
				return ErrInvalidInput
			}
		}
		secure := tls.Client(conn, &tls.Config{ServerName: serverName, RootCAs: roots, InsecureSkipVerify: skipVerify, NextProtos: []string{"http/1.1"}})
		tlsCtx, cancel := context.WithTimeout(ctx, diagnosticTimeout(options.TLSTimeout))
		err = secure.HandshakeContext(tlsCtx)
		cancel()
		message := "源站 TLS 握手及证书校验成功"
		if skipVerify {
			message = "源站 TLS 握手成功，已按配置跳过证书校验"
		}
		step("tls", started, err, message)
		if err != nil {
			return ctx.Err()
		}
		conn = secure
	} else {
		result.Steps = append(result.Steps, DiagnosticStep{Layer: "tls", State: "skipped", Message: "HTTP 源站不使用 TLS"})
	}
	if err := phase("diagnosing_http"); err != nil {
		return err
	}
	started = time.Now()
	httpCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Reuse the tested connection, bypass environment proxies, and never follow redirects.
	dial := func(context.Context, string, string) (net.Conn, error) { return conn, nil }
	transport := &http.Transport{DialContext: dial, DialTLSContext: dial, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(httpCtx, http.MethodHead, service, nil)
	if err != nil {
		return ErrInvalidInput
	}
	if options.HTTPHostHeader != nil && *options.HTTPHostHeader != "" {
		req.Host = *options.HTTPHostHeader
	}
	req.Header.Set("User-Agent", "CFPanel-origin-diagnostics")
	response, err := client.Do(req)
	step("http", started, err, "源站 HTTP 响应已收到（不代表公网业务链路可用）")
	if err != nil {
		return ctx.Err()
	}
	response.Body.Close()
	last := &result.Steps[len(result.Steps)-1]
	last.StatusCode = response.StatusCode
	last.Message = "源站返回 HTTP " + strconv.Itoa(response.StatusCode) + "；未跟随重定向或读取响应内容"
	if response.StatusCode >= 400 {
		last.State = "warning"
	}
	result.Reachable = true
	return nil
}

func (m *Manager) Diagnose(ctx context.Context, run *tasks.Run, id string, revision int64, ruleID string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if state.ConfigSource == "cloudflare" {
		return nil, errors.New("remote routing is provided by Cloudflare; diagnose its connector in Cloudflare")
	}
	if revision < 1 || revision != state.Revision {
		return nil, config.ErrRevision
	}
	routing, err := stateRouting(state)
	if err != nil {
		return nil, err
	}
	service, options, err := diagnosticOrigin(routing, ruleID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if err := run.Phase("diagnosing_configuration", true); err != nil {
		return nil, err
	}
	result := DiagnosticResult{ID: id, Revision: revision, RuleID: ruleID, CheckedAt: time.Now().UTC(), Steps: []DiagnosticStep{}}
	configState := m.localConfigState(state)
	stepState, message := "passed", "本地配置及凭据就绪"
	if configState != "valid" {
		stepState, message = "warning", "本地配置或凭据未就绪；源站检测仍可执行"
	}
	result.Steps = append(result.Steps, DiagnosticStep{Layer: "configuration", State: stepState, Message: message})
	result.Steps = append(result.Steps, DiagnosticStep{Layer: "process", State: "info", Message: "本机进程状态：" + m.runtimeState(id)})
	if account := m.accountFor(stateAccountID(state)); account != nil {
		snapshot := account.Snapshot()
		remote := "远端缓存未包含此隧道；未发起远端刷新"
		for _, item := range snapshot.Items {
			if item.ID == id {
				remote = "缓存远端连接数：" + strconv.Itoa(item.Connections) + "；不代表源站可用"
				break
			}
		}
		if !snapshot.CheckedAt.IsZero() {
			remote += "（" + snapshot.CheckedAt.UTC().Format(time.RFC3339) + "）"
		}
		result.Steps = append(result.Steps, DiagnosticStep{Layer: "remote", State: "info", Message: remote})
	}
	if err := probeOrigin(ctx, service, options, &result, func(phase string) error { return run.Phase(phase, true) }); err != nil {
		return nil, err
	}
	return map[string]any{"diagnostic": result, "readOnly": true}, nil
}
