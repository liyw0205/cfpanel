package cloudflared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"
)

const dnsHostnamePreviewLimit = 512 << 10

type DNSHostnamePreview struct {
	Zones       []DNSZone         `json:"zones"`
	Zone        *DNSZone          `json:"zone,omitempty"`
	Records     []DNSRecord       `json:"records"`
	Pending     []DNSPendingWrite `json:"pending"`
	Fingerprint string            `json:"fingerprint"`
}

func completeHostnameDNSPage(page, size, count, pages, items int) bool {
	if count == 0 {
		return page == 1 && (pages == 0 || pages == 1) && items == 0
	}
	return pages == (count-1)/size+1 && page <= pages && items == min(size, count-(page-1)*size)
}

func (r *AccountRegistry) PreviewHostnameDNS(ctx context.Context, id, hostname, zoneID string) (DNSHostnamePreview, error) {
	profile, ok := r.Profile(id)
	account := r.Account(id)
	if !ok || account == nil {
		return DNSHostnamePreview{}, os.ErrNotExist
	}
	return account.PreviewHostnameDNS(ctx, profile.AccountID, hostname, zoneID)
}

func (a *Account) PreviewHostnameDNS(ctx context.Context, accountID, hostname, zoneID string) (DNSHostnamePreview, error) {
	a.dnsTokenMu.Lock()
	defer a.dnsTokenMu.Unlock()
	credential, _, err := a.readDNSToken()
	if err != nil {
		return DNSHostnamePreview{}, err
	}
	return a.previewHostnameDNS(ctx, credential, accountID, hostname, zoneID)
}

// The caller holds dnsTokenMu so one preview cannot mix credentials between pages.
func (a *Account) previewHostnameDNS(ctx context.Context, credential DNSTokenCredential, accountID, hostname, zoneID string) (DNSHostnamePreview, error) {
	result := DNSHostnamePreview{Zones: []DNSZone{}, Records: []DNSRecord{}, Pending: []DNSPendingWrite{}}
	if !validAccountIdentity(accountID) || zoneID != "" && !ValidDNSResourceID(zoneID) {
		return result, ErrDNSIdentity
	}
	if normalized, err := NormalizeZoneSearch(hostname); err != nil || normalized != hostname {
		return result, ErrDNSInvalidSearch
	}
	if credential.Token == "" {
		return result, ErrDNSNotConfigured
	}
	seen := map[string]bool{}
	total, pages := -1, -1
	for page := 1; page <= DNSZonePageLimit; page++ {
		batch, err := a.fetchZones(ctx, credential.Token, accountID, page, "")
		if err != nil {
			return result, err
		}
		if batch.Truncated || !completeHostnameDNSPage(page, DNSZonePageSize, batch.TotalCount, batch.TotalPages, len(batch.Items)) || total >= 0 && (total != batch.TotalCount || pages != batch.TotalPages) {
			return result, ErrDNSInvalidResponse
		}
		total, pages = batch.TotalCount, batch.TotalPages
		for _, zone := range batch.Items {
			if seen[zone.ID] {
				return result, ErrDNSInvalidResponse
			}
			seen[zone.ID] = true
			if hostname == zone.Name || strings.HasSuffix(hostname, "."+zone.Name) {
				result.Zones = append(result.Zones, zone)
			}
		}
		if page >= pages {
			if len(seen) != total {
				return result, ErrDNSInvalidResponse
			}
			break
		}
		if len(batch.Items) == 0 || page == DNSZonePageLimit {
			return result, ErrDNSInvalidResponse
		}
	}
	sort.Slice(result.Zones, func(i, j int) bool {
		if len(result.Zones[i].Name) == len(result.Zones[j].Name) {
			return result.Zones[i].ID < result.Zones[j].ID
		}
		return len(result.Zones[i].Name) > len(result.Zones[j].Name)
	})
	for i := range result.Zones {
		if zoneID == "" || result.Zones[i].ID == zoneID {
			zone := result.Zones[i]
			result.Zone = &zone
			break
		}
	}
	if zoneID != "" && result.Zone == nil {
		return result, ErrDNSZoneNotFound
	}
	if result.Zone != nil {
		// Refresh the selected zone's cache independently of which listing page held it.
		batch, err := a.fetchZones(ctx, credential.Token, accountID, 1, result.Zone.Name)
		if err != nil {
			return result, err
		}
		if batch.Truncated || batch.TotalPages > 1 || batch.TotalCount != 1 || len(batch.Items) != 1 || batch.Items[0] != *result.Zone {
			return result, ErrDNSWriteConflict
		}
		if err := a.saveZonePage(accountID, credential.Revision, tokenFingerprint(credential.Token), batch); err != nil {
			return result, err
		}
		seen = map[string]bool{}
		total, pages = -1, -1
		for page := 1; page <= DNSRecordPageLimit; page++ {
			batch, err := a.fetchRecords(ctx, credential.Token, accountID, *result.Zone, page, hostname, "")
			if err != nil {
				return result, err
			}
			if batch.Truncated || !completeHostnameDNSPage(page, DNSRecordPageSize, batch.TotalCount, batch.TotalPages, len(batch.Items)) || total >= 0 && (total != batch.TotalCount || pages != batch.TotalPages) {
				return result, ErrDNSInvalidResponse
			}
			total, pages = batch.TotalCount, batch.TotalPages
			for _, record := range batch.Items {
				if seen[record.ID] || record.Name != hostname {
					return result, ErrDNSInvalidResponse
				}
				seen[record.ID] = true
				result.Records = append(result.Records, record)
			}
			if page >= pages {
				if len(seen) != total {
					return result, ErrDNSInvalidResponse
				}
				break
			}
			if len(batch.Items) == 0 || page == DNSRecordPageLimit {
				return result, ErrDNSInvalidResponse
			}
		}
		sort.Slice(result.Records, func(i, j int) bool { return result.Records[i].ID < result.Records[j].ID })
		file, err := a.readDNSWriteIntents()
		if err != nil {
			return result, err
		}
		for _, item := range file.Items {
			if item.AccountID == accountID && item.ZoneID == result.Zone.ID && (item.Name == hostname || item.PreviousName == hostname) {
				result.Pending = append(result.Pending, DNSPendingWrite{ID: item.ID, Operation: item.Operation, ZoneID: item.ZoneID, RecordID: item.RecordID, Name: item.Name, Type: item.RecordType, CreatedAt: item.CreatedAt, State: item.State})
			}
		}
	}
	data, err := json.Marshal(map[string]any{"accountId": accountID, "hostname": hostname, "preview": result, "token": tokenFingerprint(credential.Token), "revision": credential.Revision, "source": credential.Source})
	if err != nil || len(data) > dnsHostnamePreviewLimit {
		return result, ErrDNSInvalidResponse
	}
	hash := sha256.Sum256(data)
	result.Fingerprint = hex.EncodeToString(hash[:])
	return result, nil
}
