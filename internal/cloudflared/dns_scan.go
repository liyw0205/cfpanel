package cloudflared

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

const DNSScanZoneLimit = DNSZonePageSize * DNSZonePageLimit
const DNSScanRequestLimit = 200
const dnsScanCandidateLimit = 1000
const dnsScanStatePath = "dns/scan.json"

var ErrDNSScanCursor = errors.New("DNS scan cursor expired or its identity changed; start a new scan")
var ErrDNSScanPartial = errors.New("DNS scan is partial; inspect coverage before continuing")

type dnsRateLimitError struct{ Delay time.Duration }

func (e *dnsRateLimitError) Error() string { return ErrDNSRateLimited.Error() }
func (e *dnsRateLimitError) Unwrap() error { return ErrDNSRateLimited }

type DNSScanRequest struct {
	Scope   string   `json:"scope"`
	ZoneIDs []string `json:"zoneIds,omitempty"`
	Cursor  string   `json:"cursor,omitempty"`
}

type DNSScanZone struct {
	Zone       DNSZone `json:"zone"`
	NextPage   int     `json:"nextPage"`
	TotalPages int     `json:"totalPages"`
	TotalCount int     `json:"totalCount"`
	Complete   bool    `json:"complete"`
}

type DNSScanResult struct {
	Scope           string               `json:"scope"`
	Complete        bool                 `json:"complete"`
	Partial         bool                 `json:"partial"`
	Reason          string               `json:"reason,omitempty"`
	Cursor          string               `json:"cursor,omitempty"`
	ExpiresAt       time.Time            `json:"expiresAt"`
	RetryAt         *time.Time           `json:"retryAt,omitempty"`
	Zones           []DNSScanZone        `json:"zones"`
	ZoneCount       int                  `json:"zoneCount"`
	CompletedZones  int                  `json:"completedZones"`
	Pages           int                  `json:"pages"`
	Candidates      int                  `json:"candidates"`
	Requests        int                  `json:"requests"`
	ZoneListingDone bool                 `json:"zoneListingDone"`
	Items           []TunnelDNSCandidate `json:"items"`
}

type dnsScanState struct {
	Schema    int           `json:"schema"`
	Root      string        `json:"root"`
	AccountID string        `json:"accountId"`
	TunnelID  string        `json:"tunnelId"`
	Revision  int64         `json:"revision"`
	TokenHash string        `json:"tokenHash"`
	ZonePage  int           `json:"zonePage"`
	ZonePages int           `json:"zonePages"`
	ZoneTotal int           `json:"zoneTotal"`
	Result    DNSScanResult `json:"result"`
}

func ValidateDNSScanRequest(request DNSScanRequest) error {
	if request.Cursor != "" {
		if !validDNSFingerprint(request.Cursor) || request.Scope != "" || len(request.ZoneIDs) != 0 {
			return ErrDNSScanCursor
		}
		return nil
	}
	if request.Scope == "all" {
		if len(request.ZoneIDs) != 0 {
			return ErrDNSInvalidSearch
		}
		return nil
	}
	if request.Scope != "selected" && request.Scope != "current" || len(request.ZoneIDs) == 0 || len(request.ZoneIDs) > DNSScanZoneLimit || request.Scope == "current" && len(request.ZoneIDs) != 1 {
		return ErrDNSInvalidSearch
	}
	seen := map[string]bool{}
	for _, id := range request.ZoneIDs {
		if !dnsZoneIDPattern.MatchString(id) || seen[id] {
			return ErrDNSInvalidSearch
		}
		seen[id] = true
	}
	return nil
}

func (a *Account) loadDNSScan(accountID, tunnelID, cursor string, credential DNSTokenCredential) (dnsScanState, error) {
	var state dnsScanState
	data, err := a.Store.Read(a.path(dnsScanStatePath), 2<<20)
	if err != nil {
		return state, ErrDNSScanCursor
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&state) != nil || decoder.Decode(new(any)) != io.EOF || state.Schema != 1 || state.Root != a.Root || state.AccountID != accountID || state.TunnelID != tunnelID || state.Revision != credential.Revision || state.TokenHash != tokenFingerprint(credential.Token) || cursor != "" && state.Result.Cursor != cursor || state.Result.Cursor != "" && !validDNSFingerprint(state.Result.Cursor) || !time.Now().Before(state.Result.ExpiresAt) || len(state.Result.Zones) > DNSScanZoneLimit || len(state.Result.Items) > dnsScanCandidateLimit {
		return dnsScanState{}, ErrDNSScanCursor
	}
	seen := map[string]bool{}
	for _, zone := range state.Result.Zones {
		name, err := NormalizeZoneSearch(zone.Zone.Name)
		if !dnsZoneIDPattern.MatchString(zone.Zone.ID) || seen[zone.Zone.ID] || zone.Zone.AccountID != accountID || name == "" || err != nil || name != zone.Zone.Name || zone.NextPage < 1 || zone.TotalPages < 0 || zone.TotalCount < 0 || zone.NextPage > max(1, zone.TotalPages)+1 {
			return dnsScanState{}, ErrDNSScanCursor
		}
		seen[zone.Zone.ID] = true
	}
	if state.ZonePage < 1 || state.ZonePage > DNSZonePageLimit+1 || state.Result.Scope != "current" && state.Result.Scope != "selected" && state.Result.Scope != "all" {
		return dnsScanState{}, ErrDNSScanCursor
	}
	if state.Result.Complete && (state.Result.Partial || state.Result.Cursor != "" || !state.Result.ZoneListingDone || slices.ContainsFunc(state.Result.Zones, func(zone DNSScanZone) bool { return !zone.Complete })) {
		return dnsScanState{}, ErrDNSScanCursor
	}
	return state, nil
}

func (a *Account) DNSScanStatus(accountID, tunnelID string) (DNSScanResult, error) {
	// Store writes are atomic; status polling must not wait for a running scan's lock.
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSScanResult{}, err
	}
	state, err := a.loadDNSScan(accountID, tunnelID, "", credential)
	return state.Result, err
}

// ScanTunnelDNS persists only the current result batch and bounded page positions.
// A new scan replaces the previous cursor for this profile; no cursor is a credential.
func (a *Account) ScanTunnelDNS(ctx context.Context, accountID, tunnelID string, request DNSScanRequest, progress func(DNSScanResult) error) (DNSScanResult, error) {
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	if err := ValidateDNSScanRequest(request); err != nil {
		return DNSScanResult{}, err
	}
	if !validAccountIdentity(accountID) || !ValidUUID(tunnelID) {
		return DNSScanResult{}, ErrDNSIdentity
	}
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSScanResult{}, err
	}
	if credential.Token == "" {
		return DNSScanResult{}, ErrDNSNotConfigured
	}
	state := dnsScanState{Schema: 1, Root: a.Root, AccountID: accountID, TunnelID: tunnelID, Revision: credential.Revision, TokenHash: tokenFingerprint(credential.Token), ZonePage: 1,
		Result: DNSScanResult{Scope: request.Scope, Partial: true, ExpiresAt: time.Now().UTC().Add(30 * time.Minute), Zones: []DNSScanZone{}, Items: []TunnelDNSCandidate{}}}
	if request.Cursor != "" {
		state, err = a.loadDNSScan(accountID, tunnelID, request.Cursor, credential)
		if err != nil {
			return DNSScanResult{}, err
		}
		if state.Result.RetryAt != nil && time.Now().Before(*state.Result.RetryAt) {
			return state.Result, ErrDNSRateLimited
		}
		state.Result.Items = []TunnelDNSCandidate{}
		state.Result.Requests, state.Result.Reason, state.Result.RetryAt = 0, "", nil
	} else if request.Scope != "all" {
		state.Result.ZoneListingDone = true
		for _, id := range request.ZoneIDs {
			zone, ok := a.cachedZoneForToken(accountID, id, credential)
			if !ok {
				return DNSScanResult{}, ErrDNSZoneNotFound
			}
			state.Result.Zones = append(state.Result.Zones, DNSScanZone{Zone: zone, NextPage: 1})
		}
	}
	state.Result.Cursor = store.Secret()
	state.Result.Complete, state.Result.Partial = false, true
	deadline := time.Now().Add(10 * time.Minute)
	if state.Result.ExpiresAt.Before(deadline) {
		deadline = state.Result.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	checkpoint := func() error {
		state.Result.ZoneCount = len(state.Result.Zones)
		state.Result.CompletedZones = 0
		for _, zone := range state.Result.Zones {
			if zone.Complete {
				state.Result.CompletedZones++
			}
		}
		if err := a.Store.WriteJSON(a.path(dnsScanStatePath), state); err != nil {
			return errLocalState
		}
		if progress != nil {
			return progress(state.Result)
		}
		return nil
	}
	finish := func(reason string, cause error, resumable bool) (DNSScanResult, error) {
		if reason == "interrupted" && ctx.Err() != nil {
			cause = ctx.Err()
		}
		state.Result.Reason = reason
		state.Result.Complete = reason == ""
		state.Result.Partial = !state.Result.Complete
		if !resumable {
			state.Result.Cursor = ""
		}
		if err := checkpoint(); err != nil {
			state.Result.Complete, state.Result.Partial, state.Result.Cursor, state.Result.Reason = false, true, "", "local_state_failed"
			return state.Result, err
		}
		return state.Result, cause
	}
	if err := checkpoint(); err != nil {
		return state.Result, err
	}
	// The token lock prevents supported mutations during a run. Recheck the persisted
	// identity too, so a changed credential cannot validate a completed result.
	identityCurrent := func() bool {
		current, _, err := a.readDNSToken()
		return err == nil && current.Revision == credential.Revision && tokenFingerprint(current.Token) == state.TokenHash
	}
	handleError := func(err error) (string, bool) {
		if ctx.Err() != nil {
			return "interrupted", true
		}
		if errors.Is(err, ErrDNSIdentity) || errors.Is(err, ErrDNSUnauthorized) || errors.Is(err, ErrDNSForbidden) {
			return "identity_or_permission_changed", false
		}
		if errors.Is(err, ErrDNSRateLimited) {
			return "rate_limited", true
		}
		return "upstream_failed", true
	}
	waitRateLimit := func(err error) bool {
		var limited *dnsRateLimitError
		if !errors.As(err, &limited) {
			return false
		}
		retryAt := time.Now().UTC().Add(limited.Delay)
		state.Result.RetryAt = &retryAt
		deadline, _ := ctx.Deadline()
		if limited.Delay > 30*time.Second || retryAt.After(deadline) || state.Result.Requests >= DNSScanRequestLimit {
			return false
		}
		if checkpoint() != nil {
			return false
		}
		timer := time.NewTimer(limited.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			state.Result.RetryAt = nil
			return true
		}
	}
	// List all accessible zones only for the explicit all scope, using this run's token.
	for !state.Result.ZoneListingDone {
		if ctx.Err() != nil {
			return finish("interrupted", ctx.Err(), true)
		}
		if state.Result.Requests >= DNSScanRequestLimit {
			return finish("request_limit", ErrDNSScanPartial, true)
		}
		state.Result.Requests++
		page, err := a.fetchZones(ctx, credential.Token, accountID, state.ZonePage, "")
		if err != nil {
			if waitRateLimit(err) {
				continue
			}
			reason, resumable := handleError(err)
			return finish(reason, err, resumable)
		}
		if page.Truncated {
			return finish("zone_listing_limit", ErrDNSScanPartial, false)
		}
		if state.ZonePage > 1 && (page.TotalPages != state.ZonePages || page.TotalCount != state.ZoneTotal) {
			return finish("pagination_changed", ErrDNSScanPartial, false)
		}
		state.ZonePages, state.ZoneTotal = page.TotalPages, page.TotalCount
		for _, zone := range page.Items {
			if slices.ContainsFunc(state.Result.Zones, func(existing DNSScanZone) bool { return existing.Zone.ID == zone.ID }) {
				return finish("pagination_changed", ErrDNSScanPartial, false)
			}
			state.Result.Zones = append(state.Result.Zones, DNSScanZone{Zone: zone, NextPage: 1})
		}
		state.ZonePage++
		state.Result.ZoneListingDone = state.ZonePage > max(1, page.TotalPages)
		if state.Result.ZoneListingDone && len(state.Result.Zones) != state.ZoneTotal {
			return finish("pagination_changed", ErrDNSScanPartial, false)
		}
		if err := checkpoint(); err != nil {
			return state.Result, err
		}
	}
	verified := map[string]bool{}
	for {
		if !identityCurrent() {
			return finish("identity_changed", ErrDNSScanCursor, false)
		}
		if ctx.Err() != nil {
			return finish("interrupted", ctx.Err(), true)
		}
		if state.Result.CompletedZones == len(state.Result.Zones) {
			return finish("", nil, false)
		}
		if state.Result.Requests >= DNSScanRequestLimit {
			return finish("request_limit", ErrDNSScanPartial, true)
		}
		if len(state.Result.Items) > dnsScanCandidateLimit-3*DNSRecordPageSize {
			return finish("result_limit", ErrDNSScanPartial, true)
		}
		type pageResult struct {
			index  int
			page   DNSRecordPage
			verify bool
			err    error
		}
		results := make(chan pageResult, 3)
		count := 0
		for index, zone := range state.Result.Zones {
			if zone.Complete {
				continue
			}
			if count == 3 || state.Result.Requests == DNSScanRequestLimit {
				break
			}
			count++
			state.Result.Requests++
			verify := !verified[zone.Zone.ID]
			go func(index int, zone DNSScanZone, verify bool) {
				requestCtx, stop := context.WithTimeout(ctx, 15*time.Second)
				defer stop()
				result := pageResult{index: index, verify: verify}
				if verify {
					result.err = a.verifyDNSScanZone(requestCtx, credential.Token, accountID, zone.Zone)
				} else {
					result.page, result.err = a.fetchRecordPage(requestCtx, credential.Token, accountID, zone.Zone, zone.NextPage, "", "CNAME", 0)
				}
				results <- result
			}(index, zone, verify)
		}
		var firstErr error
		invalidPage := false
		for range count {
			result := <-results
			if result.err != nil {
				var previousLimit, nextLimit *dnsRateLimitError
				if errors.As(firstErr, &previousLimit) && errors.As(result.err, &nextLimit) {
					if nextLimit.Delay > previousLimit.Delay {
						firstErr = result.err
					}
				} else if firstErr == nil || errors.Is(firstErr, ErrDNSRateLimited) {
					firstErr = result.err
				}
				continue
			}
			zone := &state.Result.Zones[result.index]
			if result.verify {
				verified[zone.Zone.ID] = true
				continue
			}
			page := result.page
			expectedCount := min(DNSRecordPageSize, max(0, page.TotalCount-(zone.NextPage-1)*DNSRecordPageSize))
			if page.TotalPages != (page.TotalCount+DNSRecordPageSize-1)/DNSRecordPageSize && !(page.TotalCount == 0 && page.TotalPages == 1) || len(page.Items) != expectedCount || zone.NextPage > 1 && (page.TotalPages != zone.TotalPages || page.TotalCount != zone.TotalCount) {
				invalidPage = true
				continue
			}
			zone.TotalPages, zone.TotalCount = page.TotalPages, page.TotalCount
			zone.NextPage++
			zone.Complete = zone.NextPage > max(1, zone.TotalPages)
			state.Result.Pages++
			for _, record := range page.Items {
				if strings.EqualFold(strings.TrimSuffix(record.Content, "."), tunnelID+".cfargotunnel.com") {
					state.Result.Items = append(state.Result.Items, TunnelDNSCandidate{AccountID: accountID, ZoneID: zone.Zone.ID, ZoneName: zone.Zone.Name, RecordID: record.ID, Name: record.Name, Type: record.Type, Target: record.Content, Proxied: record.Proxied, CheckedAt: page.CheckedAt})
					state.Result.Candidates++
				}
			}
		}
		if invalidPage {
			return finish("pagination_changed", ErrDNSScanPartial, false)
		}
		if firstErr != nil {
			if waitRateLimit(firstErr) {
				continue
			}
			reason, resumable := handleError(firstErr)
			return finish(reason, firstErr, resumable)
		}
		if err := checkpoint(); err != nil {
			return state.Result, err
		}
	}
}

func (a *Account) verifyDNSScanZone(ctx context.Context, token, accountID string, zone DNSZone) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dnsAPIURL("/zones/"+zone.ID, url.Values{}), nil)
	if err != nil {
		return ErrDNSInvalidSearch
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	var response struct {
		Success bool `json:"success"`
		Result  struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Account struct {
				ID string `json:"id"`
			} `json:"account"`
		} `json:"result"`
	}
	if err := a.doDNSJSON(request, &response); err != nil {
		return err
	}
	if !response.Success || response.Result.ID != zone.ID || response.Result.Name != zone.Name || !strings.EqualFold(response.Result.Account.ID, accountID) {
		return ErrDNSIdentity
	}
	return nil
}
