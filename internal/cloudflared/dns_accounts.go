package cloudflared

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

const DNSZonePageSize = 20
const DNSZonePageLimit = 50
const dnsZoneCacheLimit = 4 << 20
const dnsZoneCacheEntries = 16

var dnsZoneIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func ValidDNSResourceID(id string) bool { return dnsZoneIDPattern.MatchString(id) }

var (
	ErrDNSNotConfigured    = errors.New("a verified DNS API token is required")
	ErrDNSUnauthorized     = errors.New("Cloudflare rejected the DNS API token")
	ErrDNSForbidden        = errors.New("DNS API token cannot read zones for this Cloudflare account")
	ErrDNSRateLimited      = errors.New("Cloudflare rate limited the DNS API request")
	ErrDNSUpstream         = errors.New("Cloudflare DNS API request failed")
	ErrDNSUnavailable      = errors.New("DNS API request timed out or could not reach Cloudflare")
	ErrDNSInvalidResponse  = errors.New("Cloudflare returned an invalid DNS response")
	ErrDNSTunnelScanLimit  = errors.New("DNS scan exceeded the supported zone or record page limit")
	ErrDNSInvalidSearch    = errors.New("invalid DNS search filter")
	ErrDNSZoneNotFound     = errors.New("zone is not present in this account's verified zone list")
	ErrDNSRevision         = errors.New("DNS API token revision conflict")
	ErrDNSIdentity         = errors.New("Cloudflare account identity is not verified")
	ErrInvalidDNSTokenFile = errors.New("invalid stored DNS API token")
)

type DNSTokenCredential struct {
	Source         string     `json:"-"`
	Token          string     `json:"token"`
	Revision       int64      `json:"revision"`
	CheckedAt      time.Time  `json:"checkedAt"`
	WriteState     string     `json:"writeState,omitempty"`
	WriteZoneID    string     `json:"writeZoneId,omitempty"`
	WriteCheckedAt *time.Time `json:"writeCheckedAt,omitempty"`
	Disabled       bool       `json:"disabled,omitempty"`
}

type DNSTokenStatus struct {
	Source         string     `json:"source"`
	Override       bool       `json:"override"`
	Configured     bool       `json:"configured"`
	State          string     `json:"state"`
	Revision       int64      `json:"revision"`
	CheckedAt      time.Time  `json:"checkedAt"`
	WriteState     string     `json:"writeState"`
	WriteZoneID    string     `json:"writeZoneId,omitempty"`
	WriteCheckedAt *time.Time `json:"writeCheckedAt,omitempty"`
	Error          string     `json:"error,omitempty"`
	Saved          bool       `json:"saved"`
	Enabled        bool       `json:"enabled"`
	LocalRevision  int64      `json:"localRevision"`
}

type DNSZone struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Paused    bool   `json:"paused"`
	AccountID string `json:"accountId"`
}

type DNSZonePage struct {
	Items      []DNSZone `json:"items"`
	Page       int       `json:"page"`
	PerPage    int       `json:"perPage"`
	TotalPages int       `json:"totalPages"`
	TotalCount int       `json:"totalCount"`
	Search     string    `json:"search,omitempty"`
	CheckedAt  time.Time `json:"checkedAt"`
	Stale      bool      `json:"stale"`
	CacheMiss  bool      `json:"cacheMiss,omitempty"`
	Truncated  bool      `json:"truncated,omitempty"`
}

type dnsZoneCacheEntry struct {
	Revision  int64       `json:"revision"`
	TokenHash string      `json:"tokenHash"`
	Page      DNSZonePage `json:"page"`
}

type dnsZoneCacheFile struct {
	Schema  int                          `json:"schema"`
	Entries map[string]dnsZoneCacheEntry `json:"entries"`
}

func ParseDNSTokenCredential(data []byte) (DNSTokenCredential, error) {
	var credential DNSTokenCredential
	if len(data) == 0 || len(data) > CredentialLimit {
		return credential, ErrDNSNotConfigured
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credential) != nil || decoder.Decode(new(any)) != io.EOF || !validDNSToken(credential.Token) || credential.Revision < 1 || credential.CheckedAt.IsZero() || credential.WriteState != "" && credential.WriteState != "unknown" && credential.WriteState != "verified" && credential.WriteState != "forbidden" || (credential.WriteState == "verified" || credential.WriteState == "forbidden") && (credential.WriteCheckedAt == nil || credential.WriteCheckedAt.IsZero()) {
		return DNSTokenCredential{}, ErrInvalidDNSTokenFile
	}
	if credential.WriteState == "" {
		credential.WriteState = "unknown"
	}
	if credential.WriteState != "unknown" && !dnsZoneIDPattern.MatchString(credential.WriteZoneID) || credential.WriteZoneID != "" && !dnsZoneIDPattern.MatchString(credential.WriteZoneID) {
		return DNSTokenCredential{}, ErrInvalidDNSTokenFile
	}
	return credential, nil
}

func validDNSToken(token string) bool {
	return token != "" && len(token) <= 8192 && strings.TrimSpace(token) == token && !strings.ContainsAny(token, "\r\n\t \x00")
}

func NormalizeZoneSearch(search string) (string, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	if search == "" {
		return "", nil
	}
	if len(search) > 253 || strings.HasSuffix(search, ".") {
		return "", ErrDNSInvalidSearch
	}
	for _, label := range strings.Split(search, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrDNSInvalidSearch
		}
		for _, char := range label {
			if char < 'a' || char > 'z' {
				if char < '0' || char > '9' {
					if char != '-' {
						return "", ErrDNSInvalidSearch
					}
				}
			}
		}
	}
	return search, nil
}

func (a *Account) DNSTokenStatus() DNSTokenStatus {
	local, localErr := a.localDNSToken()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSTokenStatus{State: "invalid", WriteState: "unknown", Error: err.Error()}
	}
	if credential.Token == "" {
		return DNSTokenStatus{State: "missing", WriteState: "unknown", Source: "missing", Saved: local.Token != "", Enabled: local.Token != "" && !local.Disabled, LocalRevision: local.Revision}
	}
	state := "verified"
	if credential.CheckedAt.IsZero() {
		state = "unverified"
	}
	return DNSTokenStatus{Configured: true, State: state, Source: credential.Source, Override: credential.Source == "override", Revision: credential.Revision, CheckedAt: credential.CheckedAt, WriteState: credential.WriteState, WriteZoneID: credential.WriteZoneID, WriteCheckedAt: credential.WriteCheckedAt, Saved: localErr == nil && local.Token != "", Enabled: local.Token != "" && !local.Disabled, LocalRevision: local.Revision}
}

func (a *Account) ConfigureDNSToken(ctx context.Context, accountID, token string, expectedRevision int64) (DNSTokenStatus, int, error) {
	return a.configureDNSToken(ctx, accountID, token, expectedRevision, true, false)
}

func (a *Account) configureDNSToken(ctx context.Context, accountID, token string, expectedRevision int64, enabled, scoped bool) (DNSTokenStatus, int, error) {
	if !validAccountIdentity(accountID) || token != "" && !validDNSToken(token) || !scoped && token == "" {
		return DNSTokenStatus{}, 0, ErrInvalidCredentials
	}
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	if pending, err := a.hasPendingDNSWritesLocked(); err != nil {
		return DNSTokenStatus{}, 0, err
	} else if pending {
		return DNSTokenStatus{}, 0, ErrDNSWriteReviewRequired
	}
	previous, revision, err := a.readDNSToken()
	if scoped {
		previous, err = a.localDNSToken()
		revision = previous.Revision
	}
	if errors.Is(err, ErrInvalidDNSTokenFile) {
		revision, err = 0, nil
	}
	if err != nil {
		return DNSTokenStatus{}, 0, err
	}
	if revision != expectedRevision {
		return DNSTokenStatus{}, 0, ErrDNSRevision
	}
	if revision == int64(^uint64(0)>>1) {
		return DNSTokenStatus{}, 0, ErrDNSRevision
	}
	credential := previous
	count := 0
	if token != "" {
		page, err := a.verifyDNSToken(ctx, token, accountID)
		if err != nil {
			return DNSTokenStatus{}, 0, err
		}
		credential = DNSTokenCredential{Token: token, CheckedAt: time.Now().UTC(), WriteState: "unknown"}
		count = page.TotalCount
		if enabled {
			if err := a.saveZonePage(accountID, revision+1, tokenFingerprint(token), page); err != nil {
				return DNSTokenStatus{}, 0, errLocalState
			}
		}
	} else {
		if credential.Token == "" {
			return DNSTokenStatus{}, 0, ErrDNSNotConfigured
		}
		if err := a.removeDNSCaches(); err != nil {
			return DNSTokenStatus{}, 0, err
		}
	}
	credential.Revision, credential.Disabled = revision+1, !enabled
	if err := a.Store.WriteJSON(a.path("dns-token.json"), credential); err != nil {
		return DNSTokenStatus{}, 0, errLocalState
	}
	return a.DNSTokenStatus(), count, nil
}

func (a *Account) saveDNSWriteState(zoneID, state string) {
	credential, _, err := a.readDNSToken()
	if err != nil || credential.Token == "" || state != "unknown" && state != "verified" && state != "forbidden" {
		return
	}
	credential.WriteState = state
	credential.WriteZoneID = zoneID
	checkedAt := time.Now().UTC()
	credential.WriteCheckedAt = &checkedAt
	if credential.Source == "global" {
		_ = a.saveGlobalDNSState(credential)
		return
	}
	_ = a.Store.WriteJSON(a.path("dns-token.json"), credential)
}

func (a *Account) ClearDNSToken(expectedRevision int64) error {
	return a.clearDNSToken(expectedRevision, false)
}

func (a *Account) clearDNSToken(expectedRevision int64, scoped bool) error {
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	if pending, err := a.hasPendingDNSWritesLocked(); err != nil {
		return err
	} else if pending {
		return ErrDNSWriteReviewRequired
	}
	credential, revision, err := a.readDNSToken()
	if scoped {
		credential, err = a.localDNSToken()
		revision = credential.Revision
	}
	if errors.Is(err, ErrInvalidDNSTokenFile) {
		if expectedRevision != 0 {
			return ErrDNSRevision
		}
		if err := a.removeDNSCaches(); err != nil {
			return err
		}
		return a.Store.Remove(a.path("dns-token.json"))
	}
	if err != nil {
		return err
	}
	if revision != expectedRevision {
		return ErrDNSRevision
	}
	if credential.Source == "global" {
		return ErrDNSNotConfigured
	}
	if revision == 0 {
		return a.removeDNSCaches()
	}
	if err := a.removeDNSCaches(); err != nil {
		return err
	}
	return a.Store.Remove(a.path("dns-token.json"))
}

func (a *Account) removeDNSCaches() error {
	for _, path := range []string{"dns/zones.json", "dns/records.json", "dns/global-token-state.json", dnsScanStatePath} {
		if err := a.Store.Remove(a.path(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (a *Account) readDNSToken() (DNSTokenCredential, int64, error) {
	credential, err := a.localDNSToken()
	if err != nil {
		return credential, 0, err
	}
	if credential.Token == "" || credential.Disabled {
		return a.readGlobalDNSToken()
	}
	credential.Source = "override"
	return credential, credential.Revision, nil
}

func (a *Account) localDNSToken() (DNSTokenCredential, error) {
	data, err := a.Store.Read(a.path("dns-token.json"), CredentialLimit)
	if errors.Is(err, os.ErrNotExist) {
		return DNSTokenCredential{}, nil
	}
	if err != nil {
		return DNSTokenCredential{}, errLocalState
	}
	credential, err := ParseDNSTokenCredential(data)
	if err != nil {
		return DNSTokenCredential{}, err
	}
	credential.Source = "override"
	return credential, nil
}

type globalDNSState struct {
	TokenHash      string     `json:"tokenHash"`
	Revision       int64      `json:"revision"`
	CheckedAt      time.Time  `json:"checkedAt"`
	WriteState     string     `json:"writeState"`
	WriteZoneID    string     `json:"writeZoneId,omitempty"`
	WriteCheckedAt *time.Time `json:"writeCheckedAt,omitempty"`
}

func (a *Account) readGlobalDNSToken() (DNSTokenCredential, int64, error) {
	global, err := cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil {
		return DNSTokenCredential{}, 0, ErrInvalidDNSTokenFile
	}
	if !global.Allows("dns") {
		return DNSTokenCredential{}, 0, nil
	}
	credential := DNSTokenCredential{Token: global.Token, Revision: global.Revision, Source: "global", WriteState: "unknown"}
	var state globalDNSState
	if err := a.Store.ReadJSON(a.path("dns/global-token-state.json"), &state); err == nil && state.Revision == global.Revision && state.TokenHash == tokenFingerprint(global.Token) {
		credential.CheckedAt, credential.WriteState, credential.WriteZoneID, credential.WriteCheckedAt = state.CheckedAt, state.WriteState, state.WriteZoneID, state.WriteCheckedAt
	}
	return credential, credential.Revision, nil
}

func (a *Account) SetDNSToken(ctx context.Context, accountID, token string, revision int64, enabled bool) (DNSTokenStatus, int, error) {
	return a.configureDNSToken(ctx, accountID, token, revision, enabled, true)
}

func (a *Account) saveGlobalDNSState(credential DNSTokenCredential) error {
	return a.Store.WriteJSON(a.path("dns/global-token-state.json"), globalDNSState{TokenHash: tokenFingerprint(credential.Token), Revision: credential.Revision, CheckedAt: credential.CheckedAt, WriteState: credential.WriteState, WriteZoneID: credential.WriteZoneID, WriteCheckedAt: credential.WriteCheckedAt})
}

func (a *Account) dnsHTTPClient() http.Client {
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if a.DNSClient != nil {
		client.Transport = a.DNSClient.Transport
	}
	return client
}

func (a *Account) dnsAPIURL(path string, query url.Values) string {
	base := strings.TrimRight(a.DNSAPIBase, "/")
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	return base + path + "?" + query.Encode()
}

func (a *Account) verifyDNSToken(ctx context.Context, token, accountID string) (DNSZonePage, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	verify := func(endpoint string) error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dnsAPIURL(endpoint, nil), nil)
		if err != nil {
			return errors.New("cannot prepare DNS token verification")
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Accept", "application/json")
		var verified struct {
			Success bool `json:"success"`
			Result  struct {
				Status string `json:"status"`
			} `json:"result"`
		}
		if err := a.doDNSJSON(request, &verified); err != nil {
			return err
		}
		if !verified.Success || verified.Result.Status != "active" {
			return ErrDNSUnauthorized
		}
		return nil
	}
	accountEndpoint := "/accounts/" + strings.ToLower(accountID) + "/tokens/verify"
	var err error
	if strings.HasPrefix(token, "cfat_") {
		err = verify(accountEndpoint)
	} else {
		err = verify("/user/tokens/verify")
		// Older account tokens have no prefix. Never fall back on network/rate errors.
		if errors.Is(err, ErrDNSUnauthorized) || errors.Is(err, ErrDNSForbidden) {
			err = verify(accountEndpoint)
		}
	}
	if err != nil {
		return DNSZonePage{}, err
	}
	return a.fetchZones(ctx, token, accountID, 1, "")
}

func (a *Account) fetchZones(ctx context.Context, token, accountID string, page int, search string) (DNSZonePage, error) {
	if page < 1 || page > DNSZonePageLimit || !validAccountIdentity(accountID) {
		return DNSZonePage{}, ErrDNSInvalidSearch
	}
	search, err := NormalizeZoneSearch(search)
	if err != nil {
		return DNSZonePage{}, ErrDNSInvalidSearch
	}
	query := url.Values{
		"account.id": []string{strings.ToLower(accountID)},
		"page":       []string{fmt.Sprint(page)},
		"per_page":   []string{fmt.Sprint(DNSZonePageSize)},
	}
	if search != "" {
		query.Set("name", search)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dnsAPIURL("/zones", query), nil)
	if err != nil {
		return DNSZonePage{}, errors.New("cannot prepare Cloudflare zone query")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	var response struct {
		Success bool `json:"success"`
		Result  []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Status  string `json:"status"`
			Paused  bool   `json:"paused"`
			Account struct {
				ID string `json:"id"`
			} `json:"account"`
		} `json:"result"`
		Info struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			TotalPages int `json:"total_pages"`
			TotalCount int `json:"total_count"`
		} `json:"result_info"`
	}
	if err := a.doDNSJSON(request, &response); err != nil {
		return DNSZonePage{}, err
	}
	if !response.Success || response.Result == nil || len(response.Result) > DNSZonePageSize || response.Info.Page != page || response.Info.PerPage != DNSZonePageSize || response.Info.TotalPages < 0 || response.Info.TotalCount < len(response.Result) {
		return DNSZonePage{}, ErrDNSInvalidResponse
	}
	items := make([]DNSZone, 0, len(response.Result))
	seen := map[string]bool{}
	for _, zone := range response.Result {
		id := strings.ToLower(zone.ID)
		zoneAccount := strings.ToLower(zone.Account.ID)
		canonicalName, nameErr := NormalizeZoneSearch(zone.Name)
		if !dnsZoneIDPattern.MatchString(id) || nameErr != nil || canonicalName != strings.ToLower(zone.Name) || len(zone.Status) > 32 || strings.ContainsAny(zone.Status, "\r\n\x00") || !strings.EqualFold(zoneAccount, accountID) || seen[id] {
			return DNSZonePage{}, ErrDNSInvalidResponse
		}
		seen[id] = true
		items = append(items, DNSZone{ID: id, Name: strings.ToLower(zone.Name), Status: zone.Status, Paused: zone.Paused, AccountID: zoneAccount})
	}
	truncated := response.Info.TotalPages > DNSZonePageLimit
	if truncated {
		response.Info.TotalPages = DNSZonePageLimit
	}
	return DNSZonePage{Items: items, Page: page, PerPage: DNSZonePageSize, TotalPages: response.Info.TotalPages, TotalCount: response.Info.TotalCount, Search: search, CheckedAt: time.Now().UTC(), Truncated: truncated}, nil
}

func (a *Account) doDNSJSON(request *http.Request, target any) error {
	if delay := a.dnsRateDelay(request.Header.Get("Authorization")); delay > 0 {
		return &dnsRateLimitError{Delay: delay}
	}
	client := a.dnsHTTPClient()
	response, err := client.Do(request)
	if err != nil {
		return ErrDNSUnavailable
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return ErrDNSInvalidResponse
	}
	if (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) && len(bytes.TrimSpace(body)) > 0 {
		var rejection struct {
			Success *bool `json:"success"`
		}
		if json.Unmarshal(body, &rejection) != nil || rejection.Success == nil || *rejection.Success {
			return ErrDNSInvalidResponse
		}
	}
	if response.StatusCode == http.StatusUnauthorized {
		return ErrDNSUnauthorized
	}
	if response.StatusCode == http.StatusForbidden {
		return ErrDNSForbidden
	}
	if response.StatusCode == http.StatusTooManyRequests {
		delay := time.Minute
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds >= 0 && seconds <= 86400 {
			delay = time.Duration(max(1, seconds)) * time.Second
		} else if when, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
			delay = max(time.Second, min(24*time.Hour, time.Until(when)))
		}
		a.rememberDNSRateLimit(request.Header.Get("Authorization"), delay)
		return &dnsRateLimitError{Delay: delay}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ErrDNSUpstream
	}
	if json.Unmarshal(body, target) != nil {
		return ErrDNSInvalidResponse
	}
	return nil
}

func zoneCacheKey(page int, search string) string { return fmt.Sprintf("%d:%s", page, search) }

func tokenFingerprint(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func validCachedZonePage(page DNSZonePage, expectedPage int, expectedSearch, accountID string) bool {
	search, err := NormalizeZoneSearch(expectedSearch)
	if err != nil || page.Page != expectedPage || page.Page < 1 || page.Page > DNSZonePageLimit || page.PerPage != DNSZonePageSize || page.Search != search || page.CheckedAt.IsZero() || page.TotalPages < 0 || page.TotalPages > DNSZonePageLimit || page.TotalCount < len(page.Items) || len(page.Items) > DNSZonePageSize {
		return false
	}
	seen := map[string]bool{}
	for _, zone := range page.Items {
		name, err := NormalizeZoneSearch(zone.Name)
		if err != nil || !dnsZoneIDPattern.MatchString(zone.ID) || name != zone.Name || len(zone.Status) > 32 || strings.ContainsAny(zone.Status, "\r\n\x00") || !strings.EqualFold(zone.AccountID, accountID) || seen[zone.ID] {
			return false
		}
		seen[zone.ID] = true
	}
	return true
}

func (a *Account) CachedZones(accountID string, page int, search string) DNSZonePage {
	search, err := NormalizeZoneSearch(search)
	if err != nil || page < 1 || page > DNSZonePageLimit || !validAccountIdentity(accountID) {
		return DNSZonePage{Items: []DNSZone{}, Page: page, PerPage: DNSZonePageSize, Stale: true, CacheMiss: true}
	}
	credential, revision, err := a.readDNSToken()
	if err != nil || credential.Token == "" {
		return DNSZonePage{Items: []DNSZone{}, Page: page, PerPage: DNSZonePageSize, Search: search, Stale: true, CacheMiss: true}
	}
	var cache dnsZoneCacheFile
	data, err := a.Store.Read(a.path("dns/zones.json"), dnsZoneCacheLimit)
	if err != nil || json.Unmarshal(data, &cache) != nil || cache.Schema != 1 {
		return DNSZonePage{Items: []DNSZone{}, Page: page, PerPage: DNSZonePageSize, Search: search, Stale: true, CacheMiss: true}
	}
	entry, ok := cache.Entries[zoneCacheKey(page, search)]
	if !ok || entry.Revision != revision || entry.TokenHash != tokenFingerprint(credential.Token) || !validCachedZonePage(entry.Page, page, search, accountID) {
		return DNSZonePage{Items: []DNSZone{}, Page: page, PerPage: DNSZonePageSize, Search: search, Stale: true, CacheMiss: true}
	}
	result := entry.Page
	result.Items = slices.Clone(entry.Page.Items)
	result.Stale = time.Since(result.CheckedAt) > dnsCacheMaxAge
	return result
}

func (a *Account) RefreshZones(ctx context.Context, accountID string, page int, search string) (DNSZonePage, error) {
	return a.refreshZones(ctx, accountID, page, search, 0)
}

func (a *Account) refreshZones(ctx context.Context, accountID string, page int, search string, maxAge time.Duration) (DNSZonePage, error) {
	started := time.Now()
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSZonePage{}, err
	}
	if credential.Token == "" {
		return DNSZonePage{}, ErrDNSNotConfigured
	}
	search, err = NormalizeZoneSearch(search)
	if err != nil || page < 1 || page > DNSZonePageLimit || !validAccountIdentity(accountID) {
		return DNSZonePage{}, ErrDNSInvalidSearch
	}
	cached := a.CachedZones(accountID, page, search)
	// Reuse a fresh page, including a refresh completed while waiting for the lock.
	if !cached.CacheMiss && !cached.Stale && (time.Since(cached.CheckedAt) < maxAge || !cached.CheckedAt.Before(started)) {
		return cached, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := a.fetchZones(ctx, credential.Token, accountID, page, search)
	if err != nil {
		return DNSZonePage{}, err
	}
	if err := a.saveZonePage(accountID, credential.Revision, tokenFingerprint(credential.Token), result); err != nil {
		return DNSZonePage{}, errLocalState
	}
	if credential.Source == "global" {
		credential.CheckedAt = result.CheckedAt
		if err := a.saveGlobalDNSState(credential); err != nil {
			return DNSZonePage{}, errLocalState
		}
	}
	return result, nil
}

func (a *Account) saveZonePage(accountID string, revision int64, tokenHash string, page DNSZonePage) error {
	path := a.path("dns/zones.json")
	cache := dnsZoneCacheFile{Schema: 1, Entries: map[string]dnsZoneCacheEntry{}}
	if data, err := a.Store.Read(path, dnsZoneCacheLimit); err == nil {
		var saved dnsZoneCacheFile
		if json.Unmarshal(data, &saved) == nil && saved.Schema == 1 && saved.Entries != nil {
			cache = saved
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !validAccountIdentity(accountID) || len(tokenHash) != 64 || !validCachedZonePage(page, page.Page, page.Search, accountID) {
		return ErrDNSInvalidResponse
	}
	page.Stale, page.CacheMiss = false, false
	cache.Entries[zoneCacheKey(page.Page, page.Search)] = dnsZoneCacheEntry{Revision: revision, TokenHash: tokenHash, Page: page}
	if len(cache.Entries) > dnsZoneCacheEntries {
		keys := make([]string, 0, len(cache.Entries))
		for key := range cache.Entries {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b string) int { return cache.Entries[a].Page.CheckedAt.Compare(cache.Entries[b].Page.CheckedAt) })
		for _, key := range keys[:len(keys)-dnsZoneCacheEntries] {
			delete(cache.Entries, key)
		}
	}
	return a.Store.WriteJSON(path, cache)
}
