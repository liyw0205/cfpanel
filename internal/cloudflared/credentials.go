package cloudflared

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
)

func ParseTunnelCredentials(data []byte, expectedID string) (TunnelCredentials, error) {
	var c TunnelCredentials
	if len(data) == 0 || len(data) > CredentialLimit {
		return c, ErrInvalidCredentials
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	c.TunnelID = strings.ToLower(c.TunnelID)
	account, accountErr := hex.DecodeString(c.AccountTag)
	secret, secretErr := base64.StdEncoding.DecodeString(c.TunnelSecret)
	if !ValidUUID(c.TunnelID) || expectedID != "" && c.TunnelID != expectedID ||
		accountErr != nil || len(account) != 16 || secretErr != nil || len(secret) < 32 || len(secret) > 1024 || c.Endpoint != "" {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	return c, nil
}
