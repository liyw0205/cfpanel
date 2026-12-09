package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const DNSRecordPageSize = 50
const DNSRecordPageLimit = 100
const DNSTunnelScanZoneLimit = 3
const DNSTunnelScanPageLimit = 20
const dnsRecordCacheLimit = 4 << 20
const dnsRecordCacheEntries = 16

var dnsRecordTypePattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,15}$`)

var supportedDNSRecordTypes = map[string]bool{
	"A": true, "AAAA": true, "CAA": true, "CERT": true, "CNAME": true,
	"DNSKEY": true, "DS": true, "HTTPS": true, "LOC": true, "MX": true,
	"NAPTR": true, "NS": true, "PTR": true, "SMIMEA": true, "SRV": true,
	"SSHFP": true, "SVCB": true, "TLSA": true, "TXT": true, "URI": true,
}

type DNSRecord struct {
	ID                string          `json:"id"`
	Type              string          `json:"type"`
	Name              string          `json:"name"`
	Content           string          `json:"content"`
	Data              json.RawMessage `json:"data,omitempty"`
	Settings          json.RawMessage `json:"settings,omitempty"`
	Meta              json.RawMessage `json:"meta,omitempty"`
	Extra             json.RawMessage `json:"extra,omitempty"`
	OpaqueFingerprint string          `json:"opaqueFingerprint,omitempty"`
	Comment           *string         `json:"comment,omitempty"`
	Tags              []string        `json:"tags,omitempty"`
	TTL               int             `json:"ttl"`
	Proxied           bool            `json:"proxied"`
	Proxiable         *bool           `json:"proxiable,omitempty"`
	Priority          *int            `json:"priority,omitempty"`
	Fingerprint       string          `json:"fingerprint,omitempty"`
	ModifiedOn        string          `json:"modifiedOn,omitempty"`
	ReadOnly          bool            `json:"readOnly,omitempty"`
	ReadOnlyReason    string          `json:"readOnlyReason,omitempty"`
}

type DNSRecordPage struct {
	Items      []DNSRecord `json:"items"`
	ZoneID     string      `json:"zoneId"`
	ZoneName   string      `json:"zoneName"`
	AccountID  string      `json:"accountId"`
	Page       int         `json:"page"`
	PerPage    int         `json:"perPage"`
	TotalPages int         `json:"totalPages"`
	TotalCount int         `json:"totalCount"`
	Search     string      `json:"search,omitempty"`
	Type       string      `json:"type,omitempty"`
	CheckedAt  time.Time   `json:"checkedAt"`
	Stale      bool        `json:"stale"`
	CacheMiss  bool        `json:"cacheMiss,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
}

type TunnelDNSCandidate struct {
	AccountID string    `json:"accountId"`
	ZoneID    string    `json:"zoneId"`
	ZoneName  string    `json:"zoneName"`
	RecordID  string    `json:"recordId"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Target    string    `json:"target"`
	Proxied   bool      `json:"proxied"`
	CheckedAt time.Time `json:"checkedAt"`
}

type dnsRecordCacheEntry struct {
	Revision  int64         `json:"revision"`
	TokenHash string        `json:"tokenHash"`
	Page      DNSRecordPage `json:"page"`
}

type dnsRecordCacheFile struct {
	Schema  int                            `json:"schema"`
	Entries map[string]dnsRecordCacheEntry `json:"entries"`
}

func NormalizeDNSRecordType(recordType string) (string, error) {
	recordType = strings.ToUpper(strings.TrimSpace(recordType))
	if recordType == "" {
		return "", nil
	}
	if !dnsRecordTypePattern.MatchString(recordType) || !supportedDNSRecordTypes[recordType] {
		return "", ErrDNSInvalidSearch
	}
	return recordType, nil
}

func NormalizeDNSRecordSearch(name, zoneName string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", nil
	}
	wildcard := strings.HasPrefix(name, "*.")
	if wildcard {
		name = strings.TrimPrefix(name, "*.")
	}
	if len(name) > 253 || strings.HasSuffix(name, ".") {
		return "", ErrDNSInvalidSearch
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrDNSInvalidSearch
		}
		for _, char := range label {
			if char < 'a' || char > 'z' {
				if char < '0' || char > '9' {
					if char != '-' && char != '_' {
						return "", ErrDNSInvalidSearch
					}
				}
			}
		}
	}
	normalized := name
	if normalized != zoneName && !strings.HasSuffix(normalized, "."+zoneName) {
		return "", ErrDNSInvalidSearch
	}
	if wildcard {
		return "*." + normalized, nil
	}
	return normalized, nil
}

func normalizeDNSRecordName(name, zoneName string) (string, error) {
	return NormalizeDNSRecordSearch(name, zoneName)
}

func dnsRecordCacheKey(zoneID string, page int, recordType, search string) string {
	return fmt.Sprintf("%s:%d:%s:%s", zoneID, page, recordType, search)
}

func validDNSRecordPage(page DNSRecordPage, zone DNSZone, accountID string, expectedPage int, search, recordType string) bool {
	if page.ZoneID != zone.ID || page.ZoneName != zone.Name || !strings.EqualFold(page.AccountID, accountID) || page.Page != expectedPage || page.Page < 1 || page.Page > DNSRecordPageLimit || page.PerPage != DNSRecordPageSize || page.Search != search || page.Type != recordType || page.CheckedAt.IsZero() || page.TotalPages < 0 || page.TotalPages > DNSRecordPageLimit || page.TotalCount < len(page.Items) || len(page.Items) > DNSRecordPageSize {
		return false
	}
	seen := map[string]bool{}
	for _, record := range page.Items {
		recordName, err := normalizeDNSRecordName(record.Name, zone.Name)
		if err != nil || record.Name == "" || !dnsZoneIDPattern.MatchString(record.ID) || recordName != record.Name || !dnsRecordTypePattern.MatchString(record.Type) || len(record.Content) > dnsContentLimit(record.Type) || strings.ContainsRune(record.Content, '\x00') || !validOptionalDNSJSON(record.Data) || !validOptionalDNSJSON(record.Settings) || !validOptionalDNSJSON(record.Meta) || !validOptionalDNSJSON(record.Extra) || len(record.OpaqueFingerprint) > 64 || len(record.OpaqueFingerprint) > 0 && !validDNSFingerprint(record.OpaqueFingerprint) || record.TTL < 1 || record.TTL > 86400 || seen[record.ID] || record.Priority != nil && (*record.Priority < 0 || *record.Priority > 65535) || record.Fingerprint != "" && record.Fingerprint != DNSRecordFingerprint(record) {
			return false
		}
		if recordType != "" && record.Type != recordType {
			return false
		}
		seen[record.ID] = true
	}
	return true
}

func (a *Account) cachedZoneForToken(accountID, zoneID string, credential DNSTokenCredential) (DNSZone, bool) {
	if !dnsZoneIDPattern.MatchString(zoneID) || !validAccountIdentity(accountID) {
		return DNSZone{}, false
	}
	data, err := a.Store.Read(a.path("dns/zones.json"), dnsZoneCacheLimit)
	if err != nil {
		return DNSZone{}, false
	}
	var cache dnsZoneCacheFile
	if json.Unmarshal(data, &cache) != nil || cache.Schema != 1 || cache.Entries == nil {
		return DNSZone{}, false
	}
	for _, entry := range cache.Entries {
		if entry.Revision != credential.Revision || entry.TokenHash != tokenFingerprint(credential.Token) || !validCachedZonePage(entry.Page, entry.Page.Page, entry.Page.Search, accountID) {
			continue
		}
		for _, zone := range entry.Page.Items {
			if zone.ID == strings.ToLower(zoneID) && strings.EqualFold(zone.AccountID, accountID) {
				return zone, true
			}
		}
	}
	return DNSZone{}, false
}

func (a *Account) CachedRecords(accountID, zoneID string, page int, search, recordType string) (DNSRecordPage, error) {
	empty := DNSRecordPage{Items: []DNSRecord{}, ZoneID: zoneID, AccountID: accountID, Page: page, PerPage: DNSRecordPageSize, Stale: true, CacheMiss: true}
	credential, _, err := a.readDNSToken()
	if err != nil || credential.Token == "" {
		return empty, nil
	}
	zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
	if !ok {
		return empty, ErrDNSZoneNotFound
	}
	search, err = NormalizeDNSRecordSearch(search, zone.Name)
	if err != nil {
		return empty, err
	}
	recordType, err = NormalizeDNSRecordType(recordType)
	if err != nil || page < 1 || page > DNSRecordPageLimit {
		return empty, ErrDNSInvalidSearch
	}
	data, err := a.Store.Read(a.path("dns/records.json"), dnsRecordCacheLimit)
	if err != nil {
		return empty, nil
	}
	var cache dnsRecordCacheFile
	if json.Unmarshal(data, &cache) != nil || cache.Schema != 1 || cache.Entries == nil {
		return empty, nil
	}
	key := dnsRecordCacheKey(zone.ID, page, recordType, search)
	entry, found := cache.Entries[key]
	if !found || entry.Revision != credential.Revision || entry.TokenHash != tokenFingerprint(credential.Token) || !validDNSRecordPage(entry.Page, zone, accountID, page, search, recordType) {
		return DNSRecordPage{Items: []DNSRecord{}, ZoneID: zone.ID, ZoneName: zone.Name, AccountID: accountID, Page: page, PerPage: DNSRecordPageSize, Search: search, Type: recordType, Stale: true, CacheMiss: true}, nil
	}
	result := entry.Page
	result.Items = slices.Clone(entry.Page.Items)
	for index := range result.Items {
		result.Items[index].Fingerprint = DNSRecordFingerprint(result.Items[index])
	}
	result.Stale = time.Since(result.CheckedAt) > dnsCacheMaxAge
	if intents, intentErr := a.readDNSWriteIntents(); intentErr != nil {
		result.Stale = true
	} else {
		for _, intent := range intents.Items {
			if intent.ZoneID == zone.ID {
				result.Stale = true
				break
			}
		}
	}
	return result, nil
}

func (a *Account) RefreshRecords(ctx context.Context, accountID, zoneID string, page int, search, recordType string) (DNSRecordPage, error) {
	return a.refreshRecords(ctx, accountID, zoneID, page, search, recordType, 0)
}

func (a *Account) refreshRecords(ctx context.Context, accountID, zoneID string, page int, search, recordType string, maxAge time.Duration) (DNSRecordPage, error) {
	started := time.Now()
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSRecordPage{}, err
	}
	if credential.Token == "" {
		return DNSRecordPage{}, ErrDNSNotConfigured
	}
	zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
	if !ok {
		return DNSRecordPage{}, ErrDNSZoneNotFound
	}
	search, err = NormalizeDNSRecordSearch(search, zone.Name)
	if err != nil {
		return DNSRecordPage{}, err
	}
	recordType, err = NormalizeDNSRecordType(recordType)
	if err != nil {
		return DNSRecordPage{}, err
	}
	if page < 1 || page > DNSRecordPageLimit {
		return DNSRecordPage{}, ErrDNSInvalidSearch
	}
	cached, err := a.CachedRecords(accountID, zoneID, page, search, recordType)
	if err != nil {
		return DNSRecordPage{}, err
	}
	if !cached.CacheMiss && !cached.Stale && (time.Since(cached.CheckedAt) < maxAge || !cached.CheckedAt.Before(started)) {
		return cached, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := a.fetchRecords(ctx, credential.Token, accountID, zone, page, search, recordType)
	if err != nil {
		return DNSRecordPage{}, err
	}
	if err := a.saveRecordPage(credential, result); err != nil {
		return DNSRecordPage{}, errLocalState
	}
	return result, nil
}

// DiscoverTunnelDNS scans explicitly selected zones. A partial scan is an error so callers
// never use an incomplete page set to conclude that a record is absent.
func (a *Account) DiscoverTunnelDNS(ctx context.Context, accountID, tunnelID string, zoneIDs []string) ([]TunnelDNSCandidate, error) {
	if !ValidUUID(tunnelID) || !validAccountIdentity(accountID) || len(zoneIDs) == 0 || len(zoneIDs) > DNSTunnelScanZoneLimit {
		return nil, ErrDNSInvalidSearch
	}
	seen := make(map[string]bool, len(zoneIDs))
	for _, zoneID := range zoneIDs {
		if !dnsZoneIDPattern.MatchString(zoneID) || seen[zoneID] {
			return nil, ErrDNSInvalidSearch
		}
		seen[zoneID] = true
	}

	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return nil, err
	}
	if credential.Token == "" {
		return nil, ErrDNSNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	type zoneResult struct {
		items []TunnelDNSCandidate
		err   error
	}
	results := make(chan zoneResult, len(zoneIDs))
	for _, zoneID := range zoneIDs {
		zoneID := zoneID
		go func() {
			zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
			if !ok {
				results <- zoneResult{err: ErrDNSZoneNotFound}
				return
			}
			items, scanErr := a.scanTunnelDNSZone(ctx, credential.Token, accountID, tunnelID, zone)
			results <- zoneResult{items: items, err: scanErr}
		}()
	}

	var candidates []TunnelDNSCandidate
	var firstErr error
	for range zoneIDs {
		result := <-results
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
		candidates = append(candidates, result.items...)
	}
	if firstErr != nil {
		return nil, firstErr
	}
	slices.SortFunc(candidates, func(left, right TunnelDNSCandidate) int {
		if order := strings.Compare(left.Name, right.Name); order != 0 {
			return order
		}
		if order := strings.Compare(left.ZoneID, right.ZoneID); order != 0 {
			return order
		}
		return strings.Compare(left.RecordID, right.RecordID)
	})
	return candidates, nil
}

func (a *Account) scanTunnelDNSZone(ctx context.Context, token, accountID, tunnelID string, zone DNSZone) ([]TunnelDNSCandidate, error) {
	first, err := a.fetchRecords(ctx, token, accountID, zone, 1, "", "CNAME")
	if err != nil {
		return nil, err
	}
	if first.TotalPages > DNSTunnelScanPageLimit || first.Truncated {
		return nil, ErrDNSTunnelScanLimit
	}
	pageCount := first.TotalPages
	if pageCount < 1 {
		pageCount = 1
	}
	candidates := make([]TunnelDNSCandidate, 0)
	for pageNumber := 1; pageNumber <= pageCount; pageNumber++ {
		page := first
		if pageNumber > 1 {
			page, err = a.fetchRecords(ctx, token, accountID, zone, pageNumber, "", "CNAME")
			if err != nil {
				return nil, err
			}
			if page.TotalPages != first.TotalPages || page.Truncated {
				return nil, ErrDNSTunnelScanLimit
			}
		}
		for _, record := range page.Items {
			if record.Type != "CNAME" || !strings.EqualFold(strings.TrimSuffix(record.Content, "."), tunnelID+".cfargotunnel.com") {
				continue
			}
			candidates = append(candidates, TunnelDNSCandidate{
				AccountID: accountID,
				ZoneID:    zone.ID, ZoneName: zone.Name, RecordID: record.ID,
				Name: record.Name, Type: record.Type, Target: record.Content,
				Proxied: record.Proxied, CheckedAt: page.CheckedAt,
			})
		}
	}
	return candidates, nil
}

func (a *Account) VerifyTunnelDNSRecord(ctx context.Context, accountID, tunnelID, zoneID, recordID string) (TunnelDNSCandidate, error) {
	if !ValidUUID(tunnelID) || !validAccountIdentity(accountID) || !dnsZoneIDPattern.MatchString(zoneID) || !dnsZoneIDPattern.MatchString(recordID) {
		return TunnelDNSCandidate{}, ErrDNSInvalidSearch
	}
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return TunnelDNSCandidate{}, err
	}
	if credential.Token == "" {
		return TunnelDNSCandidate{}, ErrDNSNotConfigured
	}
	zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
	if !ok {
		state, scanErr := a.loadDNSScan(accountID, tunnelID, "", credential)
		if scanErr == nil {
			for _, scanned := range state.Result.Zones {
				if scanned.Zone.ID == zoneID && scanned.NextPage > 1 {
					zone, ok = scanned.Zone, true
					break
				}
			}
		}
		if !ok {
			return TunnelDNSCandidate{}, ErrDNSZoneNotFound
		}
		if err := a.verifyDNSScanZone(ctx, credential.Token, accountID, zone); err != nil {
			return TunnelDNSCandidate{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	record, _, err := a.fetchRecord(ctx, credential.Token, zone, recordID)
	if err != nil {
		return TunnelDNSCandidate{}, err
	}
	if record.Type != "CNAME" || !strings.EqualFold(strings.TrimSuffix(record.Content, "."), tunnelID+".cfargotunnel.com") {
		return TunnelDNSCandidate{}, ErrDNSWriteConflict
	}
	return TunnelDNSCandidate{
		AccountID: accountID, ZoneID: zone.ID, ZoneName: zone.Name,
		RecordID: record.ID, Name: record.Name, Type: record.Type,
		Target: record.Content, Proxied: record.Proxied, CheckedAt: time.Now().UTC(),
	}, nil
}

func (a *Account) fetchRecords(ctx context.Context, token, accountID string, zone DNSZone, page int, search, recordType string) (DNSRecordPage, error) {
	return a.fetchRecordPage(ctx, token, accountID, zone, page, search, recordType, DNSRecordPageLimit)
}

func (a *Account) fetchRecordPage(ctx context.Context, token, accountID string, zone DNSZone, page int, search, recordType string, pageLimit int) (DNSRecordPage, error) {
	query := url.Values{
		"page":     []string{fmt.Sprint(page)},
		"per_page": []string{fmt.Sprint(DNSRecordPageSize)},
	}
	if search != "" {
		query.Set("name", search)
	}
	if recordType != "" {
		query.Set("type", recordType)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dnsAPIURL("/zones/"+zone.ID+"/dns_records", query), nil)
	if err != nil {
		return DNSRecordPage{}, ErrDNSInvalidResponse
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	var response struct {
		Success bool           `json:"success"`
		Result  []dnsAPIRecord `json:"result"`
		Info    struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			TotalPages int `json:"total_pages"`
			TotalCount int `json:"total_count"`
		} `json:"result_info"`
	}
	if err := a.doDNSJSON(request, &response); err != nil {
		return DNSRecordPage{}, err
	}
	if !response.Success || response.Result == nil || len(response.Result) > DNSRecordPageSize || response.Info.Page != page || response.Info.PerPage != DNSRecordPageSize || response.Info.TotalPages < 0 || response.Info.TotalCount < len(response.Result) {
		return DNSRecordPage{}, ErrDNSInvalidResponse
	}
	items := make([]DNSRecord, 0, len(response.Result))
	seen := map[string]bool{}
	for _, item := range response.Result {
		actualType := strings.ToUpper(item.Type)
		recordName, nameErr := normalizeDNSRecordName(item.Name, zone.Name)
		if !dnsZoneIDPattern.MatchString(item.ID) || !dnsRecordTypePattern.MatchString(actualType) || actualType != item.Type || recordType != "" && actualType != recordType || nameErr != nil || item.Name == "" || recordName != strings.ToLower(item.Name) || len(item.Content) > dnsContentLimit(item.Type) || strings.ContainsRune(item.Content, '\x00') || item.TTL < 1 || item.TTL > 86400 || seen[item.ID] || item.Priority != nil && (*item.Priority < 0 || *item.Priority > 65535) {
			return DNSRecordPage{}, ErrDNSInvalidResponse
		}
		seen[item.ID] = true
		record, err := normalizeDNSAPIRecord(item, zone)
		if err != nil {
			return DNSRecordPage{}, err
		}
		items = append(items, record)
	}
	truncated := pageLimit > 0 && response.Info.TotalPages > pageLimit
	totalPages := response.Info.TotalPages
	if truncated {
		totalPages = pageLimit
	}
	return DNSRecordPage{Items: items, ZoneID: zone.ID, ZoneName: zone.Name, AccountID: accountID, Page: page, PerPage: DNSRecordPageSize, TotalPages: totalPages, TotalCount: response.Info.TotalCount, Search: search, Type: recordType, CheckedAt: time.Now().UTC(), Truncated: truncated}, nil
}

func (a *Account) saveRecordPage(credential DNSTokenCredential, page DNSRecordPage) error {
	path := a.path("dns/records.json")
	cache := dnsRecordCacheFile{Schema: 1, Entries: map[string]dnsRecordCacheEntry{}}
	if data, err := a.Store.Read(path, dnsRecordCacheLimit); err == nil {
		var saved dnsRecordCacheFile
		if json.Unmarshal(data, &saved) == nil && saved.Schema == 1 && saved.Entries != nil {
			cache = saved
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	zone := DNSZone{ID: page.ZoneID, Name: page.ZoneName, AccountID: page.AccountID}
	if !validDNSRecordPage(page, zone, page.AccountID, page.Page, page.Search, page.Type) {
		return ErrDNSInvalidResponse
	}
	page.Stale, page.CacheMiss = false, false
	cache.Entries[dnsRecordCacheKey(page.ZoneID, page.Page, page.Type, page.Search)] = dnsRecordCacheEntry{Revision: credential.Revision, TokenHash: tokenFingerprint(credential.Token), Page: page}
	if len(cache.Entries) > dnsRecordCacheEntries {
		keys := make([]string, 0, len(cache.Entries))
		for key := range cache.Entries {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b string) int { return cache.Entries[a].Page.CheckedAt.Compare(cache.Entries[b].Page.CheckedAt) })
		for _, key := range keys[:len(keys)-dnsRecordCacheEntries] {
			delete(cache.Entries, key)
		}
	}
	return a.Store.WriteJSON(path, cache)
}
