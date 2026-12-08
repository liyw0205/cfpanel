package cloudflareapi

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

const GlobalTokenPath = "cloudflare/api-token.json"

var ErrTokenFile = errors.New("Cloudflare API Token 配置无效")

type TokenCredential struct {
	Schema          int       `json:"schema"`
	AccountID       string    `json:"accountId"`
	Token           string    `json:"token"`
	Revision        int64     `json:"revision"`
	VerifiedService string    `json:"verifiedService,omitempty"`
	CheckedAt       time.Time `json:"checkedAt"`
	Services        *[]string `json:"services,omitempty"`
	Enabled         *bool     `json:"enabled,omitempty"`
}

func (c TokenCredential) Allows(service string) bool {
	return c.Token != "" && (c.Services == nil || slices.Contains(*c.Services, service))
}

func (c TokenCredential) Active() bool { return c.Token != "" && (c.Enabled == nil || *c.Enabled) }

func ValidTokenServices(services []string) bool {
	seen := map[string]bool{}
	for _, service := range services {
		if service != "dns" && !ValidProvider(service) || seen[service] {
			return false
		}
		seen[service] = true
	}
	return len(services) <= 3
}

func ValidToken(token string) bool {
	if len(token) < 8 || len(token) > 8192 {
		return false
	}
	for _, r := range token {
		if r < 33 || r > 126 {
			return false
		}
	}
	return true
}

func ParseToken(data []byte) (TokenCredential, error) {
	var token TokenCredential
	if len(data) > 64<<10 || json.Unmarshal(data, &token) != nil || (token.Schema != 1 && token.Schema != 2) || !ValidAccountID(token.AccountID) || token.Revision < 1 || token.Revision >= 1<<52 || token.Token != "" && (!ValidToken(token.Token) || !ValidProvider(token.VerifiedService) && token.VerifiedService != "dns" || token.CheckedAt.IsZero()) || token.Enabled != nil && *token.Enabled && token.Token == "" || token.Services != nil && !ValidTokenServices(*token.Services) || token.Schema == 1 && (token.Enabled != nil || token.Services != nil) {
		return TokenCredential{}, ErrTokenFile
	}
	return token, nil
}

func ReadGlobalToken(s *store.Store) (TokenCredential, error) {
	data, err := s.Read(GlobalTokenPath, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return TokenCredential{}, nil
	}
	if err != nil {
		return TokenCredential{}, err
	}
	return ParseToken(data)
}
