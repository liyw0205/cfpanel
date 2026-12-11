package app

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func (a *App) ValidateBackup(data []byte) (map[string][]byte, error) {
	files, _, err := backup.Parse(data)
	if err != nil {
		return nil, err
	}
	var cfg config.Config
	if json.Unmarshal(files["config.json"], &cfg) != nil {
		return nil, backup.ErrInvalid
	}
	for name, data := range files {
		if name == "cloudflare/dns-token.json" || strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/dns-token.json") {
			if token, err := cloudflared.ParseDNSTokenCredential(data); err != nil || token.Disabled && cfg.SchemaVersion < 20 {
				return nil, backup.ErrInvalid
			}
		}
		if name == "cloudflare/dns-write-intents.json" || strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/dns-write-intents.json") {
			if err := cloudflared.ValidateDNSWriteIntentFile(data); err != nil {
				return nil, backup.ErrInvalid
			}
		}
	}
	// Host paths are deliberately not imported, including an external binary path.
	cfg.Cloudflared.ExternalPath = a.Config().Cloudflared.ExternalPath
	cfg.Cloudflared.BinaryMode = a.Config().Cloudflared.BinaryMode
	if cfg.Validate() != nil {
		return nil, backup.ErrInvalid
	}
	normalized, err := a.Tunnels.NormalizeBackup(files, a.Config().Runtime.Mode)
	if err != nil {
		return nil, backup.ErrInvalid
	}
	profiles, legacyIdentity, err := cloudflared.ParseAccountRegistry(normalized["cloudflare/accounts/registry.json"])
	if err != nil {
		return nil, backup.ErrInvalid
	}
	profileIdentities := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		profileIdentities[profile.ID] = profile.AccountID
	}
	profileIdentities["legacy"] = legacyIdentity
	for name, data := range normalized {
		if strings.HasPrefix(name, "tunnels/") && strings.HasSuffix(name, "/history.json") && cfg.SchemaVersion < 55 {
			return nil, backup.ErrInvalid
		}
		if strings.HasPrefix(name, "tunnels/") && strings.HasSuffix(name, "/state.json") {
			var state tunnel.State
			if json.Unmarshal(data, &state) != nil {
				return nil, backup.ErrInvalid
			}
			advanced := state.OriginRequest != nil
			if state.Ingress != nil {
				advanced = advanced || state.Ingress.Fallback.OriginRequest != nil
				for _, rule := range state.Ingress.Rules {
					advanced = advanced || rule.OriginRequest != nil
				}
			}
			if advanced && cfg.SchemaVersion < 54 {
				return nil, backup.ErrInvalid
			}
			if (state.ConfigSource == "cloudflare" || tunnel.RequiresMaintenanceSchema(tunnel.Routing{ConfigMode: state.ConfigMode, Ingress: state.Ingress, OriginRequest: state.OriginRequest})) && cfg.SchemaVersion < 55 {
				return nil, backup.ErrInvalid
			}
		}
		if apps.IsQueueOperationPath(name) {
			file, err := apps.ParseQueueOperationFile(name, data)
			if err != nil || cfg.SchemaVersion < 39 || file.Schema >= 2 && cfg.SchemaVersion < 40 || file.AccountID != profileIdentities[file.ProfileID] {
				return nil, backup.ErrInvalid
			}
		}
		if apps.IsResourceCreatePath(name) {
			file, err := apps.ParseResourceCreateFile(name, data)
			if err != nil || cfg.SchemaVersion < 25 || file.Schema >= 2 && cfg.SchemaVersion < 28 || file.Schema >= 3 && cfg.SchemaVersion < 29 || file.Schema >= 4 && cfg.SchemaVersion < 30 || file.Schema >= 5 && cfg.SchemaVersion < 31 || file.AccountID != profileIdentities[file.ProfileID] {
				return nil, backup.ErrInvalid
			}
		}
		if apps.IsRecordPath(name) {
			record, err := apps.ParseRecord(name, data)
			if record.ConfigurationRestore != nil || record.Provider == "workers" && record.Schema >= 29 && cfg.SchemaVersion < 53 {
				return nil, backup.ErrInvalid
			}
			if (record.BuildSource != nil || record.Provider == "workers" && record.Schema >= 11 || record.Provider == "pages" && record.Schema >= 17) && cfg.SchemaVersion < 26 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 12 && cfg.SchemaVersion < 27 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 13 && cfg.SchemaVersion < 32 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 14 && cfg.SchemaVersion < 33 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 15 && cfg.SchemaVersion < 34 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 16 && cfg.SchemaVersion < 35 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 17 && cfg.SchemaVersion < 36 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 18 && cfg.SchemaVersion < 37 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 19 && cfg.SchemaVersion < 38 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 20 && cfg.SchemaVersion < 41 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 21 && cfg.SchemaVersion < 43 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "pages" && record.Schema >= 18 && cfg.SchemaVersion < 42 {
				return nil, backup.ErrInvalid
			}
			if (record.Provider == "workers" && record.Schema >= 22 || record.Provider == "pages" && record.Schema >= 19) && cfg.SchemaVersion < 44 {
				return nil, backup.ErrInvalid
			}
			if (record.Provider == "workers" && record.Schema >= 23 || record.Provider == "pages" && record.Schema >= 20) && cfg.SchemaVersion < 45 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 24 && cfg.SchemaVersion < 46 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 25 && cfg.SchemaVersion < 47 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 28 && cfg.SchemaVersion < 51 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 8 && cfg.SchemaVersion < 21 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "pages" && record.Schema >= 16 && cfg.SchemaVersion < 22 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 9 && cfg.SchemaVersion < 23 {
				return nil, backup.ErrInvalid
			}
			if record.Provider == "workers" && record.Schema >= 10 && cfg.SchemaVersion < 24 {
				return nil, backup.ErrInvalid
			}
			if err != nil || cfg.SchemaVersion < 4 || record.Schema >= 2 && cfg.SchemaVersion < 5 || record.Schema >= 3 && cfg.SchemaVersion < 6 || record.Schema >= 4 && cfg.SchemaVersion < 7 || record.Schema >= 5 && cfg.SchemaVersion < 8 || record.Schema >= 6 && cfg.SchemaVersion < 9 || record.Schema >= 7 && cfg.SchemaVersion < 10 || record.Provider == "pages" && cfg.SchemaVersion < 12 || record.Schema >= 9 && cfg.SchemaVersion < 13 || record.Schema >= 10 && cfg.SchemaVersion < 14 || record.Schema >= 11 && cfg.SchemaVersion < 15 || record.Schema >= 12 && cfg.SchemaVersion < 16 || record.Schema >= 13 && cfg.SchemaVersion < 17 || record.Schema >= 14 && cfg.SchemaVersion < 18 || record.Schema >= 15 && cfg.SchemaVersion < 19 || record.AccountID != profileIdentities[record.ProfileID] {
				return nil, backup.ErrInvalid
			}
		}
		if name == cloudflareapi.GlobalTokenPath || name == "cloudflare/app-token.json" || name == "cloudflare/workers-token.json" || name == "cloudflare/pages-token.json" || strings.HasPrefix(name, "cloudflare/accounts/") && (strings.HasSuffix(name, "/app-token.json") || strings.HasSuffix(name, "/workers-token.json") || strings.HasSuffix(name, "/pages-token.json")) {
			credential, err := cloudflareapi.ParseToken(data)
			if err != nil || cfg.SchemaVersion < 3 || credential.Schema == 2 && cfg.SchemaVersion < 20 {
				return nil, backup.ErrInvalid
			}
			identity := legacyIdentity
			if strings.HasPrefix(name, "cloudflare/accounts/") {
				identity = profileIdentities[filepath.Base(filepath.Dir(name))]
			}
			if name != cloudflareapi.GlobalTokenPath && credential.AccountID != identity {
				return nil, backup.ErrInvalid
			}
		}
		if name == "cloudflare/dns-write-intents.json" {
			if err := cloudflared.ValidateDNSWriteIntentFileForAccount(data, legacyIdentity); err != nil {
				return nil, backup.ErrInvalid
			}
		} else if strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/dns-write-intents.json") {
			id := strings.TrimSuffix(strings.TrimPrefix(name, "cloudflare/accounts/"), "/dns-write-intents.json")
			if err := cloudflared.ValidateDNSWriteIntentFileForAccount(data, profileIdentities[id]); err != nil {
				return nil, backup.ErrInvalid
			}
		}
	}
	return normalized, nil
}

func (a *App) RestoreBackup(ctx context.Context, data []byte) error {
	if err := backup.CheckPending(a.Store); err != nil {
		return err
	}
	files, err := a.ValidateBackup(data)
	if err != nil {
		return err
	}
	err = a.Tunnels.WithConfigurationRestore(ctx, func() error {
		if err := a.Apps.HasPendingResourceCreates(); err != nil {
			return err
		}
		if err := a.Accounts.HasAnyPendingDNSWrites(); err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		old, err := backup.Collect(a.Store)
		if err != nil {
			return err
		}
		var cfg config.Config
		if json.Unmarshal(files["config.json"], &cfg) != nil {
			return backup.ErrInvalid
		}
		cfg.Server = a.config.Server
		cfg.Cloudflared.BinaryMode, cfg.Cloudflared.ExternalPath = a.config.Cloudflared.BinaryMode, a.config.Cloudflared.ExternalPath
		cfg.Runtime.Mode, cfg.Runtime.SystemdScope = a.config.Runtime.Mode, a.config.Runtime.SystemdScope
		cfg.Revision = a.config.Revision + 1
		cfg.SchemaVersion = max(cfg.SchemaVersion, a.config.SchemaVersion)
		files["config.json"], err = json.Marshal(cfg)
		if err != nil {
			return err
		}
		remove := []string{"cloudflare/dns/zones.json", "cloudflare/dns/records.json", "cloudflare/dns/scan.json", "cloudflare/dns/global-token-state.json"}
		for _, account := range a.Accounts.All() {
			remove = append(remove,
				filepath.Join(account.Account.Root, "dns", "zones.json"),
				filepath.Join(account.Account.Root, "dns", "records.json"),
				filepath.Join(account.Account.Root, "dns", "scan.json"),
				filepath.Join(account.Account.Root, "dns", "global-token-state.json"),
			)
		}
		if cert := files["cloudflare/cert.pem"]; cert != nil && !bytes.Equal(cert, old["cloudflare/cert.pem"]) {
			remove = append(remove, "cloudflare/remote.json", "cloudflare/dns.json")
		}
		for name := range old {
			if apps.IsRecordPath(name) || apps.IsResourceCreatePath(name) || apps.IsQueueOperationPath(name) {
				remove = append(remove, name)
			}
			if files["cloudflare/accounts/registry.json"] != nil && strings.HasPrefix(name, "cloudflare/accounts/") && files[name] == nil {
				remove = append(remove, name)
			}
			if strings.HasPrefix(name, "cloudflare/accounts/") && strings.HasSuffix(name, "/cert.pem") && files[name] != nil && !bytes.Equal(files[name], old[name]) {
				root := strings.TrimSuffix(name, "cert.pem")
				remove = append(remove, root+"remote.json")
			}
			if strings.HasPrefix(name, "tunnels/") {
				remove = append(remove, name)
			}
			if strings.HasPrefix(name, "tunnels/") && strings.HasSuffix(name, "/state.json") {
				root := strings.TrimSuffix(name, "state.json")
				remove = append(remove, root+"config.yml", root+"runtime.yml")
			}
		}
		if err := backup.Replace(a.Store, files, remove); err != nil {
			return err
		}
		a.config = cfg
		a.Updater.SetChannel(cfg.Update.Channel)
		a.Cloudflared.Invalidate()
		if err := a.Accounts.Reload(); err != nil {
			return err
		}
		return a.Cloudflare.ReloadSnapshot()
	})
	if err == nil {
		a.Apps.Invalidate()
	}
	return err
}
