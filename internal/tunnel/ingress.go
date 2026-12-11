package tunnel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
)

const (
	RoutingSimple   = "simple"
	RoutingIngress  = "ingress"
	RoutingRemote   = "remote"
	MaxIngressRules = 64
	RoutingLimit    = 64 << 10
)

type IngressRule struct {
	ID            string         `json:"id"`
	Hostname      string         `json:"hostname,omitempty"`
	Path          string         `json:"path,omitempty"`
	Service       string         `json:"service"`
	OriginRequest *OriginRequest `json:"originRequest,omitempty"`
}

type IngressService struct {
	Service       string         `json:"service"`
	OriginRequest *OriginRequest `json:"originRequest,omitempty"`
}

type Ingress struct {
	Rules    []IngressRule  `json:"rules"`
	Fallback IngressService `json:"fallback"`
}

type Routing struct {
	ConfigMode    string         `json:"configMode"`
	OriginURL     string         `json:"originUrl,omitempty"`
	Ingress       *Ingress       `json:"ingress,omitempty"`
	OriginRequest *OriginRequest `json:"originRequest,omitempty"`
}

type RoutingIssue struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type RoutingValidationError struct {
	Issues []RoutingIssue `json:"issues"`
}

func (e *RoutingValidationError) Error() string {
	if len(e.Issues) == 0 {
		return "invalid tunnel routing configuration"
	}
	return e.Issues[0].Field + ": " + e.Issues[0].Message
}
func (e *RoutingValidationError) Unwrap() error { return ErrInvalidInput }

var ruleIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func routingMode(mode string) string {
	if mode == "" {
		return RoutingSimple
	}
	return mode
}

func NormalizeRouting(r Routing) (Routing, error) { return normalizeRouting(r) }

func validIngressHostname(hostname string) bool {
	if strings.HasPrefix(hostname, "*.") {
		hostname = strings.TrimPrefix(hostname, "*.")
	}
	return ValidDomain(hostname)
}

func validFallbackService(service string) bool {
	if validService(service) {
		return true
	}
	if !strings.HasPrefix(service, "http_status:") {
		return false
	}
	code := strings.TrimPrefix(service, "http_status:")
	n, err := strconv.Atoi(code)
	return err == nil && len(code) == 3 && strconv.Itoa(n) == code && n >= 100 && n <= 599
}

func normalizeRouting(r Routing) (Routing, error) {
	r.ConfigMode = routingMode(r.ConfigMode)
	issues := []RoutingIssue{}
	issue := func(field, code, message string) { issues = append(issues, RoutingIssue{field, code, message}) }
	var originIssues []RoutingIssue
	r.OriginRequest, originIssues = normalizeOrigin(r.OriginRequest, "originRequest")
	issues = append(issues, originIssues...)
	switch r.ConfigMode {
	case RoutingSimple:
		if !config.ValidOrigin(r.OriginURL) {
			issue("originUrl", "invalid_origin", "single origin must be HTTP(S); use ingress for TCP, SSH or Unix sockets")
		}
		if r.Ingress != nil {
			issue("ingress", "conflicting_modes", "simple mode cannot contain ingress rules")
		}
	case RoutingIngress:
		if r.OriginURL != "" {
			issue("originUrl", "conflicting_modes", "ingress mode cannot contain an origin URL")
		}
		if r.Ingress == nil {
			issue("ingress", "missing_ingress", "ingress rules and fallback are required")
			break
		}
		if len(r.Ingress.Rules) >= MaxIngressRules {
			issue("ingress.rules", "too_many_rules", "at most 64 rules including fallback are allowed")
		}
		copy := *r.Ingress
		copy.Rules = append([]IngressRule{}, r.Ingress.Rules...)
		r.Ingress = &copy
		seenIDs, seenMatches := map[string]bool{}, map[[2]string]bool{}
		for i := range r.Ingress.Rules {
			rule := &r.Ingress.Rules[i]
			field := fmt.Sprintf("ingress.rules[%d]", i)
			if !ruleIDPattern.MatchString(rule.ID) || seenIDs[rule.ID] {
				issue(field+".id", "invalid_rule_id", "rule IDs must be valid and unique")
			}
			seenIDs[rule.ID] = true
			if rule.Hostname != "" && !validIngressHostname(rule.Hostname) {
				issue(field+".hostname", "invalid_hostname", "hostname must be a domain or a leftmost wildcard domain")
			}
			rule.Hostname = strings.ToLower(rule.Hostname)
			if rule.Hostname == "" && rule.Path == "" {
				issue(field, "missing_match", "a rule must have a hostname or path")
			}
			if len(rule.Path) > 2048 || strings.ContainsAny(rule.Path, "\x00\r\n") {
				issue(field+".path", "invalid_path", "path exceeds its limit or contains control characters")
			}
			match := [2]string{rule.Hostname, rule.Path}
			if seenMatches[match] {
				issue(field, "duplicate_match", "matching conditions must not be duplicated")
			}
			seenMatches[match] = true
			if !validService(rule.Service) {
				issue(field+".service", "invalid_service", "service must be HTTP(S), TCP, SSH or an absolute Unix socket without credentials")
			}
			rule.OriginRequest, originIssues = normalizeOrigin(rule.OriginRequest, field+".originRequest")
			issues = append(issues, originIssues...)
		}
		if !validFallbackService(r.Ingress.Fallback.Service) {
			issue("ingress.fallback.service", "invalid_fallback", "fallback must be HTTP(S) or a valid fixed HTTP status")
		}
		r.Ingress.Fallback.OriginRequest, originIssues = normalizeOrigin(r.Ingress.Fallback.OriginRequest, "ingress.fallback.originRequest")
		issues = append(issues, originIssues...)
		if strings.HasPrefix(r.Ingress.Fallback.Service, "http_status:") && r.Ingress.Fallback.OriginRequest != nil {
			issue("ingress.fallback.originRequest", "invalid_origin_setting", "a fixed HTTP status has no origin settings")
		}
	case RoutingRemote:
		if r.OriginURL != "" || r.Ingress != nil || r.OriginRequest != nil {
			issue("configMode", "conflicting_modes", "remote tunnels receive routing from Cloudflare")
		}
	default:
		issue("configMode", "invalid_mode", "unknown routing mode")
	}
	if len(issues) == 0 {
		data, err := json.Marshal(r)
		if err != nil {
			return Routing{}, err
		}
		if len(data) > RoutingLimit {
			issue("ingress", "configuration_too_large", "routing configuration exceeds 64 KiB")
		}
	}
	if len(issues) != 0 {
		return Routing{}, &RoutingValidationError{Issues: issues}
	}
	return r, nil
}

type runtimeIngressRule struct {
	Hostname      string         `json:"hostname,omitempty"`
	Path          string         `json:"path,omitempty"`
	Service       string         `json:"service"`
	OriginRequest *OriginRequest `json:"originRequest,omitempty"`
}

type runtimeConfiguration struct {
	Tunnel        string               `json:"tunnel"`
	Credentials   string               `json:"credentials-file"`
	URL           string               `json:"url,omitempty"`
	Protocol      string               `json:"protocol"`
	Ingress       []runtimeIngressRule `json:"ingress,omitempty"`
	OriginRequest *OriginRequest       `json:"originRequest,omitempty"`
	simpleOriginFlags
}

func routingYAML(id, credentials, protocol string, r Routing) ([]byte, error) {
	if !cloudflared.ValidUUID(id) || !validProtocol(protocol) {
		return nil, ErrInvalidInput
	}
	r, err := normalizeRouting(r)
	if err != nil {
		return nil, err
	}
	c := runtimeConfiguration{Tunnel: id, Credentials: credentials, URL: r.OriginURL, Protocol: protocol}
	if r.ConfigMode == RoutingSimple {
		c.simpleOriginFlags = simpleFlags(wireOrigin(r.OriginRequest, credentials))
	}
	if r.ConfigMode == RoutingIngress {
		c.OriginRequest = wireOrigin(r.OriginRequest, credentials)
		c.Ingress = make([]runtimeIngressRule, 0, len(r.Ingress.Rules)+1)
		for _, rule := range r.Ingress.Rules {
			c.Ingress = append(c.Ingress, runtimeIngressRule{rule.Hostname, rule.Path, rule.Service, wireOrigin(rule.OriginRequest, credentials)})
		}
		c.Ingress = append(c.Ingress, runtimeIngressRule{Service: r.Ingress.Fallback.Service, OriginRequest: wireOrigin(r.Ingress.Fallback.OriginRequest, credentials)})
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(data)+1 > RoutingLimit {
		return nil, &RoutingValidationError{Issues: []RoutingIssue{{"ingress", "configuration_too_large", "generated configuration exceeds 64 KiB"}}}
	}
	return append(data, '\n'), nil
}

func runtimeRouting(data []byte, id, credentials string) (Routing, string, error) {
	if len(data) == 0 || len(data) > RoutingLimit {
		return Routing{}, "", ErrInvalidInput
	}
	var c runtimeConfiguration
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return Routing{}, "", ErrInvalidInput
	}
	if d.Decode(&struct{}{}) != io.EOF || c.Tunnel != id || c.Credentials != credentials {
		return Routing{}, "", ErrInvalidInput
	}
	r := Routing{ConfigMode: RoutingSimple, OriginURL: c.URL, OriginRequest: c.simpleOriginFlags.origin()}
	if c.URL == "" && c.Ingress == nil {
		r.ConfigMode, r.OriginRequest = RoutingRemote, nil
	}
	if c.Ingress != nil {
		if len(c.Ingress) == 0 {
			return Routing{}, "", ErrInvalidInput
		}
		r.ConfigMode, r.Ingress = RoutingIngress, &Ingress{Rules: []IngressRule{}}
		r.OriginRequest = c.OriginRequest
		for i, rule := range c.Ingress[:len(c.Ingress)-1] {
			r.Ingress.Rules = append(r.Ingress.Rules, IngressRule{fmt.Sprintf("rule-%d", i), rule.Hostname, rule.Path, rule.Service, rule.OriginRequest})
		}
		last := c.Ingress[len(c.Ingress)-1]
		if last.Hostname != "" || last.Path != "" {
			return Routing{}, "", ErrInvalidInput
		}
		r.Ingress.Fallback.Service = last.Service
		r.Ingress.Fallback.OriginRequest = last.OriginRequest
	}
	options := []*OriginRequest{r.OriginRequest}
	if r.Ingress != nil {
		options = append(options, r.Ingress.Fallback.OriginRequest)
		for _, rule := range r.Ingress.Rules {
			options = append(options, rule.OriginRequest)
		}
	}
	for _, o := range options {
		if err := readWireOrigin(o, credentials); err != nil {
			return Routing{}, "", err
		}
	}
	r, err := normalizeRouting(r)
	if err != nil {
		return Routing{}, "", err
	}
	want, err := routingYAML(id, credentials, c.Protocol, r)
	if err != nil || !bytes.Equal(want, data) {
		return Routing{}, "", errors.New("runtime configuration is not canonical")
	}
	return r, c.Protocol, nil
}
