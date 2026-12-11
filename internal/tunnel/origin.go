package tunnel

import (
	"net"
	"strconv"
	"strings"
	"time"
)

// Nil fields inherit defaults; explicit empty strings and false reset an override.
type OriginRequest struct {
	HTTPHostHeader   *string `json:"httpHostHeader,omitempty"`
	OriginServerName *string `json:"originServerName,omitempty"`
	NoTLSVerify      *bool   `json:"noTLSVerify,omitempty"`
	ConnectTimeout   string  `json:"connectTimeout,omitempty"`
	TLSTimeout       string  `json:"tlsTimeout,omitempty"`
}

func normalizeOrigin(o *OriginRequest, field string) (*OriginRequest, []RoutingIssue) {
	if o == nil {
		return nil, nil
	}
	n := *o
	issues := []RoutingIssue{}
	for key, value := range map[string]*string{"httpHostHeader": o.HTTPHostHeader, "originServerName": o.OriginServerName} {
		if value == nil || *value == "" {
			continue
		}
		host := *value
		valid := len(host) <= 253 && !strings.ContainsAny(host, "\x00\r\n\t /?#@")
		if key == "httpHostHeader" {
			if h, p, err := net.SplitHostPort(host); err == nil {
				host = h
				port, err := strconv.Atoi(p)
				valid = valid && err == nil && port > 0 && port <= 65535
			} else {
				host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
			}
		}
		if net.ParseIP(host) == nil {
			for _, label := range strings.Split(host, ".") {
				valid = valid && dnsLabel.MatchString(label) && len(label) <= 63
			}
		}
		if !valid {
			issues = append(issues, RoutingIssue{field + "." + key, "invalid_origin_setting", "a valid hostname or IP address is required"})
		}
	}
	for key, value := range map[string]*string{"connectTimeout": &n.ConnectTimeout, "tlsTimeout": &n.TLSTimeout} {
		if *value == "" {
			continue
		}
		d, err := time.ParseDuration(*value)
		if err != nil || d < time.Second || d > 300*time.Second || d%time.Second != 0 {
			issues = append(issues, RoutingIssue{field + "." + key, "invalid_origin_timeout", "timeout must be a whole number of seconds between 1s and 300s"})
		} else {
			*value = strconv.FormatInt(int64(d/time.Second), 10) + "s"
		}
	}
	if n.HTTPHostHeader == nil && n.OriginServerName == nil && n.NoTLSVerify == nil && n.ConnectTimeout == "" && n.TLSTimeout == "" {
		return nil, issues
	}
	return &n, issues
}

func effectiveOrigin(defaults, override *OriginRequest) OriginRequest {
	o := OriginRequest{}
	if defaults != nil {
		o = *defaults
	}
	if override != nil {
		if override.HTTPHostHeader != nil {
			o.HTTPHostHeader = override.HTTPHostHeader
		}
		if override.OriginServerName != nil {
			o.OriginServerName = override.OriginServerName
		}
		if override.NoTLSVerify != nil {
			o.NoTLSVerify = override.NoTLSVerify
		}
		if override.ConnectTimeout != "" {
			o.ConnectTimeout = override.ConnectTimeout
		}
		if override.TLSTimeout != "" {
			o.TLSTimeout = override.TLSTimeout
		}
	}
	return o
}

func hasOriginSettings(r Routing) bool {
	if r.OriginRequest != nil {
		return true
	}
	if r.Ingress != nil {
		if r.Ingress.Fallback.OriginRequest != nil {
			return true
		}
		for _, rule := range r.Ingress.Rules {
			if rule.OriginRequest != nil {
				return true
			}
		}
	}
	return false
}

type simpleOriginFlags struct {
	HTTPHostHeader   *string `json:"http-host-header,omitempty"`
	OriginServerName *string `json:"origin-server-name,omitempty"`
	NoTLSVerify      *bool   `json:"no-tls-verify,omitempty"`
	ConnectTimeout   string  `json:"proxy-connect-timeout,omitempty"`
	TLSTimeout       string  `json:"proxy-tls-timeout,omitempty"`
}

func simpleFlags(o *OriginRequest) simpleOriginFlags {
	if o == nil {
		return simpleOriginFlags{}
	}
	return simpleOriginFlags{o.HTTPHostHeader, o.OriginServerName, o.NoTLSVerify, o.ConnectTimeout, o.TLSTimeout}
}

func (f simpleOriginFlags) origin() *OriginRequest {
	return &OriginRequest{f.HTTPHostHeader, f.OriginServerName, f.NoTLSVerify, f.ConnectTimeout, f.TLSTimeout}
}
