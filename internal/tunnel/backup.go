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
		if intent, err := m.remoteIntent(entry.Name()); err != nil || intent != nil {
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
	accountIDs := map[string]string{cloudflared.LegacyAccountID: ""}
	legacyIdentity := ""
	savedProfiles := []cloudflared.AccountProfile{}
	if b := files["cloudflare/cert.pem"]; b != nil {
		cert, err := cloudflared.ParseOriginCert(b)
		if err != nil {
			return nil, err
		}
		legacyIdentity = strings.ToLower(cert.AccountID)
		if legacyIdentity != "" && len(legacyIdentity) != 32 {
			return nil, cloudflared.ErrInvalidCredentials
		}
	}
	if data := files["cloudflare/accounts/registry.json"]; data != nil {
		profiles, registryLegacyID, err := cloudflared.ParseAccountRegistry(data)
		if err != nil {
			return nil, err
		}
		savedProfiles = profiles
		if registryLegacyID != "" && legacyIdentity != "" && !strings.EqualFold(registryLegacyID, legacyIdentity) {
			return nil, cloudflared.ErrInvalidCredentials
		}
		if registryLegacyID != "" {
			legacyIdentity = registryLegacyID
		}
		for _, profile := range profiles {
			accountIDs[profile.ID] = strings.ToLower(profile.AccountID)
		}
	}
	accountIDs[cloudflared.LegacyAccountID] = legacyIdentity
	for id, identity := range accountIDs {
		if id != cloudflared.LegacyAccountID && identity != "" && accountIDs[cloudflared.LegacyAccountID] != "" && strings.EqualFold(identity, accountIDs[cloudflared.LegacyAccountID]) {
			return nil, ErrInvalidInput
		}
	}
	for name, data := range files {
		if !strings.HasPrefix(name, "cloudflare/accounts/") || !strings.HasSuffix(name, "/cert.pem") {
			continue
		}
		profileID := strings.TrimSuffix(strings.TrimPrefix(name, "cloudflare/accounts/"), "/cert.pem")
		if len(profileID) != 32 || accountIDs[profileID] == "" && !containsAccountProfile(savedProfiles, profileID) {
			return nil, ErrInvalidInput
		}
		cert, err := cloudflared.ParseOriginCert(data)
		if err != nil || cert.AccountID == "" {
			return nil, cloudflared.ErrInvalidCredentials
		}
		identity := strings.ToLower(cert.AccountID)
		if accountIDs[profileID] != "" && !strings.EqualFold(accountIDs[profileID], identity) {
			return nil, cloudflared.ErrInvalidCredentials
		}
		for otherID, otherIdentity := range accountIDs {
			if otherID != profileID && otherIdentity != "" && strings.EqualFold(otherIdentity, identity) {
				return nil, ErrInvalidInput
			}
		}
		accountIDs[profileID] = identity
		for i := range savedProfiles {
			if savedProfiles[i].ID == profileID {
				savedProfiles[i].AccountID = identity
			}
		}
	}
	registry, err := json.Marshal(struct {
		Schema          int                          `json:"schema"`
		LegacyAccountID string                       `json:"legacyAccountId,omitempty"`
		Profiles        []cloudflared.AccountProfile `json:"profiles"`
	}{Schema: 1, LegacyAccountID: legacyIdentity, Profiles: savedProfiles})
	if err != nil {
		return nil, err
	}
	if _, _, err := cloudflared.ParseAccountRegistry(registry); err != nil {
		return nil, err
	}
	result["cloudflare/accounts/registry.json"] = registry
	count := 0
	for name, data := range files {
		if strings.HasPrefix(name, "tunnels/") && strings.HasSuffix(name, "/history.json") {
			id := strings.TrimSuffix(strings.TrimPrefix(name, "tunnels/"), "/history.json")
			if _, err := ParseConfigurationHistory(data, id); err != nil || files["tunnels/"+id+"/state.json"] == nil {
				return nil, ErrInvalidInput
			}
		}
	}
	for name, b := range files {
		if !strings.HasPrefix(name, "tunnels/") || !strings.HasSuffix(name, "/state.json") {
			continue
		}
		count++
		var state State
		root := strings.TrimSuffix(name, "state.json")
		id := strings.TrimSuffix(strings.TrimPrefix(root, "tunnels/"), "/")
		if json.Unmarshal(b, &state) != nil || !cloudflared.ValidUUID(id) || state.ID != id || state.Ownership != "managed" && state.Ownership != "remote_only" && state.Ownership != "external" || !safeBackupName(state.Name) || state.Revision < 1 || state.Revision == math.MaxInt64 {
			return nil, ErrInvalidInput
		}
		accountID := stateAccountID(state)
		if accountID != cloudflared.LegacyAccountID {
			if len(accountID) != 32 || !containsAccountProfile(savedProfiles, accountID) {
				return nil, ErrInvalidInput
			}
		}
		state.AccountID = accountID
		var routing Routing
		if state.Ownership == "managed" {
			if state.ConfigSource != "" && state.ConfigSource != "local" && state.ConfigSource != "cloudflare" {
				return nil, ErrInvalidInput
			}
			if !validProtocol(state.Protocol) {
				return nil, ErrInvalidInput
			}
			routing, err = stateRouting(state)
			if err != nil {
				return nil, err
			}
			state.ConfigMode, state.OriginURL, state.Ingress = routing.ConfigMode, routing.OriginURL, routing.Ingress
			state.OriginRequest = routing.OriginRequest
			if err := ValidateInput(Input{Name: state.Name, OriginURL: routing.OriginURL, ConfigMode: routing.ConfigMode, Ingress: routing.Ingress, OriginRequest: routing.OriginRequest, Protocol: state.Protocol}); err != nil && state.ConfigSource != "cloudflare" {
				return nil, err
			}
		} else if state.OriginURL != "" || state.ConfigMode != "" || state.Ingress != nil || state.OriginRequest != nil || state.AutoStart || state.RuntimeMode != "" && state.RuntimeMode != "none" || files[root+"credentials.json"] != nil {
			return nil, ErrInvalidInput
		}
		if len(state.DisplayName) > 128 || !safeDisplayName(state.DisplayName) || len(state.DNSRoutes) > 256 || len(state.DNSBindings) > 256 {
			return nil, ErrInvalidInput
		}
		for _, domain := range state.DNSRoutes {
			if !validDNSHostname(domain) {
				return nil, ErrInvalidInput
			}
		}
		bindingIDs := map[string]bool{}
		for _, binding := range state.DNSBindings {
			key := binding.AccountID + ":" + binding.ZoneID + ":" + binding.RecordID
			if binding.AccountID != accountID || !cloudflared.ValidDNSResourceID(binding.ZoneID) || !cloudflared.ValidDNSResourceID(binding.RecordID) || !validDNSHostname(binding.Name) || binding.Type != "CNAME" || !strings.EqualFold(strings.TrimSuffix(binding.Target, "."), id+".cfargotunnel.com") || binding.Source != "panel" && binding.Source != "discovered" || binding.VerificationState != "verified" && binding.VerificationState != "unverified" && binding.VerificationState != "missing" || binding.CheckedAt.IsZero() || bindingIDs[key] {
				return nil, ErrInvalidInput
			}
			bindingIDs[key] = true
		}
		if credential := files[root+"credentials.json"]; credential != nil {
			parsed, err := cloudflared.ParseTunnelCredentials(credential, id)
			accountIdentity := accountIDs[accountID]
			if err != nil || accountID != cloudflared.LegacyAccountID && accountIdentity == "" || accountIdentity != "" && !strings.EqualFold(accountIdentity, parsed.AccountTag) {
				return nil, cloudflared.ErrInvalidCredentials
			}
		}
		if state.Ownership == "managed" {
			state.RuntimeMode, state.RuntimeState, state.AutoStart = runtimeMode, "stopped", false
		} else {
			state = State{
				ID: state.ID, AccountID: state.AccountID, Name: state.Name, DisplayName: state.DisplayName, Revision: state.Revision,
				Ownership: state.Ownership, ConfigState: "missing_credentials", RuntimeMode: "none",
				RuntimeState: "stopped", RemoteState: "unknown", DNSRoutes: state.DNSRoutes,
				DNSBindings: state.DNSBindings, CreatedAt: state.CreatedAt,
			}
		}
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
		if state.Ownership == "managed" {
			configData, err := m.configYAMLFor(id, state.Protocol, routing)
			if err != nil {
				return nil, err
			}
			result[root+"config.yml"] = configData
		}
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

func containsAccountProfile(profiles []cloudflared.AccountProfile, id string) bool {
	for _, profile := range profiles {
		if profile.ID == id {
			return true
		}
	}
	return false
}

func safeBackupName(name string) bool {
	return namePattern.MatchString(name) && !cloudflared.ValidUUID(strings.ToLower(name))
}
