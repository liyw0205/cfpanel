package cloudflared

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/miekg/dns"
)

type dnsTLSAData struct {
	Usage        int    `json:"usage"`
	Selector     int    `json:"selector"`
	MatchingType int    `json:"matching_type"`
	Certificate  string `json:"certificate"`
}

type dnsSSHFPData struct {
	Algorithm   int    `json:"algorithm"`
	Type        int    `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

type dnsDSData struct {
	KeyTag     int    `json:"key_tag"`
	Algorithm  int    `json:"algorithm"`
	DigestType int    `json:"digest_type"`
	Digest     string `json:"digest"`
}

type dnsDNSKEYData struct {
	Flags     int    `json:"flags"`
	Protocol  int    `json:"protocol"`
	Algorithm int    `json:"algorithm"`
	PublicKey string `json:"public_key"`
}

type dnsServiceBindingData struct {
	Priority int    `json:"priority"`
	Target   string `json:"target"`
	Value    string `json:"value"`
}

type dnsNAPTRData struct {
	Order       int    `json:"order"`
	Preference  int    `json:"preference"`
	Flags       string `json:"flags"`
	Service     string `json:"service"`
	Regex       string `json:"regex"`
	Replacement string `json:"replacement"`
}

type dnsURIData struct {
	Weight int    `json:"weight"`
	Target string `json:"target"`
}

// Each API field must be present, including zero and empty-string values. Unknown
// fields stay read-only instead of being silently dropped by struct decoding.
func decodeDNSData(raw json.RawMessage, value any, names ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		field, exists := fields[name]
		if !exists || bytes.Equal(bytes.TrimSpace(field), []byte("null")) {
			return false
		}
	}
	return json.Unmarshal(raw, value) == nil
}

func dnsUint(value, max int) bool { return value >= 0 && value <= max }

func normalizeDNSHex(value string, size int) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) == 0 || len(value) > 8192 || size > 0 && len(value) != size*2 {
		return "", false
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", false
	}
	return strings.ToLower(value), true
}

func dnsText(value string, limit int) bool {
	if len(value) > limit {
		return false
	}
	for _, ch := range value {
		if ch < 32 || ch > 126 {
			return false
		}
	}
	return true
}

func normalizeAdvancedDNSData(recordType, name string, raw json.RawMessage) (json.RawMessage, error) {
	var value any
	switch recordType {
	case "TLSA":
		var data dnsTLSAData
		if !decodeDNSData(raw, &data, "usage", "selector", "matching_type", "certificate") || !dnsUint(data.Usage, 3) || !dnsUint(data.Selector, 1) || !dnsUint(data.MatchingType, 2) {
			return nil, ErrDNSWriteUnsupported
		}
		labels := strings.Split(name, ".")
		if len(labels) < 3 || !strings.HasPrefix(labels[0], "_") || !slices.Contains([]string{"_tcp", "_udp", "_sctp"}, labels[1]) {
			return nil, ErrDNSWriteUnsupported
		}
		port, err := strconv.Atoi(strings.TrimPrefix(labels[0], "_"))
		if err != nil || port < 1 || port > 65535 || labels[0] != "_"+strconv.Itoa(port) {
			return nil, ErrDNSWriteUnsupported
		}
		var ok bool
		data.Certificate, ok = normalizeDNSHex(data.Certificate, []int{0, 32, 64}[data.MatchingType])
		if !ok {
			return nil, ErrDNSWriteUnsupported
		}
		value = data
	case "SSHFP":
		var data dnsSSHFPData
		if !decodeDNSData(raw, &data, "algorithm", "type", "fingerprint") || !slices.Contains([]int{1, 2, 3, 4, 6}, data.Algorithm) || !slices.Contains([]int{1, 2}, data.Type) {
			return nil, ErrDNSWriteUnsupported
		}
		var ok bool
		data.Fingerprint, ok = normalizeDNSHex(data.Fingerprint, map[int]int{1: 20, 2: 32}[data.Type])
		if !ok {
			return nil, ErrDNSWriteUnsupported
		}
		value = data
	case "DS":
		var data dnsDSData
		if !decodeDNSData(raw, &data, "key_tag", "algorithm", "digest_type", "digest") || !dnsUint(data.KeyTag, 65535) || data.Algorithm < 1 || data.Algorithm > 255 || !slices.Contains([]int{1, 2, 4}, data.DigestType) {
			return nil, ErrDNSWriteUnsupported
		}
		var ok bool
		data.Digest, ok = normalizeDNSHex(data.Digest, map[int]int{1: 20, 2: 32, 4: 48}[data.DigestType])
		if !ok {
			return nil, ErrDNSWriteUnsupported
		}
		value = data
	case "DNSKEY":
		var data dnsDNSKEYData
		if !decodeDNSData(raw, &data, "flags", "protocol", "algorithm", "public_key") || !dnsUint(data.Flags, 65535) || data.Flags & ^385 != 0 || data.Protocol != 3 || data.Algorithm < 1 || data.Algorithm > 255 {
			return nil, ErrDNSWriteUnsupported
		}
		data.PublicKey = strings.TrimSpace(data.PublicKey)
		if !dnsText(data.PublicKey, 8192) {
			return nil, ErrDNSWriteUnsupported
		}
		key, err := base64.StdEncoding.Strict().DecodeString(data.PublicKey)
		if err != nil || len(key) == 0 {
			return nil, ErrDNSWriteUnsupported
		}
		data.PublicKey = base64.StdEncoding.EncodeToString(key)
		value = data
	case "HTTPS", "SVCB":
		var data dnsServiceBindingData
		if !decodeDNSData(raw, &data, "priority", "target", "value") || !dnsUint(data.Priority, 65535) {
			return nil, ErrDNSWriteUnsupported
		}
		var err error
		data.Target, err = normalizeDNSDomainTarget(data.Target)
		if err != nil || data.Priority == 0 && (data.Target == "." || strings.TrimSpace(data.Value) != "") {
			return nil, ErrDNSWriteUnsupported
		}
		data.Value, err = normalizeDNSServiceParams(data.Value)
		if err != nil {
			return nil, err
		}
		value = data
	case "NAPTR":
		var data dnsNAPTRData
		if !decodeDNSData(raw, &data, "order", "preference", "flags", "service", "regex", "replacement") || !dnsUint(data.Order, 65535) || !dnsUint(data.Preference, 65535) || !dnsText(data.Service, 255) || !dnsText(data.Regex, 255) {
			return nil, ErrDNSWriteUnsupported
		}
		data.Flags = strings.ToLower(data.Flags)
		if !slices.Contains([]string{"", "s", "a", "u", "p"}, data.Flags) {
			return nil, ErrDNSWriteUnsupported
		}
		var err error
		data.Replacement, err = normalizeDNSDomainTarget(data.Replacement)
		if err != nil || data.Regex != "" && (data.Replacement != "." || !validNAPTRRegexp(data.Regex)) {
			return nil, ErrDNSWriteUnsupported
		}
		value = data
	case "URI":
		var data dnsURIData
		if !decodeDNSData(raw, &data, "weight", "target") || !dnsUint(data.Weight, 65535) || !dnsText(data.Target, 2048) || strings.ContainsAny(data.Target, " \"<>") {
			return nil, ErrDNSWriteUnsupported
		}
		uri, err := url.Parse(data.Target)
		if err != nil || !uri.IsAbs() || uri.Host == "" && uri.Opaque == "" {
			return nil, ErrDNSWriteUnsupported
		}
		value = data
	default:
		return nil, ErrDNSWriteUnsupported
	}
	return json.Marshal(value)
}

func validNAPTRRegexp(value string) bool {
	if len(value) < 4 {
		return false
	}
	delimiter := value[0]
	if delimiter == '\\' || delimiter >= '0' && delimiter <= '9' || delimiter >= 'a' && delimiter <= 'z' || delimiter >= 'A' && delimiter <= 'Z' || delimiter == ' ' {
		return false
	}
	separators := 0
	for index := 1; index < len(value); index++ {
		if value[index] == '\\' {
			index++
			continue
		}
		if value[index] == delimiter {
			separators++
			if separators == 2 {
				return value[index+1:] == "" || value[index+1:] == "i"
			}
		}
	}
	return false
}

func normalizeDNSDomainTarget(target string) (string, error) {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "." {
		return target, nil
	}
	target = strings.TrimSuffix(target, ".")
	if target == "" || strings.Contains(target, "*") {
		return "", ErrDNSWriteUnsupported
	}
	return NormalizeDNSRecordSearch(target, target)
}

func normalizeDNSServiceParams(value string) (string, error) {
	if !dnsText(value, 4096) {
		return "", ErrDNSWriteUnsupported
	}
	// Do not allow zone-file comments or grouping to discard any input. These
	// characters remain valid inside quoted values (e.g. a DoH URI template).
	quoted, escaped := false, false
	for _, ch := range value {
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
		} else if ch == '"' {
			quoted = !quoted
		} else if !quoted && strings.ContainsRune(";()", ch) {
			return "", ErrDNSWriteUnsupported
		}
	}
	if quoted || escaped {
		return "", ErrDNSWriteUnsupported
	}
	rr, err := dns.NewRR(". 300 IN SVCB 1 . " + value)
	if err != nil {
		return "", ErrDNSWriteUnsupported
	}
	params := rr.(*dns.SVCB).Value
	present := map[dns.SVCBKey]bool{}
	for _, param := range params {
		if present[param.Key()] || param.Key() > dns.SVCB_OHTTP {
			return "", ErrDNSWriteUnsupported
		}
		present[param.Key()] = true
	}
	if present[dns.SVCB_NO_DEFAULT_ALPN] && !present[dns.SVCB_ALPN] {
		return "", ErrDNSWriteUnsupported
	}
	for _, param := range params {
		switch param := param.(type) {
		case *dns.SVCBMandatory:
			seen := map[dns.SVCBKey]bool{}
			if len(param.Code) == 0 {
				return "", ErrDNSWriteUnsupported
			}
			for _, key := range param.Code {
				if key == dns.SVCB_MANDATORY || seen[key] || !present[key] {
					return "", ErrDNSWriteUnsupported
				}
				seen[key] = true
			}
			slices.Sort(param.Code)
		case *dns.SVCBAlpn:
			if len(param.Alpn) == 0 || slices.ContainsFunc(param.Alpn, func(protocol string) bool { return len(protocol) == 0 || len(protocol) > 255 }) {
				return "", ErrDNSWriteUnsupported
			}
		case *dns.SVCBPort:
			if param.Port == 0 {
				return "", ErrDNSWriteUnsupported
			}
		case *dns.SVCBECHConfig:
			if len(param.ECH) == 0 {
				return "", ErrDNSWriteUnsupported
			}
		case *dns.SVCBDoHPath:
			if !strings.HasPrefix(param.Template, "/") || !strings.Contains(param.Template, "{?dns}") && !strings.Contains(param.Template, "{&dns}") {
				return "", ErrDNSWriteUnsupported
			}
		}
	}
	slices.SortFunc(params, func(a, b dns.SVCBKeyValue) int { return int(a.Key()) - int(b.Key()) })
	parts := make([]string, 0, len(params))
	for _, param := range params {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, param.Key(), param.String()))
	}
	canonical := strings.Join(parts, " ")
	if len(canonical) > 4096 {
		return "", ErrDNSWriteUnsupported
	}
	return canonical, nil
}
