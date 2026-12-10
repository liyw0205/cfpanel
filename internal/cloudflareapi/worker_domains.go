package cloudflareapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var hostnameLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var domainIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$|^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var ErrDomainConflict = errors.New("域名已有绑定或 DNS 记录，请先核对并处理冲突")

func ValidWorkerDomainID(id string) bool { return domainIDPattern.MatchString(id) }

func NormalizeWorkerHostname(value string) (string, error) {
	value = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
	labels := strings.Split(value, ".")
	if len(labels) < 2 || len(value) > 253 {
		return "", errors.New("请输入完整域名，不包含协议、路径或通配符")
	}
	for _, label := range labels {
		if !hostnameLabel.MatchString(label) {
			return "", errors.New("请输入有效的 ASCII 或 Punycode 域名")
		}
	}
	return value, nil
}

type WorkerDomain struct {
	ID                 string `json:"id"`
	Hostname           string `json:"hostname"`
	Service            string `json:"service"`
	Environment        string `json:"environment"`
	ZoneID             string `json:"zone_id"`
	ZoneName           string `json:"zone_name"`
	CertificateID      string `json:"cert_id,omitempty"`
	Enabled            *bool  `json:"enabled,omitempty"`
	PreviewsEnabled    *bool  `json:"previews_enabled,omitempty"`
	Fingerprint        string `json:"fingerprint"`
	routingFingerprint string
	routingEditable    bool
}

func WorkerDomainFingerprint(domain WorkerDomain) string {
	domain.Fingerprint = ""
	data, _ := json.Marshal(domain)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (c *Client) WorkerDomains(ctx context.Context, token, accountID string) ([]WorkerDomain, error) {
	if !ValidAccountID(accountID) {
		return nil, errors.New("invalid account identity")
	}
	items := []WorkerDomain{}
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []json.RawMessage
		info, err := c.JSON(ctx, token, http.MethodGet, fmt.Sprintf("/accounts/%s/workers/domains?page=%d&per_page=100", accountID, page), nil, &batch)
		if err != nil {
			return nil, err
		}
		if batch == nil || info.Page != 0 && info.Page != page || info.TotalPages < 0 || info.TotalCount < 0 || info.Cursor != "" {
			return nil, &Error{Status: 200}
		}
		for _, raw := range batch {
			var item WorkerDomain
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &item) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
				return nil, &Error{Status: 200}
			}
			hostname, err := NormalizeWorkerHostname(item.Hostname)
			if err != nil || hostname != item.Hostname || !ValidWorkerDomainID(item.ID) || !ValidAccountID(item.ZoneID) || !ValidWorkerName(item.Service) || seen[item.ID] || len(items) >= 10000 {
				return nil, &Error{Status: 200}
			}
			seen[item.ID] = true
			item.routingFingerprint = workerDigest(fields)
			item.routingEditable = item.Environment == "" || item.Environment == "production"
			for key := range fields {
				switch key {
				case "id", "hostname", "service", "environment", "zone_id", "zone_name", "cert_id", "enabled", "previews_enabled":
				default:
					item.routingEditable = false
				}
			}
			item.Fingerprint = WorkerDomainFingerprint(item)
			items = append(items, item)
		}
		if info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && info.TotalCount == 0 && len(batch) >= 100 {
			if len(batch) == 0 {
				return nil, &Error{Status: 200}
			}
			continue
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Hostname < items[j].Hostname })
		return items, nil
	}
	return nil, errors.New("域名列表超出读取上限，未返回部分结果")
}

type WorkerZone struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Paused  bool   `json:"paused"`
	Account struct {
		ID string `json:"id"`
	} `json:"account"`
}

func (c *Client) WorkerZones(ctx context.Context, token, accountID string) ([]WorkerZone, error) {
	if !ValidAccountID(accountID) {
		return nil, errors.New("invalid account identity")
	}
	items := []WorkerZone{}
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []WorkerZone
		info, err := c.JSON(ctx, token, http.MethodGet, fmt.Sprintf("/zones?account.id=%s&page=%d&per_page=50", accountID, page), nil, &batch)
		if err != nil {
			return nil, err
		}
		for _, zone := range batch {
			name, err := NormalizeWorkerHostname(zone.Name)
			if err != nil || name != zone.Name || !ValidAccountID(zone.ID) || zone.Account.ID != accountID || seen[zone.ID] {
				return nil, &Error{Status: 200}
			}
			seen[zone.ID] = true
			items = append(items, zone)
		}
		if info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && len(batch) == 50 {
			if len(batch) == 0 {
				return nil, &Error{Status: 200}
			}
			continue
		}
		return items, nil
	}
	return nil, errors.New("区域列表超出读取上限，未返回部分结果")
}

func (c *Client) CheckWorkerDomainZone(ctx context.Context, token, accountID, zoneID, hostname string) error {
	if !ValidAccountID(accountID) || !ValidAccountID(zoneID) {
		return errors.New("invalid zone identity")
	}
	var zone WorkerZone
	if _, err := c.JSON(ctx, token, http.MethodGet, "/zones/"+zoneID, nil, &zone); err != nil {
		return err
	}
	if zone.ID != zoneID || zone.Account.ID != accountID || zone.Status != "active" || zone.Paused || hostname != zone.Name && !strings.HasSuffix(hostname, "."+zone.Name) {
		return errors.New("域名不属于所选账号的可用区域")
	}
	var records []json.RawMessage
	info, err := c.JSON(ctx, token, http.MethodGet, "/zones/"+zoneID+"/dns_records?name="+url.QueryEscape(hostname)+"&per_page=100", nil, &records)
	if err != nil {
		return err
	}
	if len(records) != 0 || info.TotalCount > 0 || info.TotalPages > 1 {
		return ErrDomainConflict
	}
	return nil
}

func (c *Client) AttachWorkerDomain(ctx context.Context, token, accountID, name, zoneID, hostname string) error {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || !ValidAccountID(zoneID) {
		return errors.New("invalid domain binding")
	}
	normalized, err := NormalizeWorkerHostname(hostname)
	if err != nil || normalized != hostname {
		return errors.New("invalid domain hostname")
	}
	// Wrangler's scoped upload can reject conflicts server-side and add without
	// replacing the Worker's existing domain set.
	body := map[string]any{
		"override_scope": false, "override_existing_origin": false, "override_existing_dns_record": false,
		"origins": []map[string]any{{"hostname": hostname, "zone_id": zoneID, "enabled": true, "previews_enabled": false}},
	}
	_, err = c.JSON(ctx, token, http.MethodPut, endpoint+"/domains/records", body, nil)
	return err
}

func (c *Client) DetachWorkerDomain(ctx context.Context, token, accountID, domainID string) error {
	if !ValidAccountID(accountID) || !ValidWorkerDomainID(domainID) {
		return errors.New("invalid domain identity")
	}
	_, err := c.JSON(ctx, token, http.MethodDelete, "/accounts/"+accountID+"/workers/domains/"+domainID, nil, nil)
	return err
}
