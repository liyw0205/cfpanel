package cloudflared

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var ErrIngressUnavailable = errors.New("cloudflared lacks ingress validation and matching capability")
var ErrIngressInvalid = errors.New("cloudflared rejected the ingress configuration")
var ingressMatchPattern = regexp.MustCompile(`(?m)^Matched rule #([0-9]+)\s*$`)

type IngressMatch struct {
	RuleIndex int `json:"ruleIndex"`
}

func validIngressSample(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 4096 && !strings.ContainsAny(raw, "\x00\r\n\t") && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (m *Manager) ValidateIngress(ctx context.Context, configPath, home, sample string) (*IngressMatch, error) {
	status := m.Status(ctx)
	if !status.Usable {
		return nil, ErrUnavailable
	}
	if !status.Capabilities.Ingress {
		return nil, ErrIngressUnavailable
	}
	if !filepath.IsAbs(configPath) || !filepath.IsAbs(home) || sample != "" && !validIngressSample(sample) {
		return nil, ErrIngressInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	base := []string{"--no-autoupdate", "tunnel", "--config", configPath, "ingress"}
	execute := m.Execute
	if execute == nil {
		execute = Execute
	}
	if _, err := execute(ctx, m.Binary(), home, append(append([]string{}, base...), "validate"), nil); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrIngressInvalid
	}
	if sample == "" {
		return nil, nil
	}
	data, err := execute(ctx, m.Binary(), home, append(append([]string{}, base...), "rule", sample), nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrIngressInvalid
	}
	matches := ingressMatchPattern.FindAllSubmatch(data, -1)
	if len(matches) != 1 {
		return nil, ErrIngressInvalid
	}
	index, err := strconv.Atoi(string(matches[0][1]))
	if err != nil || index < 0 || index >= 64 {
		return nil, ErrIngressInvalid
	}
	return &IngressMatch{RuleIndex: index}, nil
}
