package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
)

var ErrRestoreBusy = errors.New("stop all managed tunnels and disable their automatic startup before restoring a backup")

func (m *Manager) WithConfigurationRestore(ctx context.Context, apply func() error) error {
	m.maintenance.Lock()
	defer m.maintenance.Unlock()
	resume := m.runtime.PauseRecovery()
	defer resume()
	if err := m.CheckUpdateRecovery(); err != nil {
		return err
	}
	entries, err := os.ReadDir(m.store.Path("tunnels"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if !cloudflared.ValidUUID(entry.Name()) {
			continue
		}
		if m.runtime.Active(entry.Name()) {
			return ErrRestoreBusy
		}
		if _, err := readState(m.store, entry.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ErrRestoreBusy
		}
	}
	items := m.List()
	for _, item := range items {
		if item.Ownership != "managed" {
			continue
		}
		if runtimeIsActive(item.RuntimeState) || item.AutoStart || item.RuntimeState == "unknown" || m.runtime.Active(item.ID) {
			return ErrRestoreBusy
		}
	}
	for _, item := range items {
		if item.Ownership == "managed" && item.RuntimeMode == "systemd" {
			if err := m.systemd.Remove(ctx, item.ID); err != nil {
				return err
			}
		}
	}
	return apply()
}

func (m *Manager) NormalizeBackup(files map[string][]byte, runtimeMode string) (map[string][]byte, error) {
	result := map[string][]byte{}
	for name, b := range files {
		result[name] = b
	}
	var cert cloudflared.OriginCert
	if b := files["cloudflare/cert.pem"]; b != nil {
		var err error
		cert, err = cloudflared.ParseOriginCert(b)
		if err != nil {
			return nil, err
		}
	}
	count := 0
	for name, b := range files {
		if !strings.HasSuffix(name, "/state.json") {
			continue
		}
		count++
		var state State
		root := strings.TrimSuffix(name, "state.json")
		id := strings.TrimSuffix(strings.TrimPrefix(root, "tunnels/"), "/")
		if json.Unmarshal(b, &state) != nil || !cloudflared.ValidUUID(id) || state.ID != id || state.Ownership != "managed" || !safeBackupName(state.Name) || state.Revision < 1 || state.Revision == math.MaxInt64 || !validProtocol(state.Protocol) {
			return nil, ErrInvalidInput
		}
		routing, err := stateRouting(state)
		if err != nil {
			return nil, err
		}
		state.ConfigMode, state.OriginURL, state.Ingress = routing.ConfigMode, routing.OriginURL, routing.Ingress
		if err := ValidateInput(Input{Name: state.Name, OriginURL: routing.OriginURL, ConfigMode: routing.ConfigMode, Ingress: routing.Ingress, Protocol: state.Protocol}); err != nil {
			return nil, err
		}
		if len(state.DisplayName) > 128 || !safeDisplayName(state.DisplayName) || len(state.DNSRoutes) > 256 {
			return nil, ErrInvalidInput
		}
		for _, domain := range state.DNSRoutes {
			if !ValidDomain(domain) {
				return nil, ErrInvalidInput
			}
		}
		if credential := files[root+"credentials.json"]; credential != nil {
			parsed, err := cloudflared.ParseTunnelCredentials(credential, id)
			if err != nil || cert.AccountID != "" && cert.AccountID != parsed.AccountTag {
				return nil, cloudflared.ErrInvalidCredentials
			}
		}
		state.RuntimeMode, state.RuntimeState, state.AutoStart = runtimeMode, "stopped", false
		if current, err := readState(m.store, id); err == nil && current.Revision > state.Revision {
			state.Revision = current.Revision
		}
		if state.Revision == math.MaxInt64 {
			return nil, ErrInvalidInput
		}
		state.Revision++
		state.RestartRequired, state.LastError = false, ""
		state.UpdatedAt = time.Now().UTC()
		result[name], _ = json.Marshal(state)
		configData, err := m.configYAMLFor(id, state.Protocol, routing)
		if err != nil {
			return nil, err
		}
		result[root+"config.yml"] = configData
	}
	for name := range files {
		if strings.HasSuffix(name, "/credentials.json") && files[strings.TrimSuffix(name, "credentials.json")+"state.json"] == nil {
			return nil, ErrInvalidInput
		}
	}
	if count > 256 {
		return nil, ErrInvalidInput
	}
	return result, nil
}
func safeBackupName(name string) bool {
	return namePattern.MatchString(name) && !cloudflared.ValidUUID(strings.ToLower(name))
}
