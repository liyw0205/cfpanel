package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type dnsSnapshot struct {
	Routes          map[string][]string `json:"routes"`
	CertificateHash string              `json:"certificateHash"`
	CheckedAt       time.Time           `json:"checkedAt"`
	Error           string              `json:"error,omitempty"`
}

// DNS discovery is independent of the CLI list and never changes authorization.
func (a *Account) DNSRoutes() (map[string][]string, string) {
	a.mu.RLock()
	snapshot := a.dns
	a.mu.RUnlock()
	if snapshot.Routes == nil {
		_ = a.Store.ReadJSON("cloudflare/dns.json", &snapshot)
	}
	cert, err := a.Store.Read("cloudflare/cert.pem", CredentialLimit)
	if err != nil || snapshot.CertificateHash != certificateHash(cert) {
		return map[string][]string{}, ""
	}
	routes := make(map[string][]string, len(snapshot.Routes))
	for id, names := range snapshot.Routes {
		routes[id] = slices.Clone(names)
	}
	return routes, snapshot.Error
}

func (a *Account) RefreshDNS(ctx context.Context) error {
	a.operation.Lock()
	defer a.operation.Unlock()
	data, err := a.Store.Read("cloudflare/cert.pem", CredentialLimit)
	if err != nil {
		return ErrNotAuthorized
	}
	cert, err := ParseOriginCert(data)
	if err != nil {
		return ErrNotAuthorized
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	routes, queryErr := a.readDNS(ctx, cert)
	old, _ := a.DNSRoutes()
	snapshot := dnsSnapshot{Routes: routes, CertificateHash: certificateHash(data), CheckedAt: time.Now().UTC()}
	if queryErr != nil {
		snapshot.Routes, snapshot.Error = old, queryErr.Error()
	}
	if err := a.Store.WriteJSON("cloudflare/dns.json", snapshot); err != nil {
		return errLocalState
	}
	a.mu.Lock()
	a.dns = snapshot
	a.mu.Unlock()
	return queryErr
}

func (a *Account) readDNS(ctx context.Context, cert OriginCert) (map[string][]string, error) {
	result := map[string][]string{}
	base := "https://api.cloudflare.com/client/v4"
	if a.DNSAPIBase != "" {
		base = a.DNSAPIBase
	}
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if a.DNSClient != nil {
		client.Transport = a.DNSClient.Transport
	}
	for page := 1; page <= 50; page++ {
		raw := fmt.Sprintf("%s/zones/%s/dns_records?type=CNAME&per_page=100&page=%d", base, url.PathEscape(cert.ZoneID), page)
		req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
		if err != nil {
			return nil, errors.New("cannot prepare DNS query")
		}
		req.Header.Set("Authorization", "Bearer "+cert.APIToken)
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("DNS query timed out or could not reach Cloudflare")
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return nil, errors.New("certificate cannot read DNS records; authorize the domain's zone in Cloudflare")
		}
		var envelope struct {
			Success bool `json:"success"`
			Result  []struct {
				Name    string `json:"name"`
				Content string `json:"content"`
				Type    string `json:"type"`
			} `json:"result"`
			Info struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		if readErr != nil || len(b) > 1<<20 || resp.StatusCode != 200 || json.Unmarshal(b, &envelope) != nil || !envelope.Success || envelope.Result == nil || len(envelope.Result) > 100 {
			return nil, errors.New("Cloudflare returned an invalid DNS response")
		}
		for _, record := range envelope.Result {
			target := strings.ToLower(strings.TrimSuffix(record.Content, "."))
			id := strings.TrimSuffix(target, ".cfargotunnel.com")
			name := strings.TrimSuffix(record.Name, ".")
			if record.Type == "CNAME" && id != target && ValidUUID(id) && len(name) <= 253 && !strings.ContainsAny(name, "\r\n\x00") && name != "" && !slices.Contains(result[id], name) {
				result[id] = append(result[id], name)
			}
		}
		if envelope.Info.TotalPages <= page {
			for id := range result {
				slices.Sort(result[id])
			}
			return result, nil
		}
	}
	return nil, errors.New("DNS record list exceeds the supported limit")
}
