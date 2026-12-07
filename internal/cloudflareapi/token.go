package cloudflareapi

import (
	"encoding/json"
	"errors"
	"os"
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
	if len(data) > 64<<10 || json.Unmarshal(data, &token) != nil || token.Schema != 1 || !ValidAccountID(token.AccountID) || token.Revision < 1 || token.Revision >= 1<<52 || token.Token != "" && (!ValidToken(token.Token) || !ValidProvider(token.VerifiedService) && token.VerifiedService != "dns" || token.CheckedAt.IsZero()) {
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
