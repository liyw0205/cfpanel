package cloudflared

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

const dnsWriteIntentPath = "dns-write-intents.json"
const dnsWriteIntentLimit = 4
const dnsWriteIntentFileLimit = 64 << 10

var dnsWriteTaskIDPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)
var dnsRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

var (
	ErrDNSWriteRejected       = errors.New("Cloudflare rejected the DNS write request")
	ErrDNSWriteForbidden      = errors.New("DNS API token cannot edit records in this zone")
	ErrDNSWriteConflict       = errors.New("DNS record changed since it was read")
	ErrDNSRecordExists        = errors.New("an identical DNS record already exists")
	ErrDNSWriteReviewRequired = errors.New("a previous DNS write needs verification before another write")
	ErrDNSWriteUncertain      = errors.New("DNS write result is uncertain; verify the remote record before retrying")
	ErrDNSRecordNotFound      = errors.New("DNS record was not found in the selected zone")
	ErrDNSWriteUnsupported    = errors.New("DNS record type or fields are not supported for editing")
)

type DNSRecordInput struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Proxied  bool   `json:"proxied"`
	Priority *int   `json:"priority,omitempty"`
}

type DNSRecordWriteRequest struct {
	Input               DNSRecordInput `json:"input"`
	ExpectedFingerprint string         `json:"expectedFingerprint,omitempty"`
	Page                int            `json:"page"`
	Search              string         `json:"search,omitempty"`
	Type                string         `json:"filterType,omitempty"`
	Confirm             bool           `json:"confirm,omitempty"`
}

type DNSPendingWrite struct {
	ID        string    `json:"id"`
	Operation string    `json:"operation"`
	ZoneID    string    `json:"zoneId"`
	RecordID  string    `json:"recordId,omitempty"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"createdAt"`
	State     string    `json:"state"`
}

type dnsWriteIntent struct {
	ID                  string          `json:"id"`
	AccountID           string          `json:"accountId"`
	ZoneID              string          `json:"zoneId"`
	ZoneName            string          `json:"zoneName"`
	Operation           string          `json:"operation"`
	RecordID            string          `json:"recordId,omitempty"`
	Name                string          `json:"name"`
	RecordType          string          `json:"type"`
	PreviousName        string          `json:"previousName,omitempty"`
	ExpectedFingerprint string          `json:"expectedFingerprint,omitempty"`
	Desired             *DNSRecordInput `json:"desired,omitempty"`
	CreatedAt           time.Time       `json:"createdAt"`
	State               string          `json:"state"`
}

type dnsWriteIntentFile struct {
	Schema int              `json:"schema"`
	Items  []dnsWriteIntent `json:"items"`
}

type dnsAPIRecord struct {
	ID         string                     `json:"id"`
	Type       string                     `json:"type"`
	Name       string                     `json:"name"`
	Content    string                     `json:"content"`
	TTL        int                        `json:"ttl"`
	Proxied    bool                       `json:"proxied"`
	Priority   *int                       `json:"priority"`
	ModifiedOn string                     `json:"modified_on"`
	Settings   map[string]json.RawMessage `json:"settings"`
}

func NormalizeDNSRecordNameInput(name, zoneName string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	zoneName = strings.ToLower(strings.TrimSpace(zoneName))
	if name == "@" {
		return zoneName, nil
	}
	wildcard := strings.HasPrefix(name, "*.")
	if wildcard {
		name = strings.TrimPrefix(name, "*.")
	}
	if strings.HasSuffix(name, ".") {
		name = strings.TrimSuffix(name, ".")
		if strings.HasSuffix(name, ".") || name != zoneName && !strings.HasSuffix(name, "."+zoneName) {
			return "", ErrDNSInvalidSearch
		}
	}
	if name == "" {
		return "", ErrDNSInvalidSearch
	}
	if name != zoneName && !strings.HasSuffix(name, "."+zoneName) {
		name += "." + zoneName
	}
	if wildcard {
		name = "*." + name
	}
	return NormalizeDNSRecordSearch(name, zoneName)
}

func NormalizeTunnelDNSNameInput(name, zoneName string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	zoneName = strings.ToLower(strings.TrimSpace(zoneName))
	candidate := strings.TrimPrefix(name, "*.")
	candidate = strings.TrimSuffix(candidate, ".")
	if strings.Contains(candidate, ".") && candidate != zoneName && !strings.HasSuffix(candidate, "."+zoneName) {
		return "", ErrDNSInvalidSearch
	}
	return NormalizeDNSRecordNameInput(name, zoneName)
}

func NormalizeDNSRecordInput(input DNSRecordInput, zoneName string) (DNSRecordInput, error) {
	input.Type = strings.ToUpper(strings.TrimSpace(input.Type))
	if input.Type != "A" && input.Type != "AAAA" && input.Type != "CNAME" && input.Type != "TXT" && input.Type != "MX" {
		return DNSRecordInput{}, ErrDNSWriteUnsupported
	}
	name, err := NormalizeDNSRecordNameInput(input.Name, zoneName)
	if err != nil {
		return DNSRecordInput{}, ErrDNSInvalidSearch
	}
	if input.TTL != 1 && !slices.Contains([]int{60, 120, 300, 600, 900, 1800, 3600, 7200, 18000, 43200, 86400}, input.TTL) {
		return DNSRecordInput{}, ErrDNSWriteUnsupported
	}
	if input.Proxied && input.TTL != 1 {
		return DNSRecordInput{}, ErrDNSWriteUnsupported
	}
	if input.Proxied && input.Type != "A" && input.Type != "AAAA" && input.Type != "CNAME" {
		return DNSRecordInput{}, ErrDNSWriteUnsupported
	}
	switch input.Type {
	case "A", "AAAA":
		ip := net.ParseIP(input.Content)
		if ip == nil || input.Type == "A" && ip.To4() == nil || input.Type == "AAAA" && ip.To4() != nil {
			return DNSRecordInput{}, ErrDNSWriteUnsupported
		}
		input.Content = ip.String()
	case "CNAME", "MX":
		content := strings.ToLower(strings.TrimSpace(input.Content))
		content = strings.TrimSuffix(content, ".")
		normalized, normalizeErr := NormalizeZoneSearch(content)
		if normalizeErr != nil {
			return DNSRecordInput{}, ErrDNSWriteUnsupported
		}
		input.Content = normalized
	case "TXT":
		if len(input.Content) == 0 || len(input.Content) > 8192 || strings.ContainsRune(input.Content, '\x00') {
			return DNSRecordInput{}, ErrDNSWriteUnsupported
		}
	}
	if input.Type == "MX" {
		if input.Priority == nil || *input.Priority < 0 || *input.Priority > 65535 {
			return DNSRecordInput{}, ErrDNSWriteUnsupported
		}
	} else if input.Priority != nil {
		return DNSRecordInput{}, ErrDNSWriteUnsupported
	}
	input.Name = name
	return input, nil
}

func ValidateDNSRecordWriteRequest(operation, recordID, zoneName string, request DNSRecordWriteRequest) (DNSRecordWriteRequest, error) {
	if operation != "create" && operation != "update" && operation != "delete" {
		return DNSRecordWriteRequest{}, ErrDNSWriteUnsupported
	}
	if operation != "create" && (!dnsZoneIDPattern.MatchString(recordID) || !validDNSFingerprint(request.ExpectedFingerprint)) {
		return DNSRecordWriteRequest{}, ErrDNSWriteConflict
	}
	if request.Page == 0 {
		request.Page = 1
	}
	if request.Page < 1 || request.Page > DNSRecordPageLimit {
		return DNSRecordWriteRequest{}, ErrDNSInvalidSearch
	}
	var err error
	request.Search, err = NormalizeDNSRecordSearch(request.Search, zoneName)
	if err != nil {
		return DNSRecordWriteRequest{}, err
	}
	request.Type, err = NormalizeDNSRecordType(request.Type)
	if err != nil {
		return DNSRecordWriteRequest{}, err
	}
	if operation != "delete" {
		request.Input, err = NormalizeDNSRecordInput(request.Input, zoneName)
		if err != nil {
			return DNSRecordWriteRequest{}, err
		}
	}
	return request, nil
}

func DNSRecordFingerprint(record DNSRecord) string {
	payload, _ := json.Marshal(struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Name       string `json:"name"`
		Content    string `json:"content"`
		TTL        int    `json:"ttl"`
		Proxied    bool   `json:"proxied"`
		Priority   *int   `json:"priority,omitempty"`
		ModifiedOn string `json:"modifiedOn,omitempty"`
		ReadOnly   bool   `json:"readOnly,omitempty"`
	}{record.ID, record.Type, record.Name, record.Content, record.TTL, record.Proxied, record.Priority, record.ModifiedOn, record.ReadOnly})
	hash := sha256.Sum256(payload)
	return hex.EncodeToString(hash[:])
}

func dnsRecordMatchesInput(record DNSRecord, input DNSRecordInput) bool {
	return record.Type == input.Type && record.Name == input.Name && record.Content == input.Content && record.TTL == input.TTL && record.Proxied == input.Proxied && equalPriority(record.Priority, input.Priority)
}

func equalPriority(a, b *int) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func (a *Account) readDNSWriteIntents() (dnsWriteIntentFile, error) {
	data, err := a.Store.Read(a.path(dnsWriteIntentPath), dnsWriteIntentFileLimit)
	if errors.Is(err, os.ErrNotExist) {
		return dnsWriteIntentFile{Schema: 1, Items: []dnsWriteIntent{}}, nil
	}
	if err != nil {
		return dnsWriteIntentFile{}, errLocalState
	}
	return parseDNSWriteIntentFile(data)
}

func ValidateDNSWriteIntentFile(data []byte) error {
	_, err := parseDNSWriteIntentFile(data)
	return err
}

func ValidateDNSWriteIntentFileForAccount(data []byte, accountID string) error {
	file, err := parseDNSWriteIntentFile(data)
	if err != nil {
		return err
	}
	if len(file.Items) == 0 {
		return nil
	}
	if !validAccountIdentity(accountID) {
		return errLocalState
	}
	for _, item := range file.Items {
		if item.AccountID != accountID {
			return errLocalState
		}
	}
	return nil
}

func parseDNSWriteIntentFile(data []byte) (dnsWriteIntentFile, error) {
	var file dnsWriteIntentFile
	if len(data) == 0 || len(data) > dnsWriteIntentFileLimit {
		return dnsWriteIntentFile{}, errLocalState
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&file) != nil || decoder.Decode(new(any)) != io.EOF || file.Schema != 1 || len(file.Items) > dnsWriteIntentLimit {
		return dnsWriteIntentFile{}, errLocalState
	}
	seen := map[string]bool{}
	for _, item := range file.Items {
		zoneName, zoneErr := NormalizeZoneSearch(item.ZoneName)
		previousName := item.PreviousName
		if previousName != "" {
			var previousErr error
			previousName, previousErr = NormalizeDNSRecordSearch(previousName, item.ZoneName)
			if previousErr != nil {
				return dnsWriteIntentFile{}, errLocalState
			}
		}
		if !dnsWriteTaskIDPattern.MatchString(item.ID) || seen[item.ID] || !validAccountIdentity(item.AccountID) || !dnsZoneIDPattern.MatchString(item.ZoneID) || zoneErr != nil || zoneName != item.ZoneName || previousName != item.PreviousName || item.CreatedAt.IsZero() || item.State != "needs_review" || item.Operation != "create" && item.Operation != "update" && item.Operation != "delete" || !dnsZoneIDPattern.MatchString(item.RecordID) && item.RecordID != "" || item.Operation != "update" && item.PreviousName != "" {
			return dnsWriteIntentFile{}, errLocalState
		}
		if item.Operation == "delete" {
			if item.RecordID == "" || item.Desired != nil || !validDNSFingerprint(item.ExpectedFingerprint) {
				return dnsWriteIntentFile{}, errLocalState
			}
		} else {
			if item.Desired == nil || item.Desired.Name != item.Name || item.Desired.Type != item.RecordType || item.Operation == "update" && (item.RecordID == "" || !validDNSFingerprint(item.ExpectedFingerprint)) || item.Operation == "create" && item.ExpectedFingerprint != "" {
				return dnsWriteIntentFile{}, errLocalState
			}
			normalized, normalizeErr := NormalizeDNSRecordInput(*item.Desired, item.ZoneName)
			if normalizeErr != nil || normalized.Type != item.Desired.Type || normalized.Name != item.Desired.Name || normalized.Content != item.Desired.Content || normalized.TTL != item.Desired.TTL || normalized.Proxied != item.Desired.Proxied || !equalPriority(normalized.Priority, item.Desired.Priority) {
				return dnsWriteIntentFile{}, errLocalState
			}
		}
		seen[item.ID] = true
	}
	return file, nil
}

func (a *Account) saveDNSWriteIntents(file dnsWriteIntentFile) error {
	if len(file.Items) == 0 {
		if err := a.Store.Remove(a.path(dnsWriteIntentPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errLocalState
		}
		return nil
	}
	if len(file.Items) > dnsWriteIntentLimit {
		return ErrDNSWriteReviewRequired
	}
	data, err := json.Marshal(file)
	if err != nil || len(data) > dnsWriteIntentFileLimit {
		return ErrDNSWriteReviewRequired
	}
	if err := a.Store.Write(a.path(dnsWriteIntentPath), data); err != nil {
		return errLocalState
	}
	return nil
}

func (a *Account) PendingDNSWrites(zoneID string) ([]DNSPendingWrite, error) {
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return nil, err
	}
	items := make([]DNSPendingWrite, 0, len(file.Items))
	for _, item := range file.Items {
		if zoneID != "" && item.ZoneID != strings.ToLower(zoneID) {
			continue
		}
		items = append(items, DNSPendingWrite{ID: item.ID, Operation: item.Operation, ZoneID: item.ZoneID, RecordID: item.RecordID, Name: item.Name, Type: item.RecordType, CreatedAt: item.CreatedAt, State: item.State})
	}
	slices.SortFunc(items, func(a, b DNSPendingWrite) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return items, nil
}

func (a *Account) HasPendingDNSWrites() (bool, error) {
	a.operation.Lock()
	defer a.operation.Unlock()
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	return a.hasPendingDNSWritesLocked()
}

func (a *Account) hasPendingDNSWritesLocked() (bool, error) {
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return false, err
	}
	return len(file.Items) > 0, nil
}

func (a *Account) removeDNSWriteIntent(id string) error {
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return err
	}
	file.Items = slices.DeleteFunc(file.Items, func(item dnsWriteIntent) bool { return item.ID == id })
	return a.saveDNSWriteIntents(file)
}

func (a *Account) hasPendingDNSWrite(file dnsWriteIntentFile, zoneID, name string) bool {
	for _, item := range file.Items {
		if item.ZoneID == zoneID && (strings.EqualFold(item.Name, name) || strings.EqualFold(item.PreviousName, name)) {
			return true
		}
	}
	return false
}

func (a *Account) MutateDNSRecord(ctx context.Context, run *tasks.Run, taskID, accountID, zoneID, operation, recordID string, request DNSRecordWriteRequest) (map[string]any, error) {
	if !dnsWriteTaskIDPattern.MatchString(taskID) || operation != "create" && operation != "update" && operation != "delete" {
		return nil, ErrDNSInvalidSearch
	}
	if operation != "create" && !dnsZoneIDPattern.MatchString(recordID) {
		return nil, ErrDNSRecordNotFound
	}
	if request.Page < 1 || request.Page > DNSRecordPageLimit {
		return nil, ErrDNSInvalidSearch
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
	if !validAccountIdentity(accountID) {
		return nil, ErrDNSIdentity
	}
	zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
	if !ok {
		return nil, ErrDNSZoneNotFound
	}
	request, err = ValidateDNSRecordWriteRequest(operation, recordID, zone.Name, request)
	if err != nil {
		return nil, err
	}
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return nil, err
	}
	var current DNSRecord
	var desired DNSRecordInput
	if operation == "create" {
		desired = request.Input
	} else {
		if !validDNSFingerprint(request.ExpectedFingerprint) {
			return nil, ErrDNSWriteConflict
		}
		current, _, err = a.fetchRecord(ctx, credential.Token, zone, recordID)
		if err != nil {
			return nil, err
		}
		if DNSRecordFingerprint(current) != request.ExpectedFingerprint {
			return nil, ErrDNSWriteConflict
		}
		if !slices.Contains([]string{"A", "AAAA", "CNAME", "TXT", "MX"}, current.Type) || operation == "update" && current.ReadOnly {
			return nil, ErrDNSWriteUnsupported
		}
		if operation == "update" {
			desired = request.Input
			if desired.Type != current.Type {
				return nil, ErrDNSWriteUnsupported
			}
		} else {
			desired = DNSRecordInput{Type: current.Type, Name: current.Name, Content: current.Content, TTL: current.TTL, Proxied: current.Proxied, Priority: current.Priority}
		}
	}
	if a.hasPendingDNSWrite(file, zone.ID, desired.Name) || operation == "update" && a.hasPendingDNSWrite(file, zone.ID, current.Name) {
		return nil, ErrDNSWriteReviewRequired
	}
	if operation == "create" || operation == "update" {
		if err := a.checkDNSRecordConflicts(ctx, credential.Token, accountID, zone, desired, current.ID); err != nil {
			return nil, err
		}
	}
	intent := dnsWriteIntent{ID: taskID, AccountID: accountID, ZoneID: zone.ID, ZoneName: zone.Name, Operation: operation, RecordID: recordID, Name: desired.Name, RecordType: desired.Type, ExpectedFingerprint: request.ExpectedFingerprint, CreatedAt: time.Now().UTC(), State: "needs_review"}
	if operation == "update" {
		intent.PreviousName = current.Name
	}
	if operation != "delete" {
		copyInput := desired
		if desired.Priority != nil {
			priority := *desired.Priority
			copyInput.Priority = &priority
		}
		intent.Desired = &copyInput
	}
	if run != nil {
		if err := run.Phase("writing_dns_record", false); err != nil {
			return nil, err
		}
	}
	if len(file.Items) >= dnsWriteIntentLimit {
		return nil, ErrDNSWriteReviewRequired
	}
	file.Items = append(file.Items, intent)
	if err := a.saveDNSWriteIntents(file); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	method, payload := dnsMutationPayload(operation, desired)
	path := "/zones/" + zone.ID + "/dns_records"
	if operation != "create" {
		path += "/" + recordID
	}
	written, writeRequestID, writeErr := a.sendDNSRecordWrite(ctx, credential.Token, method, path, payload, zone)
	if writeErr == nil {
		a.saveDNSWriteState(zone.ID, "verified")
	} else if errors.Is(writeErr, ErrDNSWriteForbidden) {
		a.saveDNSWriteState(zone.ID, "forbidden")
	}
	if operation == "create" && writeErr == nil {
		intent.RecordID = written.ID
		if err := a.replaceDNSWriteIntent(intent); err != nil {
			_ = a.invalidateDNSRecordZone(zone.ID)
			result := dnsWriteResult(map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": operation, "recordId": written.ID, "name": intent.Name, "type": intent.RecordType, "intentId": taskID, "needsReview": true}, writeRequestID, "")
			return nil, tasks.Partial(ErrDNSWriteUncertain, result)
		}
	}
	if errors.Is(writeErr, ErrDNSWriteRejected) || errors.Is(writeErr, ErrDNSWriteForbidden) || errors.Is(writeErr, ErrDNSRecordNotFound) || errors.Is(writeErr, ErrDNSUnauthorized) || errors.Is(writeErr, ErrDNSForbidden) || errors.Is(writeErr, ErrDNSRateLimited) {
		if err := a.removeDNSWriteIntent(taskID); err != nil {
			result := map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": operation, "recordId": recordID, "name": intent.Name, "type": intent.RecordType, "intentId": taskID, "needsReview": true, "remoteChanged": false}
			return nil, tasks.Partial(ErrDNSWriteReviewRequired, result)
		}
		result := dnsWriteResult(map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": operation, "recordId": recordID, "remoteChanged": false}, writeRequestID, "")
		return result, writeErr
	}
	confirmed, confirmedRecord, verifyRequestID, verifyErr := a.verifyDNSWrite(ctx, credential.Token, zone, intent)
	if confirmed && verifyErr == nil {
		if err := a.removeDNSWriteIntent(taskID); err != nil {
			_ = a.invalidateDNSRecordZone(zone.ID)
			result := dnsWriteResult(map[string]any{"intentId": taskID, "operation": operation, "recordId": intent.RecordID, "name": intent.Name, "type": intent.RecordType, "needsReview": true}, writeRequestID, verifyRequestID)
			return nil, tasks.Partial(ErrDNSWriteUncertain, result)
		}
		refreshedPage, cacheRefreshed := a.refreshDNSRecordView(ctx, credential, accountID, zone, request.Page, request.Search, request.Type)
		confirmedID := confirmedRecord.ID
		if operation == "delete" {
			confirmedID = recordID
		}
		result := dnsWriteResult(map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": operation, "recordId": confirmedID, "verified": true, "cacheRefreshed": cacheRefreshed, "viewPage": refreshedPage, "viewSearch": request.Search, "viewType": request.Type}, writeRequestID, verifyRequestID)
		return result, nil
	}
	_ = a.invalidateDNSRecordZone(zone.ID)
	result := dnsWriteResult(map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": operation, "recordId": intent.RecordID, "name": intent.Name, "type": intent.RecordType, "intentId": taskID, "needsReview": true}, writeRequestID, verifyRequestID)
	return nil, tasks.Partial(ErrDNSWriteUncertain, result)
}

func validDNSFingerprint(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}

func dnsMutationPayload(operation string, input DNSRecordInput) (string, DNSRecordInput) {
	if operation == "delete" {
		return http.MethodDelete, DNSRecordInput{}
	}
	if operation == "create" {
		return http.MethodPost, input
	}
	return http.MethodPatch, input
}

func (a *Account) checkDNSRecordConflicts(ctx context.Context, token, accountID string, zone DNSZone, input DNSRecordInput, exceptID string) error {
	page, err := a.fetchRecords(ctx, token, accountID, zone, 1, input.Name, "")
	if err != nil {
		return err
	}
	if page.Truncated || page.TotalPages > 1 {
		return ErrDNSWriteConflict
	}
	for _, existing := range page.Items {
		if existing.ID == exceptID || !strings.EqualFold(existing.Name, input.Name) {
			continue
		}
		if dnsRecordMatchesInput(existing, input) {
			return ErrDNSRecordExists
		}
		if input.Type == "CNAME" && existing.Type != "RRSIG" && existing.Type != "DNSKEY" && existing.Type != "DS" || existing.Type == "CNAME" && input.Type != "CNAME" {
			return ErrDNSWriteConflict
		}
	}
	return nil
}

func (a *Account) fetchRecord(ctx context.Context, token string, zone DNSZone, recordID string) (DNSRecord, string, error) {
	if !dnsZoneIDPattern.MatchString(recordID) {
		return DNSRecord{}, "", ErrDNSRecordNotFound
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, a.dnsAPIURL("/zones/"+zone.ID+"/dns_records/"+recordID, url.Values{}), nil)
	if err != nil {
		return DNSRecord{}, "", ErrDNSInvalidResponse
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	client := a.dnsHTTPClient()
	response, err := client.Do(request)
	if err != nil {
		return DNSRecord{}, "", ErrDNSUnavailable
	}
	defer response.Body.Close()
	requestID := dnsResponseRequestID(response)
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return DNSRecord{}, requestID, ErrDNSInvalidResponse
	}
	if response.StatusCode == http.StatusNotFound {
		return DNSRecord{}, requestID, ErrDNSRecordNotFound
	}
	if err := dnsHTTPStatusError(response.StatusCode); err != nil {
		return DNSRecord{}, requestID, err
	}
	var envelope struct {
		Success bool         `json:"success"`
		Result  dnsAPIRecord `json:"result"`
	}
	if json.Unmarshal(data, &envelope) != nil || !envelope.Success {
		return DNSRecord{}, requestID, ErrDNSInvalidResponse
	}
	record, err := normalizeDNSAPIRecord(envelope.Result, zone)
	if err == nil && record.ID != recordID {
		return DNSRecord{}, requestID, ErrDNSInvalidResponse
	}
	return record, requestID, err
}

func normalizeDNSAPIRecord(item dnsAPIRecord, zone DNSZone) (DNSRecord, error) {
	name, err := normalizeDNSRecordName(item.Name, zone.Name)
	if err != nil || item.ID == "" || !dnsZoneIDPattern.MatchString(item.ID) || !supportedDNSRecordTypes[item.Type] || item.Type != strings.ToUpper(item.Type) || item.Name == "" || name != strings.ToLower(item.Name) || len(item.Content) > 8192 || strings.ContainsRune(item.Content, '\x00') || item.TTL < 1 || item.TTL > 86400 || item.Priority != nil && (*item.Priority < 0 || *item.Priority > 65535) {
		return DNSRecord{}, ErrDNSInvalidResponse
	}
	if item.ModifiedOn != "" {
		if _, err := time.Parse(time.RFC3339Nano, item.ModifiedOn); err != nil {
			return DNSRecord{}, ErrDNSInvalidResponse
		}
	}
	readOnly := false
	for _, setting := range item.Settings {
		if !bytes.Equal(bytes.TrimSpace(setting), []byte("false")) && !bytes.Equal(bytes.TrimSpace(setting), []byte("null")) {
			readOnly = true
		}
	}
	record := DNSRecord{ID: item.ID, Type: item.Type, Name: name, Content: item.Content, TTL: item.TTL, Proxied: item.Proxied, Priority: item.Priority, ModifiedOn: item.ModifiedOn, ReadOnly: readOnly}
	record.Fingerprint = DNSRecordFingerprint(record)
	return record, nil
}

func (a *Account) sendDNSRecordWrite(ctx context.Context, token, method, path string, payload any, zone DNSZone) (DNSRecord, string, error) {
	var body io.Reader
	if method != http.MethodDelete {
		data, err := json.Marshal(payload)
		if err != nil {
			return DNSRecord{}, "", ErrDNSWriteUnsupported
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, a.dnsAPIURL(path, url.Values{}), body)
	if err != nil {
		return DNSRecord{}, "", ErrDNSInvalidResponse
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	if method != http.MethodDelete {
		request.Header.Set("Content-Type", "application/json")
	}
	client := a.dnsHTTPClient()
	response, err := client.Do(request)
	if err != nil {
		return DNSRecord{}, "", ErrDNSUnavailable
	}
	defer response.Body.Close()
	requestID := dnsResponseRequestID(response)
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return DNSRecord{}, requestID, ErrDNSInvalidResponse
	}
	if method == http.MethodDelete && response.StatusCode == http.StatusNotFound {
		return DNSRecord{}, requestID, nil
	}
	if err := dnsWriteHTTPStatusError(response.StatusCode); err != nil {
		return DNSRecord{}, requestID, err
	}
	var envelope struct {
		Success bool         `json:"success"`
		Result  dnsAPIRecord `json:"result"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return DNSRecord{}, requestID, ErrDNSInvalidResponse
	}
	if !envelope.Success {
		return DNSRecord{}, requestID, ErrDNSWriteRejected
	}
	if method == http.MethodDelete {
		return DNSRecord{}, requestID, nil
	}
	record, err := normalizeDNSAPIRecord(envelope.Result, zone)
	return record, requestID, err
}

func dnsWriteHTTPStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return ErrDNSUnauthorized
	case http.StatusForbidden:
		return ErrDNSWriteForbidden
	case http.StatusTooManyRequests:
		return ErrDNSRateLimited
	case http.StatusNotFound:
		return ErrDNSRecordNotFound
	}
	if status >= 400 && status < 500 {
		return ErrDNSWriteRejected
	}
	if status < 200 || status >= 300 {
		return ErrDNSUpstream
	}
	return nil
}

func dnsResponseRequestID(response *http.Response) string {
	if response == nil {
		return ""
	}
	requestID := strings.TrimSpace(response.Header.Get("cf-ray"))
	if !dnsRequestIDPattern.MatchString(requestID) {
		return ""
	}
	return requestID
}

func dnsWriteResult(result map[string]any, writeRequestID, verifyRequestID string) map[string]any {
	if writeRequestID != "" {
		result["writeRequestId"] = writeRequestID
	}
	if verifyRequestID != "" {
		result["verificationRequestId"] = verifyRequestID
	}
	return result
}

func dnsHTTPStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return ErrDNSUnauthorized
	case http.StatusForbidden:
		return ErrDNSForbidden
	case http.StatusTooManyRequests:
		return ErrDNSRateLimited
	}
	if status >= 400 && status < 500 {
		return ErrDNSWriteRejected
	}
	if status < 200 || status >= 300 {
		return ErrDNSUpstream
	}
	return nil
}

func (a *Account) verifyDNSWrite(ctx context.Context, token string, zone DNSZone, intent dnsWriteIntent) (bool, DNSRecord, string, error) {
	if intent.Operation == "create" && intent.RecordID == "" {
		return false, DNSRecord{}, "", ErrDNSWriteUncertain
	}
	record, requestID, err := a.fetchRecord(ctx, token, zone, intent.RecordID)
	if intent.Operation == "delete" && errors.Is(err, ErrDNSRecordNotFound) {
		return true, DNSRecord{}, requestID, nil
	}
	if err != nil {
		return false, DNSRecord{}, requestID, err
	}
	if intent.Desired != nil && dnsRecordMatchesInput(record, *intent.Desired) {
		return true, record, requestID, nil
	}
	return false, record, requestID, nil
}

func (a *Account) replaceDNSWriteIntent(updated dnsWriteIntent) error {
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return err
	}
	for index := range file.Items {
		if file.Items[index].ID == updated.ID {
			file.Items[index] = updated
			return a.saveDNSWriteIntents(file)
		}
	}
	return ErrDNSWriteReviewRequired
}

func (a *Account) refreshDNSRecordView(ctx context.Context, credential DNSTokenCredential, accountID string, zone DNSZone, page int, search, recordType string) (int, bool) {
	if err := a.invalidateDNSRecordZone(zone.ID); err != nil {
		return page, false
	}
	if page < 1 || page > DNSRecordPageLimit {
		page = 1
	}
	result, err := a.fetchRecords(ctx, credential.Token, accountID, zone, page, search, recordType)
	if err != nil {
		return page, false
	}
	if result.TotalPages > 0 && page > result.TotalPages {
		result, err = a.fetchRecords(ctx, credential.Token, accountID, zone, result.TotalPages, search, recordType)
		if err != nil {
			return page, false
		}
	}
	return result.Page, a.saveRecordPage(credential, result) == nil
}

func (a *Account) invalidateDNSRecordZone(zoneID string) error {
	path := a.path("dns/records.json")
	cache := dnsRecordCacheFile{Schema: 1, Entries: map[string]dnsRecordCacheEntry{}}
	if data, err := a.Store.Read(path, dnsRecordCacheLimit); err == nil {
		var saved dnsRecordCacheFile
		if json.Unmarshal(data, &saved) == nil && saved.Schema == 1 && saved.Entries != nil {
			cache = saved
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errLocalState
	}
	for key := range cache.Entries {
		if strings.HasPrefix(key, zoneID+":") {
			delete(cache.Entries, key)
		}
	}
	if len(cache.Entries) == 0 {
		if err := a.Store.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errLocalState
		}
	} else if err := a.Store.WriteJSON(path, cache); err != nil {
		return errLocalState
	}
	return nil
}

func (a *Account) VerifyPendingDNSWrite(ctx context.Context, run *tasks.Run, accountID, zoneID, intentID string) (map[string]any, error) {
	if !dnsWriteTaskIDPattern.MatchString(intentID) {
		return nil, ErrDNSRecordNotFound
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
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return nil, err
	}
	var intent *dnsWriteIntent
	for index := range file.Items {
		if file.Items[index].ID == intentID && file.Items[index].ZoneID == strings.ToLower(zoneID) && file.Items[index].AccountID == accountID {
			intent = &file.Items[index]
			break
		}
	}
	if intent == nil {
		return nil, ErrDNSRecordNotFound
	}
	zone, ok := a.cachedZoneForToken(accountID, zoneID, credential)
	if !ok || zone.Name != intent.ZoneName {
		return nil, ErrDNSZoneNotFound
	}
	if run != nil {
		if err := run.Phase("verifying_dns_write", true); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	confirmed, record, requestID, verifyErr := a.verifyDNSWrite(ctx, credential.Token, zone, *intent)
	if verifyErr != nil && !errors.Is(verifyErr, ErrDNSWriteUncertain) && !errors.Is(verifyErr, ErrDNSRecordNotFound) {
		return nil, verifyErr
	}
	if confirmed {
		if err := a.invalidateDNSRecordZone(zone.ID); err != nil {
			return nil, err
		}
		if err := a.removeDNSWriteIntent(intentID); err != nil {
			return nil, err
		}
		refreshedPage, cacheRefreshed := a.refreshDNSRecordView(ctx, credential, accountID, zone, 1, "", "")
		confirmedID := record.ID
		if intent.Operation == "delete" {
			confirmedID = intent.RecordID
		}
		result := map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": intent.Operation, "recordId": confirmedID, "verified": true, "needsReview": false, "cacheRefreshed": cacheRefreshed, "viewPage": refreshedPage, "viewSearch": "", "viewType": ""}
		return dnsWriteResult(result, "", requestID), nil
	}
	result := map[string]any{"accountId": accountID, "zoneId": zone.ID, "operation": intent.Operation, "recordId": intent.RecordID, "name": intent.Name, "type": intent.RecordType, "intentId": intent.ID, "verified": false, "needsReview": true}
	return dnsWriteResult(result, "", requestID), nil
}

func (a *Account) DismissPendingDNSWrite(accountID, zoneID, intentID string) error {
	if !dnsWriteTaskIDPattern.MatchString(intentID) {
		return ErrDNSRecordNotFound
	}
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	file, err := a.readDNSWriteIntents()
	if err != nil {
		return err
	}
	found := false
	file.Items = slices.DeleteFunc(file.Items, func(item dnsWriteIntent) bool {
		if item.ID == intentID && item.AccountID == accountID && item.ZoneID == strings.ToLower(zoneID) {
			found = true
			return true
		}
		return false
	})
	if !found {
		return ErrDNSRecordNotFound
	}
	if err := a.invalidateDNSRecordZone(strings.ToLower(zoneID)); err != nil {
		return err
	}
	return a.saveDNSWriteIntents(file)
}
