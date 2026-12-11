package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func (m *Manager) ImportCredentials(ctx context.Context, run *tasks.Run, id string, revision int64, data []byte, adopt bool, origin, protocol string) (map[string]any, error) {
	return m.importCredentials(ctx, run, id, revision, data, adopt, origin, protocol, "")
}

func (m *Manager) ImportToken(ctx context.Context, run *tasks.Run, id string, revision int64, token string, adopt bool, protocol string) (map[string]any, error) {
	credentials, err := cloudflared.ParseTunnelToken(token, id)
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(credentials)
	return m.importCredentials(ctx, run, id, revision, data, adopt, "", protocol, "cloudflare")
}

func (m *Manager) importCredentials(ctx context.Context, run *tasks.Run, id string, revision int64, data []byte, adopt bool, origin, protocol, source string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	credentials, err := cloudflared.ParseTunnelCredentials(data, id)
	if err != nil {
		return nil, err
	}
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if item.Ownership == "external" {
		return nil, ErrNotManaged
	}
	if m.runtimeState(id) != "stopped" && m.runtimeState(id) != "failed" {
		return nil, errors.New("stop the tunnel before replacing credentials")
	}
	if item.Ownership != "managed" && !adopt {
		return nil, errors.New("explicit adoption confirmation required")
	}
	state := item.State
	if source == "cloudflare" {
		account := m.accountFor(item.AccountID)
		if account == nil {
			return nil, os.ErrNotExist
		}
		remote, err := account.ReadTunnelConfiguration(ctx, id)
		if err != nil {
			return nil, err
		}
		if remote.Source != "cloudflare" || !strings.EqualFold(remote.AccountID, credentials.AccountTag) {
			return nil, cloudflared.ErrInvalidCredentials
		}
		if state.Ownership == "managed" && state.ConfigSource != "cloudflare" && !adopt {
			return nil, errors.New("confirm adoption before switching to remote configuration")
		}
		state.ConfigSource, state.ConfigMode, state.OriginURL, state.Ingress, state.OriginRequest = "cloudflare", RoutingRemote, "", nil, nil
	}
	if state.Ownership != "managed" {
		if source != "cloudflare" {
			state.ConfigMode = RoutingSimple
		}
		state.Ingress = nil
		if origin != "" {
			state.OriginURL = origin
		}
	} else if origin != "" {
		if routingMode(state.ConfigMode) != RoutingSimple {
			return nil, errors.New("importing credentials cannot replace ingress configuration")
		}
		state.OriginURL = origin
	}
	if protocol == "" {
		protocol = state.Protocol
	}
	if state.ConfigSource == "cloudflare" {
		state.ConfigMode = RoutingRemote
	}
	routing, err := stateRouting(state)
	if err != nil || !validProtocol(protocol) {
		return nil, ErrInvalidInput
	}
	if item.Ownership != "managed" {
		if err := run.Phase("verifying_tunnel_credentials", true); err != nil {
			return nil, err
		}
		accountContext := m.accountFor(item.AccountID)
		if accountContext == nil {
			return nil, os.ErrNotExist
		}
		snapshot, err := accountContext.Refresh(ctx)
		if err != nil {
			return nil, err
		}
		found := false
		for _, remote := range snapshot.Items {
			if remote.ID == id {
				found = true
				break
			}
		}
		if !found {
			return nil, os.ErrNotExist
		}
		if account := accountContext.Status().AccountID; account != "" && !strings.EqualFold(account, credentials.AccountTag) {
			return nil, cloudflared.ErrInvalidCredentials
		}
	}
	profileAccount := m.accountFor(item.AccountID)
	if profileAccount == nil {
		return nil, os.ErrNotExist
	}
	if m.accounts != nil {
		profile, ok := m.accounts.Profile(item.AccountID)
		if !ok || profile.AccountID == "" || !strings.EqualFold(profile.AccountID, credentials.AccountTag) {
			return nil, cloudflared.ErrInvalidCredentials
		}
	} else if identity := profileAccount.Status().AccountID; identity == "" || !strings.EqualFold(identity, credentials.AccountTag) {
		return nil, cloudflared.ErrInvalidCredentials
	}
	state.AccountID = item.AccountID
	if err := run.Phase("saving_tunnel_credentials", false); err != nil {
		return nil, err
	}
	if source == "cloudflare" {
		previous := item.State
		state.Ownership, state.ConfigState, state.CredentialsPresent = "managed", "valid", true
		state.Protocol, state.RuntimeMode, state.RuntimeState = protocol, m.config().Runtime.Mode, "stopped"
		state.RestartRequired, state.AutoStart = false, false
		state.Revision++
		canonical, _ := json.Marshal(credentials)
		if err := m.saveConfiguration(previous, state, "token_adoption", canonical); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "credentialsPresent": true, "configSource": "cloudflare", "revision": state.Revision}, nil
	}
	base := filepath.Join("tunnels", id)
	canonical, _ := json.Marshal(credentials)
	paths := []string{filepath.Join(base, "credentials.json"), filepath.Join(base, "config.yml"), filepath.Join(base, "state.json")}
	previous := make([][]byte, len(paths))
	existed := make([]bool, len(paths))
	for i, path := range paths {
		b, err := m.store.Read(path, 64<<10)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		previous[i], existed[i] = b, err == nil
	}
	rollback := func(cause error) (map[string]any, error) {
		var failures []error
		for i, path := range paths {
			var err error
			if existed[i] {
				err = m.store.Write(path, previous[i])
			} else {
				err = m.store.Remove(path)
			}
			if err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			return nil, errors.New("credential save and rollback failed; inspect local tunnel files")
		}
		return nil, cause
	}
	if err := m.store.Write(paths[0], canonical); err != nil {
		return rollback(err)
	}
	configData, err := m.configYAMLFor(id, protocol, routing)
	if err != nil {
		return rollback(err)
	}
	if err := m.store.Write(paths[1], configData); err != nil {
		return rollback(err)
	}
	state.Ownership, state.ConfigState, state.CredentialsPresent = "managed", "valid", true
	state.Protocol, state.RuntimeMode = protocol, m.config().Runtime.Mode
	state.RuntimeState, state.RestartRequired = "stopped", false
	if item.Ownership != "managed" {
		state.AutoStart = false
	}
	state.Revision++
	if err := writeState(m.store, state); err != nil {
		return rollback(err)
	}
	return map[string]any{"id": id, "credentialsPresent": true, "adopted": adopt, "revision": state.Revision}, nil
}
