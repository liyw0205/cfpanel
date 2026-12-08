package config

import (
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/liyw0205/cfpanel/internal/store"
)

var ErrRevision = errors.New("configuration changed; refresh and retry")

type Server struct {
	Bind          string `json:"bind"`
	Port          int    `json:"port"`
	PublicBaseURL string `json:"publicBaseUrl"`
}

func (s Server) Address() string { return net.JoinHostPort(s.Bind, strconv.Itoa(s.Port)) }

type Cloudflared struct {
	BinaryMode         string `json:"binaryMode"`
	ExternalPath       string `json:"externalPath,omitempty"`
	CheckIntervalHours int    `json:"checkIntervalHours"`
}
type Runtime struct {
	Mode             string `json:"mode"`
	SystemdScope     string `json:"systemdScope"`
	AutoStartDefault bool   `json:"autoStartDefault"`
}
type TunnelDefaults struct {
	OriginURL string `json:"originUrl"`
	Protocol  string `json:"protocol"`
}
type Update struct {
	Channel            string `json:"channel"`
	CheckIntervalHours int    `json:"checkIntervalHours"`
}
type Config struct {
	SchemaVersion  int            `json:"schemaVersion"`
	Revision       int64          `json:"revision"`
	Server         Server         `json:"server"`
	Cloudflared    Cloudflared    `json:"cloudflared"`
	Runtime        Runtime        `json:"runtime"`
	TunnelDefaults TunnelDefaults `json:"tunnelDefaults"`
	Update         Update         `json:"update"`
}

func Default() Config {
	return Config{SchemaVersion: 1, Revision: 1, Server: Server{Bind: "0.0.0.0", Port: 19119}, Cloudflared: Cloudflared{BinaryMode: "managed", CheckIntervalHours: 24}, Runtime: Runtime{Mode: "process", SystemdScope: "user"}, TunnelDefaults: TunnelDefaults{OriginURL: "http://localhost:80", Protocol: "auto"}, Update: Update{Channel: "auto", CheckIntervalHours: 24}}
}

func ValidOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && !strings.ContainsAny(raw, "\r\n\t") && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (c Config) Validate() error {
	if c.SchemaVersion < 1 || c.SchemaVersion > 33 || c.Revision < 1 {
		return errors.New("unsupported configuration schema or revision")
	}
	if net.ParseIP(c.Server.Bind) == nil || c.Server.Port < 1 || c.Server.Port > 65535 {
		return errors.New("bind must be an IP address and port must be between 1 and 65535")
	}
	if raw := c.Server.PublicBaseURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || !ValidOrigin(raw) || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return errors.New("publicBaseUrl must be an HTTP(S) origin")
		}
	}
	if c.Cloudflared.BinaryMode != "managed" && c.Cloudflared.BinaryMode != "external" {
		return errors.New("invalid binary mode")
	}
	if c.Cloudflared.BinaryMode == "external" && (!filepath.IsAbs(c.Cloudflared.ExternalPath) || strings.ContainsAny(c.Cloudflared.ExternalPath, "\r\n\x00")) {
		return errors.New("external binary requires an absolute path configured locally")
	}
	if c.Runtime.Mode != "process" && c.Runtime.Mode != "systemd" {
		return errors.New("invalid runtime mode")
	}
	if c.Runtime.SystemdScope != "user" && c.Runtime.SystemdScope != "system" {
		return errors.New("invalid systemd scope")
	}
	if !ValidOrigin(c.TunnelDefaults.OriginURL) {
		return errors.New("originUrl must be an HTTP(S) URL without user credentials")
	}
	if p := c.TunnelDefaults.Protocol; p != "auto" && p != "quic" && p != "http2" {
		return errors.New("invalid protocol")
	}
	if ch := c.Update.Channel; ch != "auto" && ch != "stable" && ch != "prerelease" {
		return errors.New("invalid update channel")
	}
	for _, h := range []int{c.Update.CheckIntervalHours, c.Cloudflared.CheckIntervalHours} {
		if h < 1 || h > 168 {
			return errors.New("check interval must be between 1 and 168 hours")
		}
	}
	return nil
}

func Load(s *store.Store) (Config, error) {
	c := Default()
	err := s.ReadJSON("config.json", &c)
	if errors.Is(err, os.ErrNotExist) {
		err = s.WriteJSON("config.json", c)
	}
	if err != nil {
		return c, err
	}
	return c, c.Validate()
}
