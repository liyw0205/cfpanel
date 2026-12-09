package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type PagesDomain struct {
	ID                   string `json:"id"`
	DomainID             string `json:"domainId"`
	Name                 string `json:"name"`
	Status               string `json:"status"`
	ZoneID               string `json:"zoneId,omitempty"`
	CreatedAt            string `json:"createdAt"`
	CertificateAuthority string `json:"certificateAuthority,omitempty"`
	ValidationStatus     string `json:"validationStatus,omitempty"`
	ValidationMethod     string `json:"validationMethod,omitempty"`
	VerificationStatus   string `json:"verificationStatus,omitempty"`
	TXTName              string `json:"txtName,omitempty"`
	TXTValue             string `json:"txtValue,omitempty"`
	Fingerprint          string `json:"fingerprint"`
}

func ValidPagesHostname(hostname string) bool {
	normalized, err := NormalizeWorkerHostname(hostname)
	return err == nil && normalized == hostname && hostname != "pages.dev" && !strings.HasSuffix(hostname, ".pages.dev")
}

func parsePagesDomain(raw json.RawMessage) (PagesDomain, error) {
	var wire struct {
		ID, Name, Status string
		DomainID         string `json:"domain_id"`
		ZoneID           string `json:"zone_tag"`
		CreatedAt        string `json:"created_on"`
		Authority        string `json:"certificate_authority"`
		Validation       struct {
			Status, Method string
			TXTName        string `json:"txt_name"`
			TXTValue       string `json:"txt_value"`
		} `json:"validation_data"`
		Verification struct{ Status string } `json:"verification_data"`
	}
	if json.Unmarshal(raw, &wire) != nil || !ValidPagesID(wire.ID) || !ValidPagesID(wire.DomainID) || !ValidPagesHostname(wire.Name) || wire.Status == "" || len(wire.Status) > 64 || wire.ZoneID != "" && !ValidAccountID(wire.ZoneID) {
		return PagesDomain{}, &Error{Status: 200}
	}
	if _, err := time.Parse(time.RFC3339Nano, wire.CreatedAt); err != nil {
		return PagesDomain{}, &Error{Status: 200}
	}
	domain := PagesDomain{ID: wire.ID, DomainID: wire.DomainID, Name: wire.Name, Status: wire.Status, ZoneID: wire.ZoneID, CreatedAt: wire.CreatedAt, CertificateAuthority: wire.Authority, ValidationStatus: wire.Validation.Status, ValidationMethod: wire.Validation.Method, VerificationStatus: wire.Verification.Status}
	// Validation can advance without changing the identity of the hostname binding.
	domain.Fingerprint = workerDigest(map[string]string{"id": domain.ID, "domainId": domain.DomainID, "name": domain.Name, "zoneId": domain.ZoneID, "createdAt": domain.CreatedAt})
	if len(wire.Validation.TXTName) <= 253 && len(wire.Validation.TXTValue) <= 1024 && !strings.ContainsAny(wire.Validation.TXTName+wire.Validation.TXTValue, "\x00\r\n") {
		domain.TXTName, domain.TXTValue = wire.Validation.TXTName, wire.Validation.TXTValue
	}
	return domain, nil
}

func (c *Client) PagesDomains(ctx context.Context, token, accountID, name string) ([]PagesDomain, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil {
		return nil, err
	}
	items := []PagesDomain{}
	seenIDs, seenNames := map[string]bool{}, map[string]bool{}
	for page := 1; page <= 400; page++ {
		var batch []json.RawMessage
		info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/domains?page="+strconv.Itoa(page)+"&per_page=25", nil, &batch)
		if err != nil {
			return nil, err
		}
		if batch == nil || len(batch) > 25 || info.Page != 0 && info.Page != page || info.TotalPages < 0 || info.TotalPages > 400 || info.TotalCount < 0 || info.TotalCount > 10000 || info.Cursor != "" {
			return nil, &Error{Status: 200}
		}
		for _, raw := range batch {
			domain, err := parsePagesDomain(raw)
			if err != nil || seenIDs[domain.ID] || seenNames[domain.Name] || len(items) >= 10000 {
				return nil, &Error{Status: 200}
			}
			seenIDs[domain.ID], seenNames[domain.Name] = true, true
			items = append(items, domain)
		}
		if info.TotalPages <= page && info.TotalCount <= len(items) && (info.TotalPages > 0 || len(batch) < 25) {
			sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
			return items, nil
		}
		if len(batch) == 0 {
			return nil, &Error{Status: 200}
		}
	}
	return nil, &Error{Status: 200}
}

func (c *Client) ChangePagesDomain(ctx context.Context, token, accountID, name, hostname, action string) (*PagesDomain, error) {
	endpoint, err := pagesEndpoint(accountID, name)
	if err != nil || !ValidPagesHostname(hostname) {
		return nil, ErrPagesInput
	}
	endpoint += "/domains"
	method, body := http.MethodPost, any(map[string]string{"name": hostname})
	if action == "detach" || action == "retry" {
		endpoint += "/" + hostname
		method, body = http.MethodDelete, nil
		if action == "retry" {
			method = http.MethodPatch
		}
	} else if action != "attach" {
		return nil, ErrPagesInput
	}
	var raw json.RawMessage
	var dst any = &raw
	if action == "detach" {
		dst = nil
	}
	_, err = c.JSON(ctx, token, method, endpoint, body, dst)
	if err != nil || action == "detach" {
		return nil, err
	}
	domain, err := parsePagesDomain(raw)
	if err != nil || domain.Name != hostname {
		return nil, &Error{Status: 200}
	}
	return &domain, nil
}
