package cloudflareapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

var ErrRouteConflict = errors.New("相同匹配规则已存在，请先核对区域内的路由")

type WorkerRoute struct {
	ID          string `json:"id"`
	Pattern     string `json:"pattern"`
	Script      string `json:"script"`
	Fingerprint string `json:"fingerprint"`
	Editable    bool   `json:"editable"`
}

// NormalizeWorkerRoute preserves path case. Cloudflare supports a leading host
// wildcard and a trailing path wildcard, but not query strings or infix wildcards.
func NormalizeWorkerRoute(value string) (string, string, error) {
	value = strings.TrimSpace(value)
	invalid := errors.New("请输入有效路由，例如 https://*.example.com/api/*；不支持端口、查询参数或中间通配符")
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "?#\\") {
		return "", "", invalid
	}
	for _, ch := range value {
		if ch <= 32 || ch >= 127 {
			return "", "", invalid
		}
	}
	scheme := ""
	if before, after, ok := strings.Cut(value, "://"); ok {
		scheme, value = strings.ToLower(before)+"://", after
		if scheme != "http://" && scheme != "https://" {
			return "", "", invalid
		}
	}
	host, path, hasPath := strings.Cut(value, "/")
	host = strings.ToLower(host)
	plainHost := host
	if strings.HasPrefix(host, "*") {
		plainHost = strings.TrimPrefix(strings.TrimPrefix(host, "*"), ".")
	}
	if _, err := NormalizeWorkerHostname(plainHost); err != nil || strings.HasSuffix(plainHost, ".") || strings.Contains(strings.TrimSuffix(path, "*"), "*") {
		return "", "", invalid
	}
	if hasPath {
		path = "/" + path
	}
	return scheme + host + path, plainHost, nil
}

func (c *Client) WorkerRouteZone(ctx context.Context, token, accountID, zoneID string) (WorkerZone, error) {
	var zone WorkerZone
	if !ValidAccountID(accountID) || !ValidAccountID(zoneID) {
		return zone, errors.New("invalid zone identity")
	}
	_, err := c.JSON(ctx, token, http.MethodGet, "/zones/"+zoneID, nil, &zone)
	if err != nil {
		return zone, err
	}
	name, err := NormalizeWorkerHostname(zone.Name)
	if err != nil || name != zone.Name || zone.ID != zoneID || zone.Account.ID != accountID {
		return WorkerZone{}, errors.New("区域不属于所选账号或区域信息无效")
	}
	return zone, nil
}

func (c *Client) WorkerRoutes(ctx context.Context, token, zoneID string) ([]WorkerRoute, error) {
	if !ValidAccountID(zoneID) {
		return nil, errors.New("invalid zone identity")
	}
	var raw []json.RawMessage
	info, err := c.JSON(ctx, token, http.MethodGet, "/zones/"+zoneID+"/workers/routes", nil, &raw)
	if err != nil {
		return nil, err
	}
	// The Routes API is single-page; do not accept a partial list as absence.
	if raw == nil || len(raw) > 10000 || info.TotalPages > 1 || info.TotalCount > len(raw) || info.Cursor != "" {
		return nil, &Error{Status: 200}
	}
	items := make([]WorkerRoute, 0, len(raw))
	seen := map[string]bool{}
	for _, data := range raw {
		var item WorkerRoute
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &item) != nil || json.Unmarshal(data, &fields) != nil || !ValidAccountID(item.ID) || seen[item.ID] || item.Pattern == "" || len(item.Pattern) > 2048 || item.Script != "" && !ValidWorkerName(item.Script) {
			return nil, &Error{Status: 200}
		}
		seen[item.ID] = true
		item.Editable = true
		for key := range fields {
			if key != "id" && key != "pattern" && key != "script" {
				item.Editable = false
			}
		}
		canonical, _ := json.Marshal(fields)
		item.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(canonical))
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Pattern < items[j].Pattern })
	return items, nil
}

func (c *Client) WriteWorkerRoute(ctx context.Context, token, zoneID, name, action, routeID, pattern string) error {
	if !ValidAccountID(zoneID) || !ValidWorkerName(name) || action != "create" && action != "update" && action != "delete" || action != "create" && !ValidAccountID(routeID) || action == "create" && routeID != "" {
		return errors.New("invalid route identity")
	}
	endpoint, method := "/zones/"+zoneID+"/workers/routes", http.MethodPost
	var body any
	if action != "delete" {
		normalized, _, err := NormalizeWorkerRoute(pattern)
		if err != nil || normalized != pattern {
			return errors.New("invalid route pattern")
		}
		body = map[string]string{"pattern": pattern, "script": name}
	}
	if action != "create" {
		endpoint += "/" + routeID
		method = http.MethodPut
	}
	if action == "delete" {
		method = http.MethodDelete
	}
	_, err := c.JSON(ctx, token, method, endpoint, body, nil)
	return err
}

type WorkerDev struct {
	Enabled         bool   `json:"enabled"`
	PreviewsEnabled bool   `json:"previews_enabled"`
	Hostname        string `json:"hostname,omitempty"`
	AddressError    string `json:"addressError,omitempty"`
	Fingerprint     string `json:"fingerprint"`
}

func (c *Client) ReadWorkerDev(ctx context.Context, token, accountID, name string) (WorkerDev, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return WorkerDev{}, err
	}
	var state struct {
		Enabled  *bool `json:"enabled"`
		Previews *bool `json:"previews_enabled"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/subdomain", nil, &state); err != nil {
		return WorkerDev{}, err
	}
	if state.Enabled == nil || state.Previews == nil {
		return WorkerDev{}, &Error{Status: 200}
	}
	result := WorkerDev{Enabled: *state.Enabled, PreviewsEnabled: *state.Previews}
	result.Fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%t:%t", accountID, name, result.Enabled, result.PreviewsEnabled))))
	var account struct {
		Subdomain string `json:"subdomain"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, "/accounts/"+accountID+"/workers/subdomain", nil, &account); err != nil {
		result.AddressError = err.Error()
	} else if !hostnameLabel.MatchString(account.Subdomain) {
		result.AddressError = "账号尚未配置有效的 workers.dev 子域"
	} else {
		result.Hostname = name + "." + account.Subdomain + ".workers.dev"
	}
	return result, nil
}

func (c *Client) WriteWorkerDev(ctx context.Context, token, accountID, name string, enabled, previews bool) error {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return err
	}
	_, err = c.JSON(ctx, token, http.MethodPost, endpoint+"/subdomain", map[string]bool{"enabled": enabled, "previews_enabled": previews}, nil)
	return err
}
