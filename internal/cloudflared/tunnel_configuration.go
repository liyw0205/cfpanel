package cloudflared

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type TunnelConfiguration struct {
	AccountID string          `json:"account_id"`
	TunnelID  string          `json:"tunnel_id"`
	Source    string          `json:"source"`
	Version   *int64          `json:"version"`
	Config    json.RawMessage `json:"config"`
}

func ParseTunnelToken(token, expectedID string) (TunnelCredentials, error) {
	if len(token) == 0 || len(token) > CredentialLimit || strings.TrimSpace(token) != token {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	data, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	var raw struct {
		AccountTag   string `json:"a"`
		TunnelSecret string `json:"s"`
		TunnelID     string `json:"t"`
		Endpoint     string `json:"e,omitempty"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	encoded, err := json.Marshal(TunnelCredentials{AccountTag: raw.AccountTag, TunnelSecret: raw.TunnelSecret, TunnelID: raw.TunnelID, Endpoint: raw.Endpoint})
	if err != nil {
		return TunnelCredentials{}, ErrInvalidCredentials
	}
	return ParseTunnelCredentials(encoded, expectedID)
}

func (a *Account) tunnelAPI() (*cloudflareapi.Client, OriginCert, error) {
	data, err := a.Store.Read(a.path("cert.pem"), CredentialLimit)
	if err != nil {
		return nil, OriginCert{}, ErrNotAuthorized
	}
	cert, err := ParseOriginCert(data)
	if err != nil || !cloudflareapi.ValidAccountID(strings.ToLower(cert.AccountID)) {
		return nil, OriginCert{}, ErrNotAuthorized
	}
	client := cloudflareapi.New()
	if a.DNSAPIBase != "" {
		client.BaseURL = a.DNSAPIBase
	}
	if a.DNSClient != nil {
		client.HTTP = a.DNSClient
	}
	return client, cert, nil
}

func (a *Account) ReadTunnelConfiguration(ctx context.Context, id string) (TunnelConfiguration, error) {
	return a.tunnelConfiguration(ctx, http.MethodGet, id, nil)
}

func (a *Account) WriteTunnelConfiguration(ctx context.Context, id string, config json.RawMessage) (TunnelConfiguration, error) {
	return a.tunnelConfiguration(ctx, http.MethodPut, id, config)
}

func (a *Account) tunnelConfiguration(ctx context.Context, method, id string, config json.RawMessage) (TunnelConfiguration, error) {
	var result TunnelConfiguration
	if !ValidUUID(id) {
		return result, ErrInvalidCredentials
	}
	client, cert, err := a.tunnelAPI()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var body any
	if method == http.MethodPut {
		body = struct {
			Config json.RawMessage `json:"config"`
		}{config}
	}
	_, err = client.JSON(ctx, cert.APIToken, method, "/accounts/"+strings.ToLower(cert.AccountID)+"/cfd_tunnel/"+id+"/configurations", body, &result)
	if err != nil {
		return result, err
	}
	if !strings.EqualFold(result.AccountID, cert.AccountID) || result.TunnelID != id || result.Source != "cloudflare" && result.Source != "local" || result.Version == nil || *result.Version < 0 || len(result.Config) == 0 || len(result.Config) > 64<<10 {
		return TunnelConfiguration{}, &cloudflareapi.Error{InvalidResponse: true}
	}
	return result, nil
}
