package tunnel

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

type IngressImport struct {
	Routing
	Protocol            string `json:"protocol"`
	CredentialsReplaced bool   `json:"credentialsReplaced"`
}

func importIssue(field, message string) error {
	return &RoutingValidationError{Issues: []RoutingIssue{{field, "unsupported_configuration", message}}}
}

func ingressYAMLMap(node *yaml.Node, prefix string) (map[string]*yaml.Node, error) {
	if node.Kind != yaml.MappingNode {
		return nil, importIssue(prefix, "a mapping is required")
	}
	fields := map[string]*yaml.Node{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, importIssue(prefix, "mapping keys must be strings")
		}
		if _, exists := fields[key.Value]; exists {
			return nil, importIssue(prefix+"."+key.Value, "duplicate fields are not supported")
		}
		fields[key.Value] = node.Content[i+1]
	}
	return fields, nil
}

func rejectIngressAliases(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return importIssue("file", "YAML aliases and anchors are not supported")
	}
	for _, child := range node.Content {
		if err := rejectIngressAliases(child); err != nil {
			return err
		}
	}
	return nil
}

func importIngressYAML(data []byte, id string) (IngressImport, error) {
	var result IngressImport
	if len(data) == 0 || len(data) > RoutingLimit {
		return result, importIssue("file", "configuration must fit within 64 KiB")
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	var doc, extra yaml.Node
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(&extra) != io.EOF {
		return result, importIssue("file", "one valid YAML document is required")
	}
	if err := rejectIngressAliases(&doc); err != nil {
		return result, err
	}
	fields, err := ingressYAMLMap(doc.Content[0], "file")
	if err != nil {
		return result, err
	}
	for field := range fields {
		switch field {
		case "tunnel", "credentials-file", "protocol", "url", "ingress", "originRequest", "http-host-header", "origin-server-name", "no-tls-verify", "proxy-connect-timeout", "proxy-tls-timeout":
		default:
			return result, importIssue(field, "this configuration field is not supported")
		}
	}
	tunnelID, err := yamlString(fields, "tunnel")
	if err != nil {
		return result, importIssue("tunnel", "tunnel must be a UUID string")
	}
	if tunnelID != "" && !strings.EqualFold(tunnelID, id) {
		return result, importIssue("tunnel", "configuration belongs to a different tunnel")
	}
	credentialPath, err := yamlString(fields, "credentials-file")
	if err != nil || len(credentialPath) > 4096 {
		return result, importIssue("credentials-file", "credentials path must be a bounded string")
	}
	result.CredentialsReplaced = credentialPath != ""
	result.Protocol, err = yamlString(fields, "protocol")
	if err != nil {
		return result, importIssue("protocol", "protocol must be a string")
	}
	if result.Protocol == "" {
		result.Protocol = "auto"
	}
	if !validProtocol(result.Protocol) {
		return result, importIssue("protocol", "unsupported tunnel protocol")
	}
	result.OriginURL, err = yamlString(fields, "url")
	if err != nil {
		return result, importIssue("url", "URL must be a string")
	}
	result.ConfigMode = RoutingSimple
	result.OriginRequest, err = importOriginYAML(fields["originRequest"], "originRequest")
	if err != nil {
		return result, err
	}
	flagFields := map[string]*yaml.Node{}
	for flag, key := range map[string]string{"http-host-header": "httpHostHeader", "origin-server-name": "originServerName", "no-tls-verify": "noTLSVerify", "proxy-connect-timeout": "connectTimeout", "proxy-tls-timeout": "tlsTimeout"} {
		if node := fields[flag]; node != nil {
			flagFields[key] = node
		}
	}
	if len(flagFields) > 0 {
		if fields["originRequest"] != nil || fields["ingress"] != nil {
			return result, importIssue("originRequest", "single-origin flags cannot be mixed with ingress or originRequest")
		}
		result.OriginRequest, err = importOriginFields(flagFields, "originRequest")
		if err != nil {
			return result, err
		}
	}
	if node := fields["ingress"]; node != nil {
		if node.Kind != yaml.SequenceNode || len(node.Content) == 0 || len(node.Content) > MaxIngressRules {
			return result, importIssue("ingress", "ingress must contain 1 to 64 rules including fallback")
		}
		result.ConfigMode, result.Ingress = RoutingIngress, &Ingress{Rules: []IngressRule{}}
		for i, ruleNode := range node.Content {
			prefix := fmt.Sprintf("ingress[%d]", i)
			fields, err := ingressYAMLMap(ruleNode, prefix)
			if err != nil {
				return result, err
			}
			for field := range fields {
				if field != "hostname" && field != "path" && field != "service" && field != "originRequest" {
					return result, importIssue(prefix+"."+field, "this rule field is not supported")
				}
			}
			rule := IngressRule{ID: fmt.Sprintf("rule-%d", i)}
			rule.OriginRequest, err = importOriginYAML(fields["originRequest"], prefix+".originRequest")
			if err != nil {
				return result, err
			}
			for key, dst := range map[string]*string{"hostname": &rule.Hostname, "path": &rule.Path, "service": &rule.Service} {
				*dst, err = yamlString(fields, key)
				if err != nil {
					return result, importIssue(prefix+"."+key, "rule fields must be strings")
				}
			}
			if i == len(node.Content)-1 {
				if rule.Hostname != "" || rule.Path != "" {
					return result, importIssue(prefix, "last rule must be an unconditional fallback")
				}
				result.Ingress.Fallback.Service = rule.Service
				result.Ingress.Fallback.OriginRequest = rule.OriginRequest
			} else {
				result.Ingress.Rules = append(result.Ingress.Rules, rule)
			}
		}
	}
	result.Routing, err = normalizeRouting(result.Routing)
	return result, err
}

func importOriginYAML(node *yaml.Node, prefix string) (*OriginRequest, error) {
	if node == nil {
		return nil, nil
	}
	fields, err := ingressYAMLMap(node, prefix)
	if err != nil {
		return nil, err
	}
	return importOriginFields(fields, prefix)
}

func importOriginFields(fields map[string]*yaml.Node, prefix string) (*OriginRequest, error) {
	o := &OriginRequest{}
	for key, node := range fields {
		switch key {
		case "httpHostHeader", "originServerName", "connectTimeout", "tlsTimeout":
			if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
				return nil, importIssue(prefix+"."+key, "a string is required")
			}
			value := node.Value
			switch key {
			case "httpHostHeader":
				o.HTTPHostHeader = &value
			case "originServerName":
				o.OriginServerName = &value
			case "connectTimeout":
				o.ConnectTimeout = value
			case "tlsTimeout":
				o.TLSTimeout = value
			}
		case "noTLSVerify":
			if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
				return nil, importIssue(prefix+"."+key, "a boolean is required")
			}
			var value bool
			if node.Decode(&value) != nil {
				return nil, importIssue(prefix+"."+key, "a boolean is required")
			}
			o.NoTLSVerify = &value
		default:
			return nil, importIssue(prefix+"."+key, "this origin setting is not supported")
		}
	}
	return o, nil
}
