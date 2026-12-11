package cloudflared

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type TunnelConnection struct {
	ID       string    `json:"id"`
	Colo     string    `json:"colo_name"`
	Pending  bool      `json:"is_pending_reconnect"`
	OriginIP string    `json:"origin_ip"`
	OpenedAt time.Time `json:"opened_at"`
}

type TunnelConnector struct {
	ID          string             `json:"id"`
	Version     string             `json:"version"`
	Arch        string             `json:"arch"`
	RunAt       time.Time          `json:"run_at"`
	Connections []TunnelConnection `json:"conns"`
}

func (a *Account) ReadTunnelToken(ctx context.Context, id string) ([]byte, error) {
	if !ValidUUID(id) {
		return nil, ErrInvalidCredentials
	}
	client, cert, err := a.tunnelAPI()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var token string
	_, err = client.JSON(ctx, cert.APIToken, "GET", "/accounts/"+strings.ToLower(cert.AccountID)+"/cfd_tunnel/"+id+"/token", nil, &token)
	if err != nil {
		return nil, err
	}
	credentials, err := ParseTunnelToken(token, id)
	if err != nil || !strings.EqualFold(credentials.AccountTag, cert.AccountID) {
		return nil, ErrInvalidCredentials
	}
	return json.Marshal(credentials)
}

func (a *Account) CreateCloudRemote(ctx context.Context, name string) (RemoteTunnel, []byte, error) {
	a.operation.Lock()
	defer a.operation.Unlock()
	client, cert, err := a.tunnelAPI()
	if err != nil {
		return RemoteTunnel{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var raw struct {
		ID        string    `json:"id"`
		Name      string    `json:"name"`
		Source    string    `json:"config_src"`
		CreatedAt time.Time `json:"created_at"`
	}
	_, err = client.JSON(ctx, cert.APIToken, "POST", "/accounts/"+strings.ToLower(cert.AccountID)+"/cfd_tunnel", map[string]string{"name": name, "config_src": "cloudflare"}, &raw)
	remote := RemoteTunnel{ID: raw.ID, Name: raw.Name, ConfigSource: raw.Source, CreatedAt: raw.CreatedAt, RemoteState: "disconnected"}
	if err != nil {
		return remote, nil, err
	}
	if !ValidUUID(raw.ID) || raw.Name != name || raw.Source != "cloudflare" {
		return RemoteTunnel{}, nil, &cloudflareapi.Error{InvalidResponse: true}
	}
	credentials, err := a.ReadTunnelToken(ctx, raw.ID)
	return remote, credentials, err
}

func (a *Account) ReadTunnelConnectors(ctx context.Context, id string) ([]TunnelConnector, error) {
	if !ValidUUID(id) {
		return nil, ErrInvalidCredentials
	}
	client, cert, err := a.tunnelAPI()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var items []TunnelConnector
	_, err = client.JSON(ctx, cert.APIToken, "GET", "/accounts/"+strings.ToLower(cert.AccountID)+"/cfd_tunnel/"+id+"/connections", nil, &items)
	if err != nil {
		return nil, err
	}
	if len(items) > 256 {
		return nil, &cloudflareapi.Error{InvalidResponse: true}
	}
	for _, item := range items {
		if !ValidUUID(item.ID) || len(item.Connections) > 256 || len(item.Arch) > 128 || len(item.Version) > 128 {
			return nil, &cloudflareapi.Error{InvalidResponse: true}
		}
	}
	if items == nil {
		items = []TunnelConnector{}
	}
	return items, nil
}
