package apps

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/store"
)

var (
	ErrInput         = errors.New("应用账号参数无效，请检查 Account ID、Token 和平台")
	ErrRevision      = errors.New("应用账号配置已变化，请刷新后重试")
	ErrTokenRequired = errors.New("请先配置此账号的应用 API Token")
)

type Credential = cloudflareapi.TokenCredential

type Account struct {
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	AccountID       string                 `json:"accountId,omitempty"`
	Configured      bool                   `json:"configured"`
	Revision        int64                  `json:"revision"`
	Source          string                 `json:"source"`
	Override        bool                   `json:"override"`
	VerifiedService string                 `json:"verifiedService,omitempty"`
	CheckedAt       time.Time              `json:"checkedAt"`
	Services        []string               `json:"services"`
	Tokens          map[string]TokenStatus `json:"tokens,omitempty"`
}

type Snapshot struct {
	Items            []cloudflareapi.Application `json:"items"`
	Records          []Record                    `json:"records,omitempty"`
	CheckedAt        time.Time                   `json:"checkedAt"`
	Stale            bool                        `json:"stale"`
	CacheMiss        bool                        `json:"cacheMiss"`
	DiscoverySource  string                      `json:"discoverySource,omitempty"`
	DiscoveryLimited bool                        `json:"discoveryLimited,omitempty"`
	fingerprint      string
}

type Manager struct {
	Store                     *store.Store
	Accounts                  *cloudflared.AccountRegistry
	Client                    *cloudflareapi.Client
	BeforeWrite               func() error
	BeforeTokenWrite          func() error
	BeforeGlobalWrite         func() error
	BeforeRecordWrite         func() error
	BeforeDomainWrite         func() error
	BeforeWorkerUpdate        func() error
	BeforeWorkerBundle        func() error
	BeforeWorkerResources     func() error
	BeforeWorkerServices      func() error
	BeforeWorkerQueues        func() error
	BeforeWorkerQueueDelay    func() error
	BeforeWorkerDO            func() error
	BeforeWorkerClasses       func() error
	BeforeWorkerLiveExports   func() error
	BeforeWorkerClassUpdate   func() error
	BeforeResourceCreate      func() error
	BeforeQueueWrite          func() error
	BeforeQueueConsumerWrite  func() error
	BeforeResourceInventory   func() error
	BeforeKVWrite             func() error
	BeforeD1Write             func() error
	BeforeR2Write             func() error
	BeforeWorkerAccess        func() error
	BeforeWorkerCrons         func() error
	BeforeWorkerStreamingTail func() error
	BeforeWorkerObservability func() error
	BeforeWorkerDelete        func() error
	BeforeWorkerDeletePlan    func() error
	BeforeWorkerRollback      func() error
	BeforeWorkerHistory       func() error
	BeforeVersionSnapshot     func() error
	BeforeWorkerConfiguration func() error
	BeforeVersionUpdate       func() error
	BeforeWorkerAssets        func() error
	BeforePagesWrite          func() error
	BeforePagesDomainWrite    func() error
	BeforePagesConfigWrite    func() error
	BeforePagesResources      func() error
	BeforePagesServices       func() error
	BeforePagesFunctions      func() error
	BeforePagesDelete         func() error
	BeforePagesBuild          func() error
	BeforePagesOperation      func() error
	BeforePagesDomainDNS      func() error
	BeforeBuildSource         func() error
	BeforeBuildAssets         func() error
	BeforeBuildServices       func() error
	BeforeBuildQueues         func() error
	BeforeBuildQueueConsumers func() error
	BeforeBuildResources      func() error
	BeforeBuildDurableObjects func() error
	BeforeVariables           func() error
	ResolveBuild              func(string) (sourcebuild.Result, error)
	mu                        sync.Mutex
	cache                     map[string]Snapshot
	workers                   map[string]WorkerSnapshot
	domains                   map[string]WorkerDomainsSnapshot
	zones                     map[string]WorkerZonesSnapshot
	access                    map[string]WorkerAccessSnapshot
	routing                   map[string]WorkerRoutingSnapshot
	crons                     map[string]WorkerCronsSnapshot
	deletions                 map[string]WorkerDeleteSnapshot
	pages                     map[string]PagesSnapshot
	pagesDomains              map[string]PagesDomainsSnapshot
	pagesDeletions            map[string]PagesDeleteSnapshot
	pagesHistory              map[string]PagesHistorySnapshot
	pagesLogs                 map[string]PagesLogsSnapshot
	analytics                 map[string]*workerAnalyticsCache
	analyticsRunning          int
	analyticsRetryAfter       time.Time

	BeforeWorkerConfigurationRestore func() error
}

func New(s *store.Store, registry *cloudflared.AccountRegistry) *Manager {
	return &Manager{Store: s, Accounts: registry, Client: cloudflareapi.New(), cache: map[string]Snapshot{}, workers: map[string]WorkerSnapshot{}}
}

func (m *Manager) credential(id string) (cloudflared.AccountProfile, Credential, string, error) {
	profile, ok := m.Accounts.Profile(id)
	account := m.Accounts.Account(id)
	if !ok || account == nil {
		return profile, Credential{}, "", os.ErrNotExist
	}
	path := account.Root + "/app-token.json"
	data, err := m.Store.Read(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return profile, Credential{AccountID: profile.AccountID}, path, nil
	}
	if err != nil {
		return profile, Credential{}, path, err
	}
	credential, err := cloudflareapi.ParseToken(data)
	if err == nil && credential.AccountID != profile.AccountID {
		err = ErrInput
	}
	return profile, credential, path, err
}

func (m *Manager) resolve(id string) (cloudflared.AccountProfile, Credential, string, int64, error) {
	return m.resolveFor(id, "workers")
}

func (m *Manager) resolveFor(id, service string) (cloudflared.AccountProfile, Credential, string, int64, error) {
	if service == "dns" {
		profile, ok := m.Accounts.Profile(id)
		if !ok {
			return profile, Credential{}, "missing", 0, os.ErrNotExist
		}
		global, err := cloudflareapi.ReadGlobalToken(m.Store)
		source := "global"
		if !global.Allows(service) {
			global.Token = ""
			source = "missing"
		}
		return profile, global, source, global.Revision, err
	}
	profile, credential, _, err := m.serviceCredential(id, service)
	revision := credential.Revision
	if err != nil || credential.Active() {
		return profile, credential, "override", revision, err
	}
	credential, err = cloudflareapi.ReadGlobalToken(m.Store)
	source := "global"
	if !credential.Allows(service) {
		source = "missing"
		credential.Token = ""
	}
	return profile, credential, source, revision, err
}

func tokenFingerprint(c Credential) string {
	return fmt.Sprintf("%d:%x", c.Revision, sha256.Sum256([]byte(c.Token)))
}

func (m *Manager) GlobalStatus() (Account, error) {
	credential, err := cloudflareapi.ReadGlobalToken(m.Store)
	services := []string{"dns", "pages", "workers"}
	if credential.Services != nil {
		services = append([]string{}, (*credential.Services)...)
	}
	return Account{Configured: credential.Token != "", AccountID: credential.AccountID, Revision: credential.Revision, Source: "global", VerifiedService: credential.VerifiedService, CheckedAt: credential.CheckedAt, Services: services}, err
}

func (m *Manager) ListAccounts() ([]Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := []Account{}
	for _, entry := range m.Accounts.All() {
		profile, credential, source, revision, err := m.resolve(entry.ID)
		if err != nil {
			return nil, err
		}
		item := Account{ID: profile.ID, Name: profile.Name, AccountID: profile.AccountID, Configured: credential.Token != "", Revision: revision, Source: source, Override: source == "override"}
		item.Tokens = map[string]TokenStatus{}
		for _, service := range []string{"workers", "pages"} {
			status, err := m.serviceStatus(entry.ID, service)
			if err != nil {
				return nil, err
			}
			item.Tokens[service] = status
		}
		if credential.AccountID == profile.AccountID {
			item.VerifiedService, item.CheckedAt = credential.VerifiedService, credential.CheckedAt
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (m *Manager) Configure(ctx context.Context, id, accountID, token, provider string, revision int64, global bool) error {
	accountID, token = strings.ToLower(strings.TrimSpace(accountID)), strings.TrimSpace(token)
	if !cloudflareapi.ValidAccountID(accountID) || !cloudflareapi.ValidToken(token) || !cloudflareapi.ValidProvider(provider) && !(global && provider == "dns") || revision < 0 || revision >= 1<<52-1 {
		return ErrInput
	}
	if err := m.Accounts.CanBind(id, accountID); err != nil {
		return err
	}
	// Verify read access to the chosen account without requiring cert, DNS or account-list permissions.
	var discovery cloudflareapi.ApplicationDiscovery
	var err error
	if provider == "dns" {
		err = m.Accounts.VerifyDNSAccess(ctx, id, accountID, token)
	} else {
		discovery, err = m.Client.DiscoverApplicationList(ctx, token, accountID, provider)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if global && m.BeforeGlobalWrite != nil {
		if err := m.BeforeGlobalWrite(); err != nil {
			return err
		}
	}
	return m.Accounts.WithProfile(id, func() error {
		_, previous, path, err := m.credential(id)
		if err != nil {
			return err
		}
		if global {
			previous, err = cloudflareapi.ReadGlobalToken(m.Store)
			if err != nil {
				return err
			}
			path = cloudflareapi.GlobalTokenPath
		}
		if previous.Revision != revision {
			return ErrRevision
		}
		if err := m.Accounts.CanBind(id, accountID); err != nil {
			return err
		}
		if m.BeforeWrite != nil {
			if err := m.BeforeWrite(); err != nil {
				return err
			}
		}
		if err := m.Accounts.SetIdentity(id, accountID); err != nil {
			return err
		}
		now := time.Now().UTC()
		credential := Credential{Schema: 1, AccountID: accountID, Token: token, Revision: revision + 1, VerifiedService: provider, CheckedAt: now}
		if err := m.Store.WriteJSON(path, credential); err != nil {
			return err
		}
		if global {
			m.cache = map[string]Snapshot{}
			m.workers = map[string]WorkerSnapshot{}
			m.routing = nil
			m.pages = nil
			m.pagesDomains = nil
			m.pagesDeletions = nil
			m.pagesHistory = nil
			m.pagesLogs = nil
		} else {
			m.clearCacheLocked(id)
		}
		_, effective, _, _, err := m.resolve(id)
		if err == nil && provider != "dns" && effective.Token == token {
			m.cache[id+":"+provider] = Snapshot{Items: discovery.Items, DiscoverySource: discovery.Source, DiscoveryLimited: discovery.Limited, CheckedAt: now, fingerprint: tokenFingerprint(effective)}
		}
		return nil
	})
}

func (m *Manager) ClearGlobal(revision int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	credential, err := cloudflareapi.ReadGlobalToken(m.Store)
	if err != nil {
		return err
	}
	if credential.Revision != revision {
		return ErrRevision
	}
	if credential.Token == "" {
		return ErrTokenRequired
	}
	if m.BeforeGlobalWrite != nil {
		if err := m.BeforeGlobalWrite(); err != nil {
			return err
		}
	}
	if m.BeforeWrite != nil {
		if err := m.BeforeWrite(); err != nil {
			return err
		}
	}
	credential.Token, credential.VerifiedService, credential.CheckedAt = "", "", time.Time{}
	credential.Revision++
	if err := m.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		return err
	}
	m.cache = map[string]Snapshot{}
	m.workers = map[string]WorkerSnapshot{}
	m.routing = nil
	m.pages = nil
	m.pagesDomains = nil
	m.pagesDeletions = nil
	m.pagesHistory = nil
	m.pagesLogs = nil
	return nil
}

func (m *Manager) Bind(ctx context.Context, id, accountID, provider string) error {
	if !cloudflareapi.ValidAccountID(accountID) || !cloudflareapi.ValidProvider(provider) && provider != "dns" {
		return ErrInput
	}
	_, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil {
		return err
	}
	if credential.Token == "" {
		return ErrTokenRequired
	}
	if err := m.Accounts.CanBind(id, accountID); err != nil {
		return err
	}
	if provider == "dns" {
		err = m.Accounts.VerifyDNSAccess(ctx, id, accountID, credential.Token)
	} else {
		_, err = m.Client.DiscoverApplications(ctx, credential.Token, accountID, provider)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		_, current, _, _, err := m.resolveFor(id, provider)
		if err != nil {
			return err
		}
		if tokenFingerprint(current) != tokenFingerprint(credential) {
			return ErrRevision
		}
		if m.BeforeWrite != nil {
			if err := m.BeforeWrite(); err != nil {
				return err
			}
		}
		return m.Accounts.SetIdentity(id, accountID)
	})
}

func (m *Manager) Clear(id string, revision int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		_, credential, path, err := m.credential(id)
		if err != nil {
			return err
		}
		if credential.Revision != revision {
			return ErrRevision
		}
		if credential.Token == "" {
			return ErrTokenRequired
		}
		if m.BeforeWrite != nil {
			if err := m.BeforeWrite(); err != nil {
				return err
			}
		}
		credential.Token, credential.VerifiedService, credential.CheckedAt = "", "", time.Time{}
		credential.Revision++
		if err := m.Store.WriteJSON(path, credential); err != nil {
			return err
		}
		m.clearCacheLocked(id)
		return nil
	})
}

func (m *Manager) clearCacheLocked(id string) {
	m.clearWorkersLocked(id)
	delete(m.cache, id+":workers")
	delete(m.cache, id+":pages")
	for key := range m.pages {
		if strings.HasPrefix(key, id+":") {
			delete(m.pages, key)
		}
	}
	for key := range m.pagesDomains {
		if strings.HasPrefix(key, id+":") {
			delete(m.pagesDomains, key)
		}
	}
	for key := range m.pagesDeletions {
		if strings.HasPrefix(key, id+":") {
			delete(m.pagesDeletions, key)
		}
	}
	for key := range m.pagesHistory {
		if strings.HasPrefix(key, id+":") {
			delete(m.pagesHistory, key)
		}
	}
	for key := range m.pagesLogs {
		if strings.HasPrefix(key, id+":") {
			delete(m.pagesLogs, key)
		}
	}
}

func (m *Manager) Invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cache = map[string]Snapshot{}
	m.workers = map[string]WorkerSnapshot{}
	m.domains = nil
	m.zones = nil
	m.access = nil
	m.routing = nil
	m.crons = nil
	m.pages = nil
	m.pagesDomains = nil
	m.pagesDeletions = nil
	m.pagesHistory = nil
	m.pagesLogs = nil
}

func (m *Manager) Cached(id, provider string) (Snapshot, error) {
	if !cloudflareapi.ValidProvider(provider) {
		return Snapshot{}, ErrInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, credential, _, _, err := m.resolveFor(id, provider)
	if err != nil {
		return Snapshot{}, err
	}
	if credential.Token == "" {
		return Snapshot{}, ErrTokenRequired
	}
	item, ok := m.cache[id+":"+provider]
	if !ok || item.fingerprint != tokenFingerprint(credential) {
		item = Snapshot{Items: []cloudflareapi.Application{}, CacheMiss: true, Stale: true}
	}
	item.Stale = time.Since(item.CheckedAt) > time.Minute
	all, err := m.records(id)
	if err != nil {
		return Snapshot{}, err
	}
	item.Records = nil
	for _, record := range all {
		if record.Provider == provider {
			item.Records = append(item.Records, record)
		}
	}
	return item, nil
}

func (m *Manager) Refresh(ctx context.Context, id, provider string) (Snapshot, error) {
	if !cloudflareapi.ValidProvider(provider) {
		return Snapshot{}, ErrInput
	}
	m.mu.Lock()
	profile, credential, _, _, err := m.resolveFor(id, provider)
	m.mu.Unlock()
	if err != nil {
		return Snapshot{}, err
	}
	if credential.Token == "" {
		return Snapshot{}, ErrTokenRequired
	}
	if profile.AccountID == "" {
		return Snapshot{}, ErrInput
	}
	discovery, err := m.Client.DiscoverApplicationList(ctx, credential.Token, profile.AccountID, provider)
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, current, _, _, err := m.resolveFor(id, provider)
	if err != nil {
		return Snapshot{}, err
	}
	if current.Revision != credential.Revision || current.Token != credential.Token {
		return Snapshot{}, ErrRevision
	}
	result := Snapshot{Items: discovery.Items, DiscoverySource: discovery.Source, DiscoveryLimited: discovery.Limited, CheckedAt: time.Now().UTC(), fingerprint: tokenFingerprint(credential)}
	m.cache[id+":"+provider] = result
	return result, nil
}
