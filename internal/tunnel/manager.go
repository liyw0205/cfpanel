package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

var (
	ErrInvalidInput = errors.New("invalid tunnel input")
	ErrNotManaged   = errors.New("tunnel has no locally managed configuration")
	ErrNotReady     = errors.New("tunnel configuration or credentials are not ready")
)

type Manager struct {
	store                    *store.Store
	account                  *cloudflared.Account
	accounts                 *cloudflared.AccountRegistry
	binary                   *cloudflared.Manager
	runtime                  *Runtime
	systemd                  *systemdDriver
	config                   func() config.Config
	mu                       sync.Mutex
	uploadMu                 sync.Mutex
	locks                    map[string]*sync.Mutex
	maintenance              sync.RWMutex
	drainInterval            time.Duration
	schemaUpgrade            func() error
	originSchemaUpgrade      func() error
	maintenanceSchemaUpgrade func() error
	monitor                  *monitoring
}

func New(s *store.Store, account *cloudflared.Account, binary *cloudflared.Manager, cfg func() config.Config) (*Manager, error) {
	r, err := NewRuntime(s)
	if err != nil {
		return nil, err
	}
	return &Manager{store: s, account: account, binary: binary, runtime: r, systemd: newSystemdDriver(s, cfg), config: cfg, locks: map[string]*sync.Mutex{}, drainInterval: 2 * time.Second, monitor: newMonitoring(s)}, nil
}

func (m *Manager) SetAccountRegistry(registry *cloudflared.AccountRegistry) { m.accounts = registry }

func (m *Manager) accountFor(id string) *cloudflared.Account {
	if m.accounts != nil {
		if account := m.accounts.Account(id); account != nil {
			profile, ok := m.accounts.Profile(id)
			status := account.Status()
			if !ok || profile.AccountID != "" && status.CertificatePresent && !strings.EqualFold(profile.AccountID, status.AccountID) {
				return nil
			}
			return account
		}
		return nil
	}
	if id == "" || id == cloudflared.LegacyAccountID {
		return m.account
	}
	return nil
}

func stateAccountID(state State) string {
	if state.AccountID == "" {
		return cloudflared.LegacyAccountID
	}
	return state.AccountID
}
func (m *Manager) tunnelLock(id string) func() {
	m.maintenance.RLock()
	m.mu.Lock()
	lock := m.locks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		m.locks[id] = lock
	}
	m.mu.Unlock()
	lock.Lock()
	return func() { lock.Unlock(); m.maintenance.RUnlock() }
}
func validProtocol(v string) bool { return v == "auto" || v == "quic" || v == "http2" }
func ValidProtocol(v string) bool { return validProtocol(v) }
func validDomain(domain string) bool {
	if len(domain) > 253 || strings.HasSuffix(domain, ".") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) > 63 || !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validDNSHostname(domain string) bool {
	if strings.HasPrefix(domain, "*.") {
		domain = strings.TrimPrefix(domain, "*.")
	}
	return validDomain(domain)
}

func ValidDNSHostname(domain string) bool { return validDNSHostname(domain) }
func ValidDomain(domain string) bool      { return validDomain(domain) }
func ValidateInput(in Input) error {
	if in.ConfigSource != "" && in.ConfigSource != "local" && in.ConfigSource != "cloudflare" {
		return ErrInvalidInput
	}
	if !namePattern.MatchString(in.Name) || cloudflared.ValidUUID(strings.ToLower(in.Name)) {
		return errors.New("invalid tunnel name")
	}
	if in.AccountID != "" && in.AccountID != cloudflared.LegacyAccountID && !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(in.AccountID) {
		return ErrInvalidInput
	}
	mode := routingMode(in.ConfigMode)
	if mode != RoutingSimple && mode != RoutingIngress {
		return ErrInvalidInput
	}
	if mode == RoutingSimple {
		if !config.ValidOrigin(in.OriginURL) || in.Ingress != nil {
			return ErrInvalidInput
		}
	} else if in.OriginURL != "" || in.Ingress == nil {
		return ErrInvalidInput
	}
	if _, err := normalizeRouting(Routing{ConfigMode: mode, OriginURL: in.OriginURL, Ingress: in.Ingress, OriginRequest: in.OriginRequest}); err != nil {
		return err
	}
	if in.ConfigSource == "cloudflare" {
		if _, err := creationRouting(in); err != nil {
			return err
		}
	}
	if !validProtocol(in.Protocol) {
		return errors.New("invalid tunnel protocol")
	}
	if in.Domain != "" && !validDomain(in.Domain) {
		return errors.New("invalid DNS hostname")
	}
	if in.OverwriteDNS && in.Domain == "" {
		return errors.New("DNS overwrite requires a hostname")
	}
	if in.OverwriteDNS && !in.ConfirmOverwriteDNS {
		return errors.New("DNS overwrite requires separate confirmation")
	}
	return nil
}
func (m *Manager) configYAML(id, origin, protocol string) []byte {
	cred := m.store.Path(filepath.Join("tunnels", id, "credentials.json"))
	// JSON is a YAML subset accepted by cloudflared, with no string interpolation.
	b, _ := json.MarshalIndent(struct {
		Tunnel      string `json:"tunnel"`
		Credentials string `json:"credentials-file"`
		URL         string `json:"url"`
		Protocol    string `json:"protocol"`
	}{id, cred, origin, protocol}, "", "  ")
	return append(b, '\n')
}

func (m *Manager) SetIngressSchemaUpgrade(upgrade func() error) { m.schemaUpgrade = upgrade }
func (m *Manager) SetOriginSchemaUpgrade(upgrade func() error)  { m.originSchemaUpgrade = upgrade }

func (m *Manager) HasIngressRouting() bool {
	entries, err := os.ReadDir(m.store.Path("tunnels"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		return true
	}
	for _, entry := range entries {
		if !entry.IsDir() || !cloudflared.ValidUUID(entry.Name()) {
			continue
		}
		state, err := readState(m.store, entry.Name())
		if err != nil || state.ConfigMode != "" && state.ConfigMode != RoutingSimple && state.ConfigMode != RoutingIngress && state.ConfigMode != RoutingRemote {
			return true
		}
		if state.ConfigMode == RoutingIngress {
			return true
		}
	}
	return false
}

func (m *Manager) validateIngress(ctx context.Context, id, protocol string, routing Routing, sample string) (*cloudflared.IngressMatch, error) {
	if err := ensureServicePlatform(routing); err != nil {
		return nil, err
	}
	dir := filepath.Join("tmp", "ingress-validate-"+store.Secret()[:24])
	if _, err := m.store.Mkdir(dir); err != nil {
		return nil, err
	}
	defer func() { _ = m.store.RemoveTree(dir) }()
	credentials := m.store.Path(filepath.Join(dir, "credentials.json"))
	configData, err := routingYAML(id, credentials, protocol, routing)
	if err != nil {
		return nil, err
	}
	if err := prepareCAAt(m.store, credentials, routing); err != nil {
		return nil, err
	}
	configPath := m.store.Path(filepath.Join(dir, "config.yml"))
	if err := m.store.Write(filepath.Join(dir, "config.yml"), configData); err != nil {
		return nil, err
	}
	home, err := m.store.Mkdir(filepath.Join(dir, "home"))
	if err != nil {
		return nil, err
	}
	return m.binary.ValidateIngress(ctx, configPath, home, sample)
}

func (m *Manager) ValidateIngress(ctx context.Context, id string, revision int64, protocol string, routing Routing, sample string) (map[string]any, error) {
	if protocol == "" {
		protocol = "auto"
	}
	if !validProtocol(protocol) {
		return nil, ErrInvalidInput
	}
	if id != "" {
		item, err := m.Get(id)
		if err != nil {
			return nil, err
		}
		if revision < 1 || item.Revision != revision {
			return nil, config.ErrRevision
		}
	}
	if routingMode(routing.ConfigMode) != RoutingIngress {
		return nil, ErrInvalidInput
	}
	routing, err := normalizeRouting(routing)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = "00000000-0000-4000-8000-000000000001"
	}
	match, err := m.validateIngress(ctx, id, protocol, routing, sample)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"valid": true}
	result["routing"] = routing
	if match != nil {
		matched := map[string]any{"ruleIndex": match.RuleIndex}
		if match.RuleIndex < len(routing.Ingress.Rules) {
			rule := routing.Ingress.Rules[match.RuleIndex]
			matched["ruleId"], matched["service"] = rule.ID, rule.Service
		} else {
			matched["fallback"], matched["service"] = true, routing.Ingress.Fallback.Service
		}
		result["match"] = matched
	}
	return result, nil
}

func (m *Manager) PreviewIngressImport(ctx context.Context, id string, revision int64, data []byte) (map[string]any, error) {
	if id != "" {
		item, err := m.Get(id)
		if err != nil {
			return nil, err
		}
		if revision < 1 || item.Revision != revision {
			return nil, config.ErrRevision
		}
	}
	configID := id
	if configID == "" {
		configID = "00000000-0000-4000-8000-000000000001"
	}
	parsed, err := importIngressYAML(data, configID)
	if err != nil {
		return nil, err
	}
	if parsed.ConfigMode == RoutingIngress {
		if _, err := m.validateIngress(ctx, configID, parsed.Protocol, parsed.Routing, ""); err != nil {
			return nil, err
		}
	}
	return map[string]any{"valid": true, "routing": parsed.Routing, "protocol": parsed.Protocol, "credentialsReplaced": parsed.CredentialsReplaced}, nil
}
func credentialMatches(data []byte, id string) bool {
	_, err := cloudflared.ParseTunnelCredentials(data, id)
	return err == nil
}

func (m *Manager) localConfigState(st State) string {
	routing, err := stateRouting(st)
	if err != nil || !validProtocol(st.Protocol) {
		return "invalid"
	}
	b, err := m.store.Read(filepath.Join("tunnels", st.ID, "config.yml"), 64<<10)
	if err != nil {
		return "missing"
	}
	want, err := m.configYAMLFor(st.ID, st.Protocol, routing)
	if err != nil || string(b) != string(want) {
		return "invalid"
	}
	data, err := m.store.Read(filepath.Join("tunnels", st.ID, "credentials.json"), cloudflared.CredentialLimit)
	if err != nil || !m.credentialsMatchAccount(st.AccountID, st.ID, data) {
		return "missing_credentials"
	}
	return "valid"
}

func (m *Manager) credentialsMatchAccount(accountID, tunnelID string, data []byte) bool {
	if accountID == "" {
		accountID = cloudflared.LegacyAccountID
	}
	credentials, err := cloudflared.ParseTunnelCredentials(data, tunnelID)
	if err != nil {
		return false
	}
	if m.accounts != nil {
		profile, ok := m.accounts.Profile(accountID)
		if !ok {
			return false
		}
		if profile.AccountID == "" {
			return accountID == cloudflared.LegacyAccountID
		}
		return strings.EqualFold(profile.AccountID, credentials.AccountTag)
	}
	account := m.accountFor(accountID)
	identity := ""
	if account != nil {
		identity = account.Status().AccountID
	}
	return identity == "" || strings.EqualFold(identity, credentials.AccountTag)
}

func stateRouting(st State) (Routing, error) {
	if st.ConfigSource == "cloudflare" {
		return normalizeRouting(Routing{ConfigMode: RoutingRemote})
	}
	routing := Routing{ConfigMode: routingMode(st.ConfigMode), OriginURL: st.OriginURL, Ingress: st.Ingress, OriginRequest: st.OriginRequest}
	return normalizeRouting(routing)
}

func (m *Manager) configYAMLFor(id, protocol string, routing Routing) ([]byte, error) {
	return routingYAML(id, m.store.Path(filepath.Join("tunnels", id, "credentials.json")), protocol, routing)
}

func (m *Manager) stateFor(remote cloudflared.RemoteTunnel, st State) View {
	if st.ID == "" {
		st = State{ID: remote.ID, AccountID: remote.AccountID, Name: remote.Name, Revision: 1, Ownership: "remote_only", ConfigState: "missing_credentials", RuntimeMode: "none", AutoStart: false}
	} else {
		st.AccountID = stateAccountID(st)
	}
	if remote.ID != "" {
		if st.Ownership != "managed" {
			st.ConfigSource = remote.ConfigSource
		}
		st.Name = remote.Name
		st.RemoteState = remote.RemoteState
		st.Connections = remote.Connections
		if st.CreatedAt.IsZero() {
			st.CreatedAt = remote.CreatedAt
		}
	}
	state, lastErr := m.runtime.State(st.ID)
	if st.Ownership == "managed" && st.RuntimeMode == "systemd" {
		info, err := m.systemd.Inspect(context.Background(), st.ID)
		if err != nil {
			state, lastErr = "unknown", err.Error()
		} else {
			state, lastErr, st.AutoStart = info.State, "", info.Enabled
		}
	}
	st.RuntimeState = state
	if st.ConfigMode == RoutingIngress && st.Ingress != nil {
		st.IngressRuleCount = len(st.Ingress.Rules)
		for _, rule := range st.Ingress.Rules {
			if rule.Hostname != "" && !slices.Contains(st.IngressHosts, rule.Hostname) {
				st.IngressHosts = append(st.IngressHosts, rule.Hostname)
			}
		}
		slices.Sort(st.IngressHosts)
	}
	if lastErr != "" {
		st.LastError = lastErr
	}
	if data, err := m.store.Read(filepath.Join("tunnels", st.ID, "credentials.json"), cloudflared.CredentialLimit); err == nil {
		st.CredentialsPresent = m.credentialsMatchAccount(st.AccountID, st.ID, data)
		if !st.CredentialsPresent {
			st.ConfigState = "invalid_credentials"
		}
	} else {
		st.CredentialsPresent = false
		if st.Ownership == "managed" {
			st.ConfigState = "missing_credentials"
		}
	}
	if st.Ownership == "managed" {
		st.ConfigState = m.localConfigState(st)
	}
	return View{State: st, RemoteCreatedAt: remote.CreatedAt}
}

func (m *Manager) HasManagedTunnels() bool {
	root, err := m.store.Mkdir("tunnels")
	if err != nil {
		return true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return true
		}
		if !entry.IsDir() || !cloudflared.ValidUUID(entry.Name()) {
			continue
		}
		state, err := readState(m.store, entry.Name())
		if err != nil || state.Ownership == "managed" {
			return true
		}
	}
	return false
}

func (m *Manager) List() []View {
	byID := map[string]cloudflared.RemoteTunnel{}
	conflicted := map[string]bool{}
	accounts := []cloudflared.AccountContext{{ID: cloudflared.LegacyAccountID, Account: m.account}}
	if m.accounts != nil {
		accounts = m.accounts.All()
	}
	for _, entry := range accounts {
		if entry.Account == nil {
			continue
		}
		for _, item := range entry.Account.Snapshot().Items {
			item.AccountID = entry.ID
			if conflicted[item.ID] {
				continue
			}
			if previous, exists := byID[item.ID]; exists && previous.AccountID != entry.ID {
				delete(byID, item.ID)
				conflicted[item.ID] = true
				continue
			}
			byID[item.ID] = item
		}
	}
	entries, _ := os.ReadDir(m.store.Path("tunnels"))
	for _, entry := range entries {
		if !entry.IsDir() || !cloudflared.ValidUUID(entry.Name()) {
			continue
		}
		state, err := readState(m.store, entry.Name())
		if err != nil {
			continue
		}
		accountID := stateAccountID(state)
		if remote, ok := byID[state.ID]; !ok || remote.AccountID != accountID {
			byID[state.ID] = cloudflared.RemoteTunnel{ID: state.ID, AccountID: accountID, Name: state.Name, RemoteState: "unknown"}
		}
	}
	items := make([]View, 0, len(byID))
	for _, remote := range byID {
		state, _ := readState(m.store, remote.ID)
		view := m.stateFor(remote, state)
		view.DNSRoutes = slices.Clone(view.DNSRoutes)
		account := m.accountFor(view.AccountID)
		if account != nil {
			dns, _ := account.DNSRoutes()
			for _, domain := range dns[remote.ID] {
				if !slices.Contains(view.DNSRoutes, domain) {
					view.DNSRoutes = append(view.DNSRoutes, domain)
				}
			}
		}
		for _, binding := range view.DNSBindings {
			if !slices.ContainsFunc(view.DNSRoutes, func(domain string) bool { return strings.EqualFold(domain, binding.Name) }) {
				view.DNSRoutes = append(view.DNSRoutes, binding.Name)
			}
		}
		items = append(items, view)
	}
	sortViews(items)
	return items
}

func (m *Manager) HasPersistentAccountBinding(accountID string) (bool, error) {
	entries, err := os.ReadDir(m.store.Path("tunnels"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !cloudflared.ValidUUID(entry.Name()) {
			continue
		}
		state, err := readState(m.store, entry.Name())
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return true, err
		}
		if stateAccountID(state) == accountID {
			return true, nil
		}
	}
	return false, nil
}
func (m *Manager) Get(id string) (View, error) {
	if !cloudflared.ValidUUID(id) {
		return View{}, errors.New("invalid tunnel UUID")
	}
	for _, item := range m.List() {
		if item.ID == id {
			return item, nil
		}
	}
	return View{}, os.ErrNotExist
}
func (m *Manager) Create(ctx context.Context, run *tasks.Run, in Input) (map[string]any, error) {
	if err := ValidateInput(in); err != nil {
		return nil, err
	}
	if in.AccountID == "" {
		in.AccountID = cloudflared.LegacyAccountID
	}
	account := m.accountFor(in.AccountID)
	if account == nil {
		return nil, os.ErrNotExist
	}
	unlock := m.tunnelLock("create:" + strings.ToLower(in.Name))
	defer unlock()
	if !m.binary.Status(ctx).Usable {
		return nil, cloudflared.ErrUnavailable
	}
	routing := Routing{ConfigMode: routingMode(in.ConfigMode), OriginURL: in.OriginURL, Ingress: in.Ingress, OriginRequest: in.OriginRequest}
	routing, err := normalizeRouting(routing)
	if err != nil {
		return nil, err
	}
	in.OriginURL, in.Ingress, in.OriginRequest = routing.OriginURL, routing.Ingress, routing.OriginRequest
	if (in.ConfigSource == "cloudflare" || requiresMaintenanceSchema(routing)) && m.maintenanceSchemaUpgrade != nil {
		if err := m.maintenanceSchemaUpgrade(); err != nil {
			return nil, err
		}
	}
	if hasOriginSettings(routing) && m.originSchemaUpgrade != nil {
		if err := m.originSchemaUpgrade(); err != nil {
			return nil, err
		}
	}
	if routing.ConfigMode == RoutingIngress {
		if err := run.Phase("validating_ingress", true); err != nil {
			return nil, err
		}
		if _, err := m.validateIngress(ctx, "00000000-0000-4000-8000-000000000001", in.Protocol, routing, ""); err != nil {
			return nil, err
		}
		if m.schemaUpgrade != nil {
			if err := m.schemaUpgrade(); err != nil {
				return nil, err
			}
		}
	}
	if err := run.Phase("checking_remote_name", true); err != nil {
		return nil, err
	}
	snapshot, err := account.Refresh(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range snapshot.Items {
		if strings.EqualFold(item.Name, in.Name) {
			return nil, errors.New("a tunnel with this remote name already exists")
		}
	}
	for _, item := range m.List() {
		if item.Ownership == "managed" && strings.EqualFold(item.Name, in.Name) {
			return nil, errors.New("a locally managed tunnel already uses this name")
		}
	}
	if err := m.ensureCreateStageCapacity(); err != nil {
		return nil, err
	}
	pendingDir := m.createStage(run.ID())
	if _, err := m.store.Mkdir(pendingDir); err != nil {
		return nil, err
	}
	intent := m.newCreateIntent(run, in)
	if err := m.writeCreateIntent(pendingDir, intent); err != nil {
		_ = m.store.RemoveTree(pendingDir)
		return nil, err
	}
	credPath := m.store.Path(filepath.Join(pendingDir, ".cloudflared", "credentials.json"))
	if err := m.setCreatePhase(pendingDir, &intent, "creating_remote", ""); err != nil {
		return nil, err
	}
	if err := run.Phase("creating_remote_tunnel", false); err != nil {
		return nil, err
	}
	var remote cloudflared.RemoteTunnel
	var credentials []byte
	var createErr error
	if in.ConfigSource == "cloudflare" {
		remote, credentials, createErr = account.CreateCloudRemote(ctx, in.Name)
		if createErr == nil {
			createErr = m.store.Write(filepath.Join(pendingDir, ".cloudflared", "credentials.json"), credentials)
		}
	} else {
		remote, credentials, createErr = account.CreateRemote(ctx, in.Name, credPath)
	}
	result := map[string]any{"id": remote.ID, "name": in.Name, "tunnelCreated": createErr == nil, "configReady": false, "dnsConfigured": false, "started": false, "autoStart": in.AutoStart, "stagingTaskId": run.ID()}
	partial := func(cause error) (map[string]any, error) { return result, tasks.Partial(cause, result) }
	var phaseErr error
	if remote.ID != "" {
		phaseErr = m.setCreatePhase(pendingDir, &intent, "creating_remote", remote.ID)
	}
	if createErr != nil {
		result["creationUncertain"] = true
		if remote.ID != "" {
			result["remoteObserved"] = remote.RemoteState != "unknown"
		}
		if phaseErr != nil {
			result["recoveryRequired"] = true
			createErr = errors.Join(createErr, fmt.Errorf("persist observed remote tunnel identity: %w", phaseErr))
		}
		return partial(createErr)
	}
	if phaseErr != nil {
		return partial(phaseErr)
	}
	if err := m.setCreatePhase(pendingDir, &intent, "remote_created", remote.ID); err != nil {
		return partial(err)
	}
	if err := m.setCreatePhase(pendingDir, &intent, "saving_local_configuration", remote.ID); err != nil {
		return partial(err)
	}
	if err := run.Phase("saving_local_configuration", false); err != nil {
		return partial(err)
	}
	base := filepath.Join("tunnels", remote.ID)
	if _, err := m.store.Mkdir(base); err != nil {
		return partial(err)
	}
	if in.ConfigSource == "cloudflare" {
		routing = Routing{ConfigMode: RoutingRemote}
	}
	state := State{ID: remote.ID, AccountID: in.AccountID, Name: remote.Name, OriginURL: routing.OriginURL, ConfigMode: routing.ConfigMode, Ingress: routing.Ingress, OriginRequest: routing.OriginRequest, Protocol: in.Protocol, Revision: 1, Ownership: "managed", ConfigState: "missing_credentials", RuntimeMode: m.config().Runtime.Mode, RuntimeState: "stopped", AutoStart: in.AutoStart, RemoteState: remote.RemoteState, Connections: remote.Connections, CreatedAt: remote.CreatedAt, UpdatedAt: time.Now().UTC()}
	if in.ConfigSource == "cloudflare" {
		state.ConfigSource = "cloudflare"
	}
	if err := writeState(m.store, state); err != nil {
		return partial(err)
	}
	if err := m.store.Write(filepath.Join(base, "credentials.json"), credentials); err != nil {
		return partial(err)
	}
	configData, err := m.configYAMLFor(remote.ID, in.Protocol, routing)
	if err != nil {
		return partial(err)
	}
	if err := m.store.Write(filepath.Join(base, "config.yml"), configData); err != nil {
		return partial(err)
	}
	state.ConfigState, state.CredentialsPresent = "valid", true
	if err := writeState(m.store, state); err != nil {
		return partial(err)
	}
	result["configReady"] = true
	if err := m.setCreatePhase(pendingDir, &intent, "config_ready", remote.ID); err != nil {
		return partial(err)
	}
	if in.ConfigSource == "cloudflare" {
		if err := m.configureCreatedRemote(ctx, run, pendingDir, &intent, remote.ID); err != nil {
			result["recoveryRequired"] = true
			return partial(err)
		}
		result["remoteConfigured"] = true
	}
	if in.AutoStart && state.RuntimeMode == "systemd" {
		if err := run.Phase("enabling_auto_start", false); err != nil {
			return partial(err)
		}
		runtimeConfig, home, err := m.prepareSystemdRuntime(remote.ID)
		if err == nil {
			err = m.systemd.SetEnabled(ctx, remote.ID, m.binary.Binary(), runtimeConfig, home, true)
		}
		if err != nil {
			state.AutoStart = false
			if saveErr := writeState(m.store, state); saveErr != nil {
				err = errors.Join(err, fmt.Errorf("save disabled auto-start state: %w", saveErr))
			}
			result["autoStart"] = false
			return partial(fmt.Errorf("tunnel created but systemd auto-start could not be enabled: %w", err))
		}
	}
	if in.Domain != "" {
		if err := m.setCreatePhase(pendingDir, &intent, "configuring_dns", remote.ID); err != nil {
			return partial(err)
		}
		if err := run.Phase("configuring_dns", false); err != nil {
			return partial(err)
		}
		if err := account.RouteDNS(ctx, remote.ID, in.Domain, in.OverwriteDNS); err != nil {
			return partial(fmt.Errorf("tunnel created but DNS configuration failed: %w", err))
		}
		result["dnsConfigured"] = true
		state.DNSRoutes = []string{in.Domain}
		state.Revision++
		if err := writeState(m.store, state); err != nil {
			return partial(err)
		}
		result["dnsConfigured"] = true
		if err := m.setCreatePhase(pendingDir, &intent, "dns_configured", remote.ID); err != nil {
			return partial(err)
		}
	}
	if in.StartAfterCreate {
		if err := m.setCreatePhase(pendingDir, &intent, "starting_tunnel", remote.ID); err != nil {
			return partial(err)
		}
		if err := run.Phase("starting_tunnel", false); err != nil {
			return partial(err)
		}
		if err := m.start(ctx, remote.ID); err != nil {
			result["started"] = m.runtimeState(remote.ID) == "running"
			return partial(fmt.Errorf("tunnel created but local start failed: %w", err))
		}
		result["started"] = true
	}
	if err := m.setCreatePhase(pendingDir, &intent, "completed", remote.ID); err != nil {
		return partial(err)
	}
	m.reportCreateStageCleanup(run, pendingDir)
	delete(result, "stagingTaskId")
	_, _ = account.Refresh(context.WithoutCancel(ctx))
	return result, nil
}
func (m *Manager) start(ctx context.Context, id string) error {
	state, err := readState(m.store, id)
	if err != nil {
		return err
	}
	if state.Ownership != "managed" {
		return ErrNotManaged
	}
	if m.localConfigState(state) != "valid" {
		return ErrNotReady
	}
	routing, err := stateRouting(state)
	if err != nil {
		return err
	}
	if err := ensureServicePlatform(routing); err != nil {
		return err
	}
	if state.RuntimeMode != m.config().Runtime.Mode {
		return errors.New("tunnel runtime mode differs from the current configuration; runtime switching is not automatic")
	}
	status := m.binary.Status(ctx)
	if !status.Usable {
		return cloudflared.ErrUnavailable
	}
	if state.RuntimeMode == "systemd" {
		runtimeConfig, home, err := m.prepareSystemdRuntime(id)
		if err != nil {
			return err
		}
		if err := m.systemd.Start(ctx, id, m.binary.Binary(), runtimeConfig, home); err != nil {
			return err
		}
	} else {
		if m.runtimeState(id) == "running" {
			return nil
		}
		if err := m.runtime.Start(ctx, id, m.binary.Binary()); err != nil {
			return err
		}
	}
	state.RuntimeState = m.runtimeState(id)
	state.RestartRequired = false
	state.LastError = ""
	return writeState(m.store, state)
}

func (m *Manager) prepareSystemdRuntime(id string) (string, string, error) {
	state, err := readState(m.store, id)
	if err != nil {
		return "", "", err
	}
	routing, err := stateRouting(state)
	if err != nil {
		return "", "", err
	}
	if err := prepareCA(m.store, id, routing); err != nil {
		return "", "", err
	}
	data, err := m.store.Read(filepath.Join("tunnels", id, "config.yml"), 64<<10)
	if err != nil {
		return "", "", err
	}
	data, err = prepareRuntimeMetrics(m.store, id, data, m.runtimeState(id) == "running")
	if err != nil {
		return "", "", err
	}
	if err := m.store.Write(filepath.Join("tunnels", id, "runtime.yml"), data); err != nil {
		return "", "", err
	}
	home, err := m.store.Mkdir("cloudflare/home")
	if err != nil {
		return "", "", err
	}
	return m.store.Path(filepath.Join("tunnels", id, "runtime.yml")), home, nil
}

func credentialMatchesFile(s *store.Store, id string) bool {
	data, err := s.Read(filepath.Join("tunnels", id, "credentials.json"), cloudflared.CredentialLimit)
	return err == nil && credentialMatches(data, id)
}
func (m *Manager) checkRevision(id string, revision int64) (View, error) {
	item, err := m.Get(id)
	if err != nil {
		return View{}, err
	}
	if item.Revision != revision {
		return View{}, config.ErrRevision
	}
	return item, nil
}

func (m *Manager) Start(ctx context.Context, run *tasks.Run, id string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if _, err := m.checkRevision(id, revision); err != nil {
		return nil, err
	}
	if err := run.Phase("starting_tunnel", false); err != nil {
		return nil, err
	}
	if err := m.start(ctx, id); err != nil {
		if m.runtimeState(id) == "running" {
			result := map[string]any{"id": id, "runtimeState": "running", "stateSaved": false}
			return result, tasks.Partial(err, result)
		}
		return nil, err
	}
	return map[string]any{"id": id, "runtimeState": "running", "remoteConnected": "not_verified"}, nil
}
func (m *Manager) Stop(run *tasks.Run, id string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if _, err := m.checkRevision(id, revision); err != nil {
		return nil, err
	}
	if err := run.Phase("stopping_tunnel", false); err != nil {
		return nil, err
	}
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if state.RuntimeMode != m.config().Runtime.Mode {
		return nil, errors.New("tunnel runtime mode differs from the current configuration")
	}
	if state.RuntimeMode == "systemd" {
		if err := m.systemd.Stop(context.Background(), id); err != nil {
			return nil, err
		}
	} else if err := m.runtime.Stop(id); err != nil {
		return nil, err
	}
	state.RuntimeState = "stopped"
	state.LastError = ""
	if err := writeState(m.store, state); err != nil {
		result := map[string]any{"id": id, "runtimeState": "stopped", "stateSaved": false}
		return result, tasks.Partial(err, result)
	}
	return map[string]any{"id": id, "runtimeState": "stopped", "autoStart": state.AutoStart}, nil
}
func (m *Manager) Restart(ctx context.Context, run *tasks.Run, id string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if item.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if m.config().Runtime.Mode != item.RuntimeMode {
		return nil, errors.New("tunnel runtime mode differs from the current configuration")
	}
	if m.localConfigState(item.State) != "valid" {
		return nil, ErrNotReady
	}
	if !m.binary.Status(ctx).Usable {
		return nil, cloudflared.ErrUnavailable
	}
	if err := run.Phase("restarting_tunnel", false); err != nil {
		return nil, err
	}
	if item.RuntimeMode == "systemd" {
		runtimeConfig, home, err := m.prepareSystemdRuntime(id)
		if err != nil {
			return nil, err
		}
		if err := m.systemd.Restart(ctx, id, m.binary.Binary(), runtimeConfig, home); err != nil {
			result := map[string]any{"id": id, "runtimeState": m.runtimeState(id)}
			return result, tasks.Partial(err, result)
		}
		state, err := readState(m.store, id)
		if err != nil {
			return nil, err
		}
		state.RuntimeState, state.RestartRequired, state.LastError = m.runtimeState(id), false, ""
		if err := writeState(m.store, state); err != nil {
			result := map[string]any{"id": id, "runtimeState": m.runtimeState(id), "stateSaved": false}
			return result, tasks.Partial(err, result)
		}
	} else {
		if err := m.runtime.Stop(id); err != nil {
			return nil, err
		}
		if err := m.start(ctx, id); err != nil {
			result := map[string]any{"id": id, "runtimeState": m.runtimeState(id)}
			return result, tasks.Partial(err, result)
		}
	}
	return map[string]any{"id": id, "runtimeState": m.runtimeState(id)}, nil
}
func (m *Manager) SetAutoStart(run *tasks.Run, id string, revision int64, enabled bool) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if _, err := m.checkRevision(id, revision); err != nil {
		return nil, err
	}
	if err := run.Phase("updating_start_policy", false); err != nil {
		return nil, err
	}
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if state.RuntimeMode != m.config().Runtime.Mode {
		return nil, errors.New("tunnel runtime mode differs from the current configuration")
	}
	if enabled && m.localConfigState(state) != "valid" {
		return nil, ErrNotReady
	}
	if state.RuntimeMode == "systemd" {
		if enabled {
			if !m.binary.Status(context.Background()).Usable {
				return nil, cloudflared.ErrUnavailable
			}
			runtimeConfig, home, err := m.prepareSystemdRuntime(id)
			if err != nil {
				return nil, err
			}
			if err := m.systemd.SetEnabled(context.Background(), id, m.binary.Binary(), runtimeConfig, home, true); err != nil {
				return nil, err
			}
		} else if err := m.systemd.SetEnabled(context.Background(), id, "", "", "", false); err != nil {
			return nil, err
		}
	}
	state.AutoStart = enabled
	state.Revision++
	if err := writeState(m.store, state); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "autoStart": enabled, "runtimeState": m.runtimeState(id)}, nil
}
func (m *Manager) runtimeState(id string) string {
	state, err := readState(m.store, id)
	if err == nil && state.Ownership == "managed" && state.RuntimeMode == "systemd" {
		info, err := m.systemd.Inspect(context.Background(), id)
		if err != nil {
			return "unknown"
		}
		return info.State
	}
	stateValue, _ := m.runtime.State(id)
	return stateValue
}

func runtimeIsActive(state string) bool {
	return state == "running" || state == "starting" || state == "stopping" || state == "backoff"
}

func (m *Manager) Patch(ctx context.Context, run *tasks.Run, id string, p Patch) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	return m.patchLocked(ctx, run, id, p)
}

func (m *Manager) patchLocked(ctx context.Context, run *tasks.Run, id string, p Patch) (map[string]any, error) {
	if err := run.Phase("saving_configuration", false); err != nil {
		return nil, err
	}
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != p.Revision {
		return nil, config.ErrRevision
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if state.ConfigSource == "cloudflare" {
		return nil, errors.New("edit remote routing in the Cloudflare configuration tab")
	}
	previous := state
	currentMode := routingMode(state.ConfigMode)
	if state.ConfigMode == RoutingIngress && p.ConfigMode == "" {
		return nil, errors.New("ingress updates require an explicit routing mode")
	}
	targetMode := p.ConfigMode
	if targetMode == "" {
		targetMode = RoutingSimple
	}
	if targetMode != currentMode && !p.ConfirmModeChange {
		return nil, errors.New("changing tunnel routing mode requires explicit confirmation")
	}
	if p.Protocol != "" && !validProtocol(p.Protocol) {
		return nil, errors.New("invalid tunnel protocol")
	}
	if len(p.DisplayName) > 128 || !safeDisplayName(p.DisplayName) {
		return nil, errors.New("invalid display name")
	}
	state.ConfigMode = targetMode
	state.Ingress = p.Ingress
	// Omission preserves advanced settings for older clients; an empty object resets them.
	if p.OriginRequest != nil {
		state.OriginRequest = p.OriginRequest
	}
	if targetMode == RoutingSimple {
		state.Ingress = nil
	}
	if p.OriginURL != "" {
		state.OriginURL = p.OriginURL
	}
	if targetMode == RoutingIngress {
		state.OriginURL = ""
	}
	if p.Protocol != "" {
		state.Protocol = p.Protocol
	}
	state.DisplayName = p.DisplayName
	routing, err := stateRouting(state)
	if err != nil || !validProtocol(state.Protocol) {
		return nil, ErrInvalidInput
	}
	state.ConfigMode, state.OriginURL, state.Ingress = routing.ConfigMode, routing.OriginURL, routing.Ingress
	state.OriginRequest = routing.OriginRequest
	if hasOriginSettings(routing) && m.originSchemaUpgrade != nil {
		if err := m.originSchemaUpgrade(); err != nil {
			return nil, err
		}
	}
	if targetMode == RoutingIngress {
		if err := run.Phase("validating_ingress", true); err != nil {
			return nil, err
		}
		if _, err := m.validateIngress(ctx, id, state.Protocol, routing, ""); err != nil {
			return nil, err
		}
		if m.schemaUpgrade != nil {
			if err := m.schemaUpgrade(); err != nil {
				return nil, err
			}
		}
	}
	state.Revision++
	state.RestartRequired = m.runtime.Active(id) || runtimeIsActive(m.runtimeState(id))
	if err := m.saveConfiguration(previous, state, "configuration", nil); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "revision": state.Revision, "restartRequired": state.RestartRequired}, nil
}
func (m *Manager) Delete(ctx context.Context, run *tasks.Run, id string, revision int64, confirmName string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	account := m.accountFor(item.AccountID)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("checking_tunnel", true); err != nil {
		return nil, err
	}
	state, stateErr := readState(m.store, id)
	if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
		return nil, stateErr
	}
	snapshot, refreshErr := account.Refresh(ctx)
	if refreshErr != nil {
		return nil, refreshErr
	}
	var remote *cloudflared.RemoteTunnel
	for i := range snapshot.Items {
		if snapshot.Items[i].ID == id {
			remote = &snapshot.Items[i]
			break
		}
	}
	name := confirmName
	if remote != nil {
		name = remote.Name
	} else if stateErr == nil {
		name = state.Name
	} else {
		return nil, os.ErrNotExist
	}
	if confirmName != name {
		return nil, errors.New("confirmation name does not match tunnel")
	}
	result := map[string]any{"id": id, "name": name, "remoteDeleted": remote == nil, "remoteAlreadyAbsent": remote == nil, "localCleaned": false, "dnsPreserved": true}
	if stateErr == nil {
		hash, err := deletionStateHash(state)
		if err != nil {
			return nil, err
		}
		result["localStateHash"], result["localRuntimeMode"] = hash, state.RuntimeMode
		if state.RuntimeMode == "systemd" {
			result["localSystemdScope"] = m.config().Runtime.SystemdScope
		}
	}
	wasRunning := stateErr == nil && state.Ownership == "managed" && (m.runtime.Active(id) || runtimeIsActive(m.runtimeState(id)))
	deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	if stateErr == nil && state.Ownership == "managed" {
		if state.RuntimeMode != m.config().Runtime.Mode {
			return nil, errors.New("tunnel runtime mode differs from the current configuration")
		}
		if err := run.Phase("stopping_local_tunnel", false); err != nil {
			return nil, err
		}
		if state.RuntimeMode == "systemd" {
			if err := m.systemd.Stop(deleteCtx, id); err != nil {
				return nil, err
			}
		} else if err := m.runtime.Stop(id); err != nil {
			return nil, err
		}
		result["localStopped"] = true
		if wasRunning && remote != nil {
			if err := run.Phase("waiting_remote_disconnect", false); err != nil {
				return result, tasks.Partial(err, result)
			}
			drained, err := m.waitRemoteDrain(deleteCtx, account, id)
			if err != nil {
				return result, tasks.Partial(err, result)
			}
			remote = drained
			if remote == nil {
				result["remoteDeleted"], result["remoteAlreadyAbsent"] = true, true
			}
		}
	}
	if remote != nil {
		if err := run.Phase("deleting_remote_tunnel", false); err != nil {
			return result, err
		}
		if err := account.DeleteRemote(deleteCtx, id); err != nil {
			if wasRunning {
				return result, tasks.Partial(err, result)
			}
			return result, err
		}
		result["remoteDeleted"] = true
	}
	if stateErr == nil {
		result["cleanupPending"] = true
		if err := run.Phase("cleaning_local_tunnel", false); err != nil {
			return result, tasks.Partial(err, result)
		}
		if state.Ownership == "managed" && state.RuntimeMode == "systemd" {
			if err := m.systemd.Remove(deleteCtx, id); err != nil {
				result["cleanupPending"] = true
				return result, tasks.Partial(err, result)
			}
		}
		if err := m.store.RemoveTree(filepath.Join("tunnels", id)); err != nil {
			result["cleanupPending"] = true
			return result, tasks.Partial(err, result)
		}
		result["localCleaned"] = true
		delete(result, "cleanupPending")
	}
	if _, err := account.Refresh(deleteCtx); err != nil {
		return result, tasks.Partial(err, result)
	}
	return result, nil
}
func (m *Manager) DNS(ctx context.Context, run *tasks.Run, id string, revision int64, domain string, overwrite bool) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	account := m.accountFor(item.AccountID)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if !validDomain(domain) {
		return nil, errors.New("invalid DNS hostname")
	}
	if err := run.Phase("configuring_dns", false); err != nil {
		return nil, err
	}
	if err := account.RouteDNS(ctx, id, domain, overwrite); err != nil {
		return nil, err
	}
	state, err := readState(m.store, id)
	if errors.Is(err, os.ErrNotExist) {
		state = item.State
		err = nil
	}
	if err == nil {
		found := false
		for _, item := range state.DNSRoutes {
			if strings.EqualFold(item, domain) {
				found = true
			}
		}
		if !found {
			state.DNSRoutes = append(state.DNSRoutes, domain)
		}
		state.Revision++
		if err := writeState(m.store, state); err != nil {
			return map[string]any{"id": id, "dnsConfigured": true}, tasks.Partial(err, map[string]any{"id": id, "dnsConfigured": true})
		}
	}
	if err != nil {
		result := map[string]any{"id": id, "domain": domain, "dnsConfigured": true, "stateSaved": false}
		return result, tasks.Partial(err, result)
	}
	return map[string]any{"id": id, "domain": domain, "dnsConfigured": true}, nil
}

func (m *Manager) DiscoverDNS(ctx context.Context, run *tasks.Run, id string, revision int64, zoneIDs []string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if m.accounts == nil {
		return nil, cloudflared.ErrDNSNotConfigured
	}
	candidates, err := m.accounts.DiscoverTunnelDNS(ctx, run, item.AccountID, id, zoneIDs)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"id": id, "accountId": item.AccountID, "zoneCount": len(zoneIDs), "complete": true, "items": candidates}
	// Discovery is not a snapshot and cannot prove that a binding is missing.
	return result, nil
}

func dnsScanResultMap(id, profileID string, scan cloudflared.DNSScanResult) map[string]any {
	data, _ := json.Marshal(scan)
	result := map[string]any{}
	_ = json.Unmarshal(data, &result)
	result["id"], result["accountId"] = id, profileID
	return result
}

func (m *Manager) ScanDNS(ctx context.Context, run *tasks.Run, id string, revision int64, request cloudflared.DNSScanRequest) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if m.accounts == nil {
		return nil, cloudflared.ErrDNSNotConfigured
	}
	scan, err := m.accounts.ScanTunnelDNS(ctx, run, item.AccountID, id, request, func(result cloudflared.DNSScanResult) error {
		return run.SnapshotResult(dnsScanResultMap(id, item.AccountID, result))
	})
	if scan.Scope == "" {
		return nil, err
	}
	result := dnsScanResultMap(id, item.AccountID, scan)
	if err != nil {
		return result, tasks.Partial(err, result)
	}
	return result, nil
}

func (m *Manager) DNSScanStatus(id string) (cloudflared.DNSScanResult, error) {
	item, err := m.Get(id)
	if err != nil {
		return cloudflared.DNSScanResult{}, err
	}
	if m.accounts == nil {
		return cloudflared.DNSScanResult{}, cloudflared.ErrDNSNotConfigured
	}
	return m.accounts.DNSScanStatus(item.AccountID, id)
}

func (m *Manager) BindDNSCandidate(ctx context.Context, run *tasks.Run, id string, revision int64, zoneID, recordID string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if m.accounts == nil {
		return nil, cloudflared.ErrDNSNotConfigured
	}
	candidate, err := m.accounts.VerifyTunnelDNSRecord(ctx, run, item.AccountID, id, zoneID, recordID)
	if err != nil {
		return nil, err
	}
	binding := DNSBinding{
		AccountID: item.AccountID, ZoneID: candidate.ZoneID, RecordID: candidate.RecordID,
		Name: candidate.Name, Type: candidate.Type, Target: candidate.Target,
		Proxied: candidate.Proxied, Source: "discovered", VerificationState: "verified", CheckedAt: candidate.CheckedAt,
	}
	if err := m.saveDNSBinding(item.State, binding); err != nil {
		result := map[string]any{"id": id, "recordId": candidate.RecordID, "name": candidate.Name, "remoteVerified": true, "stateSaved": false}
		return result, tasks.Partial(err, result)
	}
	return map[string]any{"id": id, "recordId": candidate.RecordID, "name": candidate.Name, "bound": true, "source": binding.Source}, nil
}

func (m *Manager) CreateDNSBinding(ctx context.Context, run *tasks.Run, id string, revision int64, zoneID, domain string, proxied bool) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	item, err := m.checkRevision(id, revision)
	if err != nil {
		return nil, err
	}
	if m.accounts == nil {
		return nil, cloudflared.ErrDNSNotConfigured
	}
	if !validDNSHostname(domain) {
		return nil, ErrInvalidInput
	}
	zone, err := m.accounts.CachedZone(item.AccountID, zoneID)
	if err != nil {
		return nil, err
	}
	name, err := cloudflared.NormalizeTunnelDNSNameInput(domain, zone.Name)
	if err != nil {
		return nil, err
	}
	request := cloudflared.DNSRecordWriteRequest{
		Input: cloudflared.DNSRecordInput{Type: "CNAME", Name: name, Content: id + ".cfargotunnel.com", TTL: 1, Proxied: proxied},
		Page:  1,
	}
	result, err := m.accounts.MutateDNSRecord(ctx, run, item.AccountID, zoneID, "create", "", request)
	if err != nil {
		return result, err
	}
	recordID, _ := result["recordId"].(string)
	if !cloudflared.ValidDNSResourceID(recordID) || result["verified"] != true {
		return result, cloudflared.ErrDNSWriteUncertain
	}
	binding := DNSBinding{
		AccountID: item.AccountID, ZoneID: zoneID, RecordID: recordID,
		Name: name, Type: "CNAME", Target: id + ".cfargotunnel.com",
		Proxied: proxied, Source: "panel", VerificationState: "verified", CheckedAt: time.Now().UTC(),
	}
	if err := m.saveDNSBinding(item.State, binding); err != nil {
		partial := map[string]any{"id": id, "recordId": recordID, "name": name, "remoteVerified": true, "stateSaved": false}
		return partial, tasks.Partial(err, partial)
	}
	return map[string]any{"id": id, "recordId": recordID, "zoneId": zoneID, "name": name, "verified": true, "bound": true}, nil
}

func (m *Manager) saveDNSBinding(state State, binding DNSBinding) error {
	current, err := readState(m.store, state.ID)
	if errors.Is(err, os.ErrNotExist) {
		current, err = state, nil
	}
	if err != nil {
		return err
	}
	for index, existing := range current.DNSBindings {
		if existing.AccountID == binding.AccountID && existing.ZoneID == binding.ZoneID && existing.RecordID == binding.RecordID {
			current.DNSBindings[index] = binding
			current.Revision++
			current.UpdatedAt = time.Now().UTC()
			return writeState(m.store, current)
		}
	}
	if len(current.DNSBindings) >= 256 {
		return ErrInvalidInput
	}
	current.DNSBindings = append(current.DNSBindings, binding)
	if !slices.ContainsFunc(current.DNSRoutes, func(domain string) bool { return strings.EqualFold(domain, binding.Name) }) {
		current.DNSRoutes = append(current.DNSRoutes, binding.Name)
	}
	current.Revision++
	current.UpdatedAt = time.Now().UTC()
	return writeState(m.store, current)
}

func (m *Manager) Logs(id string, limit int) (map[string]any, error) {
	if !cloudflared.ValidUUID(id) {
		return nil, errors.New("invalid tunnel UUID")
	}
	item, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if item.RuntimeMode == "systemd" && item.Ownership == "managed" {
		lines, cursor, err := m.systemd.Logs(context.Background(), id, limit, logSecrets(m.store, id))
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "state": item.RuntimeState, "lastError": item.LastError, "lines": lines, "cursor": cursor}, nil
	}
	lines, cursor, err := logSnapshot(m.store, id, limit, logSecrets(m.store, id))
	if err != nil {
		return nil, err
	}
	state, lastErr := m.runtime.State(id)
	return map[string]any{"id": id, "state": state, "lastError": lastErr, "lines": lines, "cursor": cursor.String()}, nil
}

func (m *Manager) LogsSince(id, cursor string, limit int) (map[string]any, error) {
	if !cloudflared.ValidUUID(id) {
		return nil, errors.New("invalid tunnel UUID")
	}
	item, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if item.RuntimeMode == "systemd" && item.Ownership == "managed" {
		lines, next, reset, err := m.systemd.LogsSince(context.Background(), id, cursor, limit, logSecrets(m.store, id))
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "state": item.RuntimeState, "lastError": item.LastError, "lines": lines, "cursor": next, "reset": reset}, nil
	}
	lines, next, reset, err := readLogsSince(m.store, id, cursor, limit, logSecrets(m.store, id))
	if err != nil {
		return nil, err
	}
	state, lastErr := m.runtime.State(id)
	return map[string]any{"id": id, "state": state, "lastError": lastErr, "lines": lines, "cursor": next, "reset": reset}, nil
}
func (m *Manager) HasRunning() bool {
	if m.runtime.HasActive() {
		return true
	}
	for _, item := range m.List() {
		if item.Ownership == "managed" && runtimeIsActive(item.RuntimeState) {
			return true
		}
	}
	return false
}
func (m *Manager) Restore(ctx context.Context) error {
	for _, item := range m.List() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if item.Ownership == "managed" && item.RuntimeMode == "process" && item.AutoStart && item.ConfigState == "valid" {
			unlock := m.tunnelLock(item.ID)
			if err := m.start(ctx, item.ID); err != nil {
				state, _ := readState(m.store, item.ID)
				state.RuntimeState = "failed"
				state.LastError = "automatic startup failed"
				_ = writeState(m.store, state)
			}
			unlock()
		}
	}
	return nil
}
func (m *Manager) Close() error { return m.runtime.Close() }
