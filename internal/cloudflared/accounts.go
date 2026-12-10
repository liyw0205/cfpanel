package cloudflared

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const LegacyAccountID = "legacy"
const AccountProfileLimit = 20

var profileIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

var (
	ErrAccountConflict = errors.New("Cloudflare account profile conflicts with existing state")
	ErrAccountRevision = errors.New("Cloudflare account profile revision conflict")
)

type AccountProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	AccountID string    `json:"accountId,omitempty"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"createdAt"`
}

type AccountContext struct {
	ID      string
	Account *Account
}

type accountRegistryFile struct {
	Schema          int              `json:"schema"`
	LegacyAccountID string           `json:"legacyAccountId,omitempty"`
	Profiles        []AccountProfile `json:"profiles"`
}

func ParseAccountProfiles(data []byte) ([]AccountProfile, error) {
	profiles, _, err := ParseAccountRegistry(data)
	return profiles, err
}

func ParseAccountRegistry(data []byte) ([]AccountProfile, string, error) {
	var saved accountRegistryFile
	if len(data) == 0 || len(data) > CredentialLimit || json.Unmarshal(data, &saved) != nil || saved.Schema != 1 || len(saved.Profiles) > AccountProfileLimit || saved.LegacyAccountID != "" && !validAccountIdentity(saved.LegacyAccountID) {
		return nil, "", errors.New("invalid Cloudflare account registry")
	}
	profiles := make([]AccountProfile, 0, len(saved.Profiles))
	ids, identities, names := map[string]bool{}, map[string]bool{}, map[string]bool{}
	if saved.LegacyAccountID != "" {
		identities[strings.ToLower(saved.LegacyAccountID)] = true
	}
	for _, profile := range saved.Profiles {
		profile.AccountID = strings.ToLower(profile.AccountID)
		if profile.Revision == 0 {
			profile.Revision = 1
		}
		nameKey := strings.ToLower(profile.Name)
		if !profileIDPattern.MatchString(profile.ID) || !validAccountName(profile.Name) || profile.CreatedAt.IsZero() || profile.Revision < 1 || profile.AccountID != "" && !validAccountIdentity(profile.AccountID) || ids[profile.ID] || names[nameKey] || profile.AccountID != "" && identities[profile.AccountID] {
			return nil, "", errors.New("invalid or duplicate Cloudflare account profile")
		}
		ids[profile.ID] = true
		names[nameKey] = true
		if profile.AccountID != "" {
			identities[profile.AccountID] = true
		}
		profiles = append(profiles, profile)
	}
	return profiles, strings.ToLower(saved.LegacyAccountID), nil
}

type AccountRegistry struct {
	BeforeDelete func(string) error
	store        *store.Store
	binary       *Manager
	mu           sync.RWMutex
	authMu       sync.Mutex
	deleting     map[string]bool
	profiles     map[string]AccountProfile
	accounts     map[string]*Account
}

func NewAccountRegistry(s *store.Store, binary *Manager) (*AccountRegistry, error) {
	legacy, err := NewAccount(s, binary)
	if err != nil {
		return nil, err
	}
	r := &AccountRegistry{store: s, binary: binary, deleting: map[string]bool{}, profiles: map[string]AccountProfile{LegacyAccountID: {ID: LegacyAccountID, Name: "默认账号", Revision: 1}}, accounts: map[string]*Account{LegacyAccountID: legacy}}
	data, err := s.Read("cloudflare/accounts/registry.json", CredentialLimit)
	if errors.Is(err, os.ErrNotExist) {
		if err := r.syncLegacyIdentity(); err != nil {
			return nil, err
		}
		if err := r.removeUnregisteredProfileDirectories(); err != nil {
			return nil, err
		}
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	profiles, legacyID, err := ParseAccountRegistry(data)
	if err != nil {
		return nil, err
	}
	legacyProfile := r.profiles[LegacyAccountID]
	legacyProfile.AccountID = legacyID
	r.profiles[LegacyAccountID] = legacyProfile
	for _, profile := range profiles {
		if _, exists := r.profiles[profile.ID]; exists {
			return nil, errors.New("duplicate Cloudflare account profile")
		}
		if profile.AccountID != "" && strings.EqualFold(legacyID, profile.AccountID) {
			return nil, errors.New("duplicate Cloudflare account identity")
		}
		account, err := NewAccountAt(s, binary, "cloudflare/accounts/"+profile.ID)
		if err != nil {
			return nil, err
		}
		r.profiles[profile.ID], r.accounts[profile.ID] = profile, account
	}
	if err := r.syncLegacyIdentity(); err != nil {
		return nil, err
	}
	if err := r.removeUnregisteredProfileDirectories(); err != nil {
		return nil, err
	}
	return r, nil
}

func validAccountIdentity(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validAccountName(name string) bool {
	return strings.TrimSpace(name) == name && name != "" && utf8.RuneCountInString(name) <= 64 && !strings.ContainsAny(name, "\r\n\x00")
}

func (r *AccountRegistry) syncLegacyIdentity() error {
	data, err := r.store.Read("cloudflare/cert.pem", CredentialLimit)
	if err != nil {
		return nil
	}
	cert, err := ParseOriginCert(data)
	if err != nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	profile := r.profiles[LegacyAccountID]
	identity := strings.ToLower(cert.AccountID)
	if identity == "" || !validAccountIdentity(identity) || profile.AccountID != "" {
		return nil
	}
	for id, other := range r.profiles {
		if id != LegacyAccountID && strings.EqualFold(other.AccountID, identity) {
			return ErrAccountConflict
		}
	}
	profile.AccountID = identity
	profile.Revision++
	r.profiles[LegacyAccountID] = profile
	return r.persistLocked()
}

func (r *AccountRegistry) removeUnregisteredProfileDirectories() error {
	entries, err := os.ReadDir(r.store.Path("cloudflare/accounts"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	r.mu.RLock()
	registered := make(map[string]bool, len(r.profiles))
	for id := range r.profiles {
		registered[id] = true
	}
	r.mu.RUnlock()
	for _, entry := range entries {
		if entry.Name() == "registry.json" || !profileIDPattern.MatchString(entry.Name()) || registered[entry.Name()] {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			return errors.New("invalid unregistered Cloudflare account entry")
		}
		if err := r.store.RemoveTree("cloudflare/accounts/" + entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func (r *AccountRegistry) Legacy() *Account { return r.Account(LegacyAccountID) }

func (r *AccountRegistry) Account(id string) *Account {
	if id == "" {
		id = LegacyAccountID
	}
	r.mu.RLock()
	a := r.accounts[id]
	if r.deleting[id] {
		a = nil
	}
	r.mu.RUnlock()
	return a
}

func (r *AccountRegistry) Profile(id string) (AccountProfile, bool) {
	if id == "" {
		id = LegacyAccountID
	}
	r.mu.RLock()
	p, ok := r.profiles[id]
	r.mu.RUnlock()
	return p, ok
}

func (r *AccountRegistry) Status(id string) AuthorizationStatus {
	account := r.Account(id)
	if account == nil {
		return AuthorizationStatus{State: "missing", Stale: true}
	}
	profile, ok := r.Profile(id)
	status := account.Status()
	if ok && profile.AccountID != "" && status.CertificatePresent && !strings.EqualFold(profile.AccountID, status.AccountID) {
		status.State = "invalid"
		status.Error = "Cloudflare certificate identity does not match this account profile"
	}
	return status
}

func (r *AccountRegistry) RequiresExplicitAccount() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.profiles) > 1
}

func (r *AccountRegistry) All() []AccountContext {
	r.mu.RLock()
	result := make([]AccountContext, 0, len(r.accounts))
	for id, account := range r.accounts {
		if r.deleting[id] {
			continue
		}
		result = append(result, AccountContext{ID: id, Account: account})
	}
	r.mu.RUnlock()
	slices.SortFunc(result, func(a, b AccountContext) int { return strings.Compare(a.ID, b.ID) })
	return result
}

func (r *AccountRegistry) Profiles() []map[string]any {
	r.mu.RLock()
	profiles := make([]AccountProfile, 0, len(r.profiles))
	for _, profile := range r.profiles {
		profiles = append(profiles, profile)
	}
	r.mu.RUnlock()
	slices.SortFunc(profiles, func(a, b AccountProfile) int { return strings.Compare(a.ID, b.ID) })
	result := make([]map[string]any, 0, len(profiles))
	for _, profile := range profiles {
		account := r.Account(profile.ID)
		status := AuthorizationStatus{State: "missing", Stale: true}
		if account != nil {
			status = account.Status()
		}
		state, message := status.State, status.Error
		if profile.AccountID != "" && status.CertificatePresent && !strings.EqualFold(profile.AccountID, status.AccountID) {
			state, message = "invalid", "Cloudflare certificate identity does not match this account profile"
		}
		result = append(result, map[string]any{"id": profile.ID, "name": profile.Name, "accountId": profile.AccountID, "zoneId": status.ZoneID, "state": state, "authMethod": status.AuthMethod, "certificatePresent": status.CertificatePresent, "checkedAt": status.CheckedAt, "stale": status.Stale, "error": message, "revision": profile.Revision})
	}
	return result
}

func (r *AccountRegistry) ConfigureDNSToken(ctx context.Context, run *tasks.Run, id, token string, revision int64, enable ...bool) (map[string]any, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return nil, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("verifying_dns_token", true); err != nil {
		return nil, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	var status DNSTokenStatus
	var count int
	var err error
	if len(enable) != 0 {
		status, count, err = account.SetDNSToken(ctx, profile.AccountID, token, revision, enable[0])
	} else {
		status, count, err = account.ConfigureDNSToken(ctx, profile.AccountID, token, revision)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"accountId": id, "revision": status.Revision, "zoneCount": count, "verified": status.State == "verified", "enabled": status.Enabled}, nil
}

func (r *AccountRegistry) ClearDNSToken(run *tasks.Run, id string, revision int64, scoped ...bool) (map[string]any, error) {
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("clearing_local_dns_token", false); err != nil {
		return nil, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	if err := account.clearDNSToken(revision, len(scoped) != 0 && scoped[0]); err != nil {
		return nil, err
	}
	return map[string]any{"accountId": id, "cleared": true, "remoteTokenRevoked": false}, nil
}

func (r *AccountRegistry) CachedZones(id string, page int, search string) (DNSZonePage, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return DNSZonePage{}, os.ErrNotExist
	}
	account := r.Account(id)
	if account == nil {
		return DNSZonePage{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSZonePage{Items: []DNSZone{}, Page: page, PerPage: DNSZonePageSize, Stale: true, CacheMiss: true}, nil
	}
	return account.CachedZones(profile.AccountID, page, search), nil
}

func (r *AccountRegistry) CachedZone(id, zoneID string) (DNSZone, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return DNSZone{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSZone{}, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return DNSZone{}, os.ErrNotExist
	}
	credential, _, err := account.readDNSToken()
	if err != nil {
		return DNSZone{}, err
	}
	if credential.Token == "" {
		return DNSZone{}, ErrDNSNotConfigured
	}
	zone, found := account.cachedZoneForToken(profile.AccountID, zoneID, credential)
	if !found {
		return DNSZone{}, ErrDNSZoneNotFound
	}
	return zone, nil
}

func (r *AccountRegistry) RefreshZones(ctx context.Context, run *tasks.Run, id string, page int, search string, automatic bool) (DNSZonePage, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return DNSZonePage{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSZonePage{}, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return DNSZonePage{}, os.ErrNotExist
	}
	if err := run.Phase("reading_cloudflare_zones", true); err != nil {
		return DNSZonePage{}, err
	}
	return account.refreshZones(ctx, profile.AccountID, page, search, dnsRefreshMaxAge(automatic))
}

func (r *AccountRegistry) CachedRecords(id, zoneID string, page int, search, recordType string) (DNSRecordPage, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return DNSRecordPage{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSRecordPage{}, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return DNSRecordPage{}, os.ErrNotExist
	}
	return account.CachedRecords(profile.AccountID, zoneID, page, search, recordType)
}

func (r *AccountRegistry) RefreshRecords(ctx context.Context, run *tasks.Run, id, zoneID string, page int, search, recordType string, automatic bool) (DNSRecordPage, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return DNSRecordPage{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSRecordPage{}, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return DNSRecordPage{}, os.ErrNotExist
	}
	if err := run.Phase("reading_cloudflare_records", true); err != nil {
		return DNSRecordPage{}, err
	}
	return account.refreshRecords(ctx, profile.AccountID, zoneID, page, search, recordType, dnsRefreshMaxAge(automatic))
}

func (r *AccountRegistry) DiscoverTunnelDNS(ctx context.Context, run *tasks.Run, id, tunnelID string, zoneIDs []string) ([]TunnelDNSCandidate, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return nil, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("scanning_selected_dns_zones", true); err != nil {
		return nil, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	return account.DiscoverTunnelDNS(ctx, profile.AccountID, tunnelID, zoneIDs)
}

func (r *AccountRegistry) ScanTunnelDNS(ctx context.Context, run *tasks.Run, id, tunnelID string, request DNSScanRequest, progress func(DNSScanResult) error) (DNSScanResult, error) {
	profile, ok := r.Profile(id)
	account := r.Account(id)
	if !ok || account == nil {
		return DNSScanResult{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return DNSScanResult{}, ErrDNSIdentity
	}
	if err := run.Phase("scanning_selected_dns_zones", true); err != nil {
		return DNSScanResult{}, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return DNSScanResult{}, os.ErrNotExist
	}
	return account.ScanTunnelDNS(ctx, profile.AccountID, tunnelID, request, progress)
}

func (r *AccountRegistry) DNSScanStatus(id, tunnelID string) (DNSScanResult, error) {
	profile, ok := r.Profile(id)
	account := r.Account(id)
	if !ok || account == nil {
		return DNSScanResult{}, os.ErrNotExist
	}
	return account.DNSScanStatus(profile.AccountID, tunnelID)
}

func (r *AccountRegistry) VerifyTunnelDNSRecord(ctx context.Context, run *tasks.Run, id, tunnelID, zoneID, recordID string) (TunnelDNSCandidate, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return TunnelDNSCandidate{}, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return TunnelDNSCandidate{}, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return TunnelDNSCandidate{}, os.ErrNotExist
	}
	if err := run.Phase("verifying_dns_record_binding", true); err != nil {
		return TunnelDNSCandidate{}, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return TunnelDNSCandidate{}, os.ErrNotExist
	}
	return account.VerifyTunnelDNSRecord(ctx, profile.AccountID, tunnelID, zoneID, recordID)
}

func (r *AccountRegistry) MutateDNSRecord(ctx context.Context, run *tasks.Run, id, zoneID, operation, recordID string, request DNSRecordWriteRequest) (map[string]any, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return nil, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("checking_dns_record", true); err != nil {
		return nil, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	return account.MutateDNSRecord(ctx, run, run.ID(), profile.AccountID, zoneID, operation, recordID, request)
}

func (r *AccountRegistry) PendingDNSWrites(id, zoneID string) ([]DNSPendingWrite, error) {
	if _, ok := r.Profile(id); !ok {
		return nil, os.ErrNotExist
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	return account.PendingDNSWrites(zoneID)
}

func (r *AccountRegistry) VerifyPendingDNSWrite(ctx context.Context, run *tasks.Run, id, zoneID, intentID string) (map[string]any, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	if profile.AccountID == "" {
		return nil, ErrDNSIdentity
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	return account.VerifyPendingDNSWrite(ctx, run, profile.AccountID, zoneID, intentID)
}

func (r *AccountRegistry) DismissPendingDNSWrite(run *tasks.Run, id, zoneID, intentID string) (map[string]any, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("releasing_dns_write_review", false); err != nil {
		return nil, err
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	if r.Account(id) != account {
		return nil, os.ErrNotExist
	}
	if err := account.DismissPendingDNSWrite(profile.AccountID, zoneID, intentID); err != nil {
		return nil, err
	}
	return map[string]any{"accountId": id, "intentId": intentID, "released": true, "remoteChanged": false}, nil
}

func (r *AccountRegistry) HasPendingDNSWrites(id string) (bool, error) {
	if _, ok := r.Profile(id); !ok {
		return false, os.ErrNotExist
	}
	account := r.Account(id)
	if account == nil {
		return false, os.ErrNotExist
	}
	return account.HasPendingDNSWrites()
}

func (r *AccountRegistry) HasAnyPendingDNSWrites() error {
	for _, context := range r.All() {
		pending, err := context.Account.HasPendingDNSWrites()
		if err != nil {
			return err
		}
		if pending {
			return ErrDNSWriteReviewRequired
		}
	}
	return nil
}

func (r *AccountRegistry) Clear(id string) error {
	profile, ok := r.Profile(id)
	if !ok {
		return os.ErrNotExist
	}
	return r.ClearAt(id, profile.Revision)
}

func (r *AccountRegistry) ClearAt(id string, revision int64) error {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	profile, ok := r.Profile(id)
	if !ok {
		return os.ErrNotExist
	}
	if revision < 1 || profile.Revision != revision {
		return ErrAccountRevision
	}
	account := r.Account(id)
	if account == nil {
		return os.ErrNotExist
	}
	return account.Clear()
}

func (r *AccountRegistry) persistLocked() error {
	profiles := make([]AccountProfile, 0, len(r.profiles)-1)
	for id, profile := range r.profiles {
		if id != LegacyAccountID {
			profiles = append(profiles, profile)
		}
	}
	slices.SortFunc(profiles, func(a, b AccountProfile) int { return strings.Compare(a.ID, b.ID) })
	return r.store.WriteJSON("cloudflare/accounts/registry.json", accountRegistryFile{Schema: 1, LegacyAccountID: r.profiles[LegacyAccountID].AccountID, Profiles: profiles})
}

func (r *AccountRegistry) Create(name string) (AccountProfile, error) {
	if !validAccountName(name) {
		return AccountProfile{}, errors.New("invalid account display name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.profiles)-1 >= AccountProfileLimit {
		return AccountProfile{}, errors.New("account profile limit reached")
	}
	for _, profile := range r.profiles {
		if strings.EqualFold(profile.Name, name) {
			return AccountProfile{}, ErrAccountConflict
		}
	}
	id := store.Secret()[:32]
	root := "cloudflare/accounts/" + id
	if _, err := r.store.Mkdir(root); err != nil {
		return AccountProfile{}, err
	}
	account, err := NewAccountAt(r.store, r.binary, root)
	if err != nil {
		return AccountProfile{}, err
	}
	profile := AccountProfile{ID: id, Name: name, Revision: 1, CreatedAt: time.Now().UTC()}
	r.profiles[id], r.accounts[id] = profile, account
	if err := r.persistLocked(); err != nil {
		delete(r.profiles, id)
		delete(r.accounts, id)
		_ = r.store.RemoveTree(root)
		return AccountProfile{}, err
	}
	return profile, nil
}

func (r *AccountRegistry) Rename(id, name string) (AccountProfile, error) {
	profile, ok := r.Profile(id)
	if !ok {
		return AccountProfile{}, os.ErrNotExist
	}
	return r.RenameAt(id, name, profile.Revision)
}

func (r *AccountRegistry) RenameAt(id, name string, revision int64) (AccountProfile, error) {
	if id == LegacyAccountID || !validAccountName(name) {
		return AccountProfile{}, errors.New("invalid account profile update")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	profile, ok := r.profiles[id]
	if !ok {
		return AccountProfile{}, os.ErrNotExist
	}
	if r.deleting[id] {
		return AccountProfile{}, ErrAccountConflict
	}
	if revision < 1 || profile.Revision != revision {
		return AccountProfile{}, ErrAccountRevision
	}
	for otherID, other := range r.profiles {
		if otherID != id && strings.EqualFold(other.Name, name) {
			return AccountProfile{}, ErrAccountConflict
		}
	}
	previous := profile
	profile.Name = name
	profile.Revision++
	r.profiles[id] = profile
	if err := r.persistLocked(); err != nil {
		r.profiles[id] = previous
		return AccountProfile{}, err
	}
	return profile, nil
}

func (r *AccountRegistry) CanBind(id, accountID string) error {
	if !validAccountIdentity(accountID) {
		return ErrInvalidCredentials
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.canBindLocked(id, strings.ToLower(accountID))
}

func (r *AccountRegistry) canBindLocked(id, accountID string) error {
	if _, ok := r.profiles[id]; !ok {
		return os.ErrNotExist
	}
	profile := r.profiles[id]
	if r.deleting[id] {
		return ErrAccountConflict
	}
	if profile.AccountID != "" && !strings.EqualFold(profile.AccountID, accountID) {
		return ErrAccountConflict
	}
	for otherID, profile := range r.profiles {
		if otherID != id && strings.EqualFold(profile.AccountID, accountID) {
			return ErrAccountConflict
		}
	}
	return nil
}

func (r *AccountRegistry) SetIdentity(id, accountID string) error {
	accountID = strings.ToLower(accountID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.canBindLocked(id, accountID); err != nil {
		return err
	}
	profile := r.profiles[id]
	previous := profile
	if profile.AccountID == accountID {
		return nil
	}
	profile.AccountID = accountID
	profile.Revision++
	r.profiles[id] = profile
	if err := r.persistLocked(); err != nil {
		r.profiles[id] = previous
		return err
	}
	return nil
}

// WithProfile serializes local credential changes against import and account removal.
func (r *AccountRegistry) WithProfile(id string, work func() error) error {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	account := r.Account(id)
	if account == nil {
		return os.ErrNotExist
	}
	account.operation.Lock()
	defer account.operation.Unlock()
	return work()
}

func (r *AccountRegistry) VerifyDNSAccess(ctx context.Context, id, accountID, token string) error {
	account := r.Account(id)
	if account == nil {
		return os.ErrNotExist
	}
	_, err := account.fetchZones(ctx, token, accountID, 1, "")
	return err
}

func (r *AccountRegistry) Import(ctx context.Context, run *tasks.Run, id string, data []byte) (map[string]any, error) {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	cert, err := ParseOriginCert(data)
	if err != nil {
		return nil, err
	}
	items, err := account.importCandidate(ctx, run, data)
	if err != nil {
		return nil, err
	}
	if err := r.commitAuthorization(id, account, cert.AccountID, data, items, run); err != nil {
		return nil, err
	}
	return map[string]any{"authorized": true}, nil
}

func (r *AccountRegistry) AuthorizeWithToken(ctx context.Context, run *tasks.Run, id, accountID, zoneID, token string, force bool) (map[string]any, error) {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if r.Status(id).CertificatePresent && !force {
		return nil, ErrAuthorizationExists
	}
	data, err := NewTokenOriginCert(accountID, zoneID, token)
	if err != nil {
		return nil, err
	}
	cert, err := ParseOriginCert(data)
	if err != nil {
		return nil, err
	}
	items, err := account.importCandidate(ctx, run, data)
	if err != nil {
		return nil, err
	}
	if err := r.commitAuthorization(id, account, cert.AccountID, data, items, run); err != nil {
		return nil, err
	}
	return map[string]any{"authorized": true, "authMethod": "api_token", "tunnels": len(items)}, nil
}

func (r *AccountRegistry) Login(ctx context.Context, run *tasks.Run, id string, force bool) (map[string]any, error) {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	account := r.Account(id)
	if account == nil {
		return nil, os.ErrNotExist
	}
	if r.Status(id).CertificatePresent && !force {
		return nil, ErrAuthorizationExists
	}
	data, items, err := account.loginCandidate(ctx, run)
	if err != nil {
		return nil, err
	}
	cert, err := ParseOriginCert(data)
	if err != nil {
		return nil, err
	}
	if err := r.commitAuthorization(id, account, cert.AccountID, data, items, run); err != nil {
		return nil, err
	}
	return map[string]any{"authorized": true, "tunnels": len(items)}, nil
}

func (r *AccountRegistry) commitAuthorization(id string, account *Account, accountID string, data []byte, items []RemoteTunnel, run *tasks.Run) error {
	accountID = strings.ToLower(accountID)
	if accountID == "" && id != LegacyAccountID || accountID != "" && !validAccountIdentity(accountID) {
		return ErrInvalidCredentials
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleting[id] {
		return errors.Join(os.ErrNotExist, ErrAccountConflict)
	}
	if accountID != "" {
		if err := r.canBindLocked(id, accountID); err != nil {
			return err
		}
	} else if _, ok := r.profiles[id]; !ok {
		return os.ErrNotExist
	}
	previous := r.profiles[id]
	updated := previous
	identityChanged := accountID != "" && previous.AccountID != accountID
	if identityChanged {
		updated.AccountID = accountID
		updated.Revision++
		r.profiles[id] = updated
		if err := r.persistLocked(); err != nil {
			r.profiles[id] = previous
			return err
		}
	}
	if err := run.Phase("saving_authorization", false); err != nil {
		r.profiles[id] = previous
		if identityChanged {
			_ = r.persistLocked()
		}
		return err
	}
	account.operation.Lock()
	commitErr := account.commitCert(data, items)
	account.operation.Unlock()
	if commitErr != nil {
		if identityChanged {
			r.profiles[id] = previous
			if rollbackErr := r.persistLocked(); rollbackErr != nil {
				return errors.Join(commitErr, rollbackErr)
			}
		}
		return commitErr
	}
	return nil
}

func (r *AccountRegistry) Delete(id string) error {
	profile, ok := r.Profile(id)
	if !ok {
		return os.ErrNotExist
	}
	return r.DeleteAt(id, profile.Revision)
}

func (r *AccountRegistry) DeleteAt(id string, revision int64) error {
	r.authMu.Lock()
	defer r.authMu.Unlock()
	if id == LegacyAccountID {
		return errors.New("the legacy account profile cannot be removed")
	}
	if r.BeforeDelete != nil {
		if err := r.BeforeDelete(id); err != nil {
			return err
		}
	}
	r.mu.Lock()
	profile, ok := r.profiles[id]
	if !ok {
		r.mu.Unlock()
		return os.ErrNotExist
	}
	if r.deleting[id] {
		r.mu.Unlock()
		return ErrAccountConflict
	}
	if revision < 1 || profile.Revision != revision {
		r.mu.Unlock()
		return ErrAccountRevision
	}
	account := r.accounts[id]
	r.deleting[id] = true
	r.mu.Unlock()
	if account != nil {
		account.operation.Lock()
		defer account.operation.Unlock()
		account.dnsTokenMu.Lock()
		pending, err := account.hasPendingDNSWritesLocked()
		account.dnsTokenMu.Unlock()
		if err != nil || pending {
			r.mu.Lock()
			delete(r.deleting, id)
			r.mu.Unlock()
			if err != nil {
				return err
			}
			return ErrDNSWriteReviewRequired
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.profiles[id]
	if !ok || current.Revision != revision {
		delete(r.deleting, id)
		return ErrAccountRevision
	}
	delete(r.profiles, id)
	delete(r.accounts, id)
	if err := r.persistLocked(); err != nil {
		r.profiles[id], r.accounts[id] = profile, account
		delete(r.deleting, id)
		return err
	}
	if err := r.store.RemoveTree("cloudflare/accounts/" + id); err != nil {
		r.profiles[id], r.accounts[id] = profile, account
		delete(r.deleting, id)
		if restoreErr := r.persistLocked(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	delete(r.deleting, id)
	return nil
}

func (r *AccountRegistry) Reload() error {
	data, err := r.store.Read("cloudflare/accounts/registry.json", CredentialLimit)
	if errors.Is(err, os.ErrNotExist) {
		data = mustEmptyRegistry()
	} else if err != nil {
		return err
	}
	savedProfiles, legacyID, err := ParseAccountRegistry(data)
	if err != nil {
		return err
	}
	r.mu.RLock()
	legacyAccount := r.accounts[LegacyAccountID]
	r.mu.RUnlock()
	legacyProfile := AccountProfile{ID: LegacyAccountID, Name: "默认账号", Revision: 1, AccountID: legacyID}
	if legacyAccount != nil {
		if data, err := r.store.Read(legacyAccount.path("cert.pem"), CredentialLimit); err == nil && legacyProfile.AccountID == "" {
			if cert, err := ParseOriginCert(data); err == nil {
				legacyProfile.AccountID = strings.ToLower(cert.AccountID)
			}
		}
	}
	profiles := map[string]AccountProfile{LegacyAccountID: legacyProfile}
	accounts := map[string]*Account{LegacyAccountID: legacyAccount}
	for _, profile := range savedProfiles {
		if strings.EqualFold(profile.AccountID, legacyProfile.AccountID) && profile.AccountID != "" {
			return errors.New("duplicate Cloudflare account identity")
		}
		account, err := NewAccountAt(r.store, r.binary, "cloudflare/accounts/"+profile.ID)
		if err != nil {
			return err
		}
		profiles[profile.ID], accounts[profile.ID] = profile, account
	}
	r.mu.Lock()
	r.profiles, r.accounts = profiles, accounts
	r.deleting = map[string]bool{}
	r.mu.Unlock()
	if err := r.syncLegacyIdentity(); err != nil {
		return err
	}
	return r.removeUnregisteredProfileDirectories()
}

func mustEmptyRegistry() []byte {
	data, _ := json.Marshal(accountRegistryFile{Schema: 1, Profiles: []AccountProfile{}})
	return data
}

func (r *AccountRegistry) MarshalJSON() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	profiles := make([]AccountProfile, 0, len(r.profiles)-1)
	for id, profile := range r.profiles {
		if id != LegacyAccountID {
			profiles = append(profiles, profile)
		}
	}
	slices.SortFunc(profiles, func(a, b AccountProfile) int { return strings.Compare(a.ID, b.ID) })
	return json.Marshal(accountRegistryFile{Schema: 1, LegacyAccountID: r.profiles[LegacyAccountID].AccountID, Profiles: profiles})
}
