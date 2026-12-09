package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
)

var ErrWorkerDeleteBlocked = errors.New("删除检查未通过，请先处理关联入口、依赖或数据资源，再重新预览")

type WorkerNamespace struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Class     string `json:"class"`
	Script    string `json:"script"`
	UseSQLite bool   `json:"use_sqlite,omitempty"`
}

type WorkerDeletePreview struct {
	Name                string              `json:"name"`
	Tag                 string              `json:"tag"`
	ETag                string              `json:"etag"`
	ModifiedAt          string              `json:"modifiedAt"`
	HasAssets           bool                `json:"hasAssets"`
	Fingerprint         string              `json:"fingerprint"`
	Domains             []WorkerDomain      `json:"domains"`
	Routes              []WorkerRoute       `json:"routes"`
	Namespaces          []WorkerNamespace   `json:"namespaces"`
	Preserved           []WorkerResource    `json:"preserved"`
	Dev                 *WorkerDev          `json:"dev,omitempty"`
	Blockers            []string            `json:"blockers"`
	Cleanup             bool                `json:"cleanup"`
	DetachRoutes        []WorkerDeleteRoute `json:"detachRoutes"`
	IdentityFingerprint string              `json:"identityFingerprint"`
}

type WorkerDeleteRoute struct {
	WorkerRoute
	ZoneID string `json:"zoneId"`
}

func WorkerDeletionIdentity(worker Worker) string {
	digest, _ := workerSettingsDigest(worker.Settings)
	return workerDigest([]any{worker.Tag, worker.ETag, digest, worker.HasModules, worker.HasAssets})
}

func completeDeleteList(info PageInfo, size int) bool {
	return size <= 10000 && info.TotalPages >= 0 && info.TotalPages <= 1 && info.TotalCount >= 0 && info.TotalCount <= size && info.Cursor == ""
}

func (c *Client) WorkerNamespaces(ctx context.Context, token, accountID string) ([]WorkerNamespace, error) {
	if !ValidAccountID(accountID) {
		return nil, ErrWorkerDeleteBlocked
	}
	items, seen := []WorkerNamespace{}, map[string]bool{}
	for page := 1; page <= 100; page++ {
		var batch []WorkerNamespace
		info, err := c.JSON(ctx, token, http.MethodGet, fmt.Sprintf("/accounts/%s/workers/durable_objects/namespaces?page=%d&per_page=100", accountID, page), nil, &batch)
		if err != nil {
			return nil, err
		}
		if batch == nil || info.Page != 0 && info.Page != page || info.TotalPages < 0 || info.TotalCount < 0 || info.Cursor != "" {
			return nil, ErrResourceListIncomplete
		}
		for _, item := range batch {
			if !ValidAccountID(item.ID) || !ValidWorkerName(item.Script) || item.Class == "" || seen[item.ID] || len(items) >= 10000 {
				return nil, ErrResourceListIncomplete
			}
			seen[item.ID] = true
			items = append(items, item)
		}
		more := info.TotalPages > page || info.TotalCount > len(items) || info.TotalPages == 0 && info.TotalCount == 0 && len(batch) >= 100
		if more {
			if len(batch) == 0 {
				return nil, ErrResourceListIncomplete
			}
			continue
		}
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		return items, nil
	}
	return nil, ErrResourceListIncomplete
}

// ReadWorkerDeletePreview fails closed: zone discovery alone cannot prove all
// routes are visible, and deleting an implementation can destroy its DO data.
func (c *Client) ReadWorkerDeletePreview(ctx context.Context, token, accountID, name string, cleanup ...bool) (WorkerDeletePreview, error) {
	worker, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerDeletePreview{}, err
	}
	digest, err := workerSettingsDigest(worker.Settings)
	if err != nil {
		return WorkerDeletePreview{}, err
	}
	preview := WorkerDeletePreview{Name: name, Tag: worker.Tag, ETag: worker.ETag, ModifiedAt: worker.ModifiedAt, HasAssets: worker.HasAssets, Domains: []WorkerDomain{}, Routes: []WorkerRoute{}, Namespaces: []WorkerNamespace{}, Preserved: []WorkerResource{}, Blockers: []string{}}
	preview.Cleanup = len(cleanup) != 0 && cleanup[0]
	preview.DetachRoutes = []WorkerDeleteRoute{}
	preview.IdentityFingerprint = WorkerDeletionIdentity(worker)
	block := func(label string, err error) {
		if err != nil {
			label += "：" + err.Error()
		}
		preview.Blockers = append(preview.Blockers, label)
	}
	if !ValidAccountID(worker.Tag) || worker.ETag == "" {
		block("缺少可核对的 Worker 身份或代码 ETag", nil)
	}
	for _, binding := range worker.Bindings {
		if IsWorkerResource(binding.Type) {
			preview.Preserved = append(preview.Preserved, WorkerResource{Type: binding.Type, ID: binding.Resource, Name: binding.Name, Jurisdiction: binding.Jurisdiction})
		} else {
			switch binding.Type {
			case "plain_text", "json", "secret_text", "secret_key", "assets":
			default:
				block("尚不支持安全删除包含此绑定的 Worker："+binding.Type, nil)
			}
		}
	}
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(worker.Settings, &settings)
	for _, key := range []string{"containers", "exports", "queue_consumers", "workflows"} {
		if raw := settings[key]; len(raw) != 0 && !bytes.Equal(raw, []byte("null")) && !bytes.Equal(bytes.TrimSpace(raw), []byte("[]")) && !bytes.Equal(bytes.TrimSpace(raw), []byte("{}")) {
			block("存在尚未支持的关联配置："+key, nil)
		}
	}
	servicePath := "/accounts/" + accountID + "/workers/services/" + name
	var service struct {
		ID      string `json:"id"`
		Default struct {
			Environment string `json:"environment"`
			Script      struct {
				ID, Tag, ETag string
			} `json:"script"`
		} `json:"default_environment"`
		Environments []struct {
			Environment string `json:"environment"`
		} `json:"environments"`
	}
	_, err = c.JSON(ctx, token, http.MethodGet, servicePath, nil, &service)
	if err != nil {
		block("无法核对服务环境与完整路由范围", err)
	} else if service.ID != name || service.Default.Environment != "production" || service.Default.Script.ID != name || service.Default.Script.Tag != worker.Tag || service.Default.Script.ETag != worker.ETag || len(service.Environments) != 1 || service.Environments[0].Environment != "production" {
		block("仅支持身份一致的单 production 环境；多环境服务需先单独处理", nil)
	} else {
		var routes []struct {
			ID, Pattern, Script string
			ZoneName            string `json:"zone_name"`
			ZoneID              string `json:"zone_id"`
		}
		info, err := c.JSON(ctx, token, http.MethodGet, servicePath+"/environments/production/routes?show_zonename=true", nil, &routes)
		if err != nil {
			block("无法读取 Worker 全部路由", err)
		} else if routes == nil || !completeDeleteList(info, len(routes)) {
			block("Worker 路由未完整读取", nil)
		} else {
			seen := map[string]bool{}
			var zones []WorkerZone
			if preview.Cleanup && len(routes) > 0 {
				zones, err = c.WorkerZones(ctx, token, accountID)
				if err != nil {
					block("无法核对路由所属区域", err)
				}
			}
			zoneRoutes := map[string][]WorkerRoute{}
			for _, route := range routes {
				if !ValidAccountID(route.ID) || seen[route.ID] || route.Pattern == "" || route.Script != name {
					block("Worker 路由信息无法核对", nil)
					break
				}
				seen[route.ID] = true
				preview.Routes = append(preview.Routes, WorkerRoute{ID: route.ID, Pattern: route.Pattern, Script: route.Script})
				if preview.Cleanup {
					zoneID := route.ZoneID
					if zoneID == "" {
						matches := 0
						for _, zone := range zones {
							if zone.Name == route.ZoneName {
								zoneID = zone.ID
								matches++
							}
						}
						if matches != 1 {
							block("无法唯一确定路由区域", nil)
							continue
						}
					}
					if _, err := c.WorkerRouteZone(ctx, token, accountID, zoneID); err != nil {
						block("无法核对路由区域身份", err)
						continue
					}
					items, ok := zoneRoutes[zoneID]
					if !ok {
						items, err = c.WorkerRoutes(ctx, token, zoneID)
						if err != nil {
							block("无法完整核对区域路由", err)
							continue
						}
						zoneRoutes[zoneID] = items
					}
					matched := false
					for _, item := range items {
						if item.ID == route.ID && item.Script == name && item.Pattern == route.Pattern && item.Editable {
							preview.DetachRoutes = append(preview.DetachRoutes, WorkerDeleteRoute{WorkerRoute: item, ZoneID: zoneID})
							matched = true
						}
					}
					if !matched {
						block("路由身份已变化或包含未支持字段", nil)
					}
				}
			}
			if len(routes) > 0 && !preview.Cleanup {
				block("请先在路由页解除当前 Worker 的路由", nil)
			}
		}
	}
	domains, err := c.WorkerDomains(ctx, token, accountID)
	if err != nil {
		block("无法核对自定义域名", err)
	} else {
		for _, domain := range domains {
			if domain.Service == name {
				preview.Domains = append(preview.Domains, domain)
				if preview.Cleanup && domain.Environment != "" && domain.Environment != "production" {
					block("域名不属于 production 环境", nil)
				}
			}
		}
		if len(preview.Domains) > 0 && !preview.Cleanup {
			block("请先在域名页解除当前 Worker 的域名", nil)
		}
	}
	namespaces, err := c.WorkerNamespaces(ctx, token, accountID)
	if err != nil {
		block("无法确认 Durable Object 数据保护范围", err)
	} else {
		for _, namespace := range namespaces {
			if namespace.Script == name {
				preview.Namespaces = append(preview.Namespaces, namespace)
			}
		}
		if len(preview.Namespaces) > 0 {
			block("此 Worker 拥有 Durable Object 数据，删除可能导致数据丢失，面板不执行删除", nil)
		}
	}
	endpoint, _ := workerEndpoint(accountID, name)
	var references map[string]json.RawMessage
	info, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/references", nil, &references)
	if err != nil {
		block("无法核对 Worker 依赖", err)
	} else if references == nil || !completeDeleteList(info, 0) {
		block("Worker 依赖未完整读取", nil)
	} else {
		for key, raw := range references {
			switch key {
			case "services":
				var services struct {
					Incoming []json.RawMessage `json:"incoming"`
					Outgoing []json.RawMessage `json:"outgoing"`
					Pages    bool              `json:"pages_function"`
				}
				if json.Unmarshal(raw, &services) != nil || services.Incoming == nil || services.Outgoing == nil {
					block("Service Binding 依赖信息无效", nil)
				} else if len(services.Incoming) > 0 || services.Pages {
					block("其他 Worker 或 Pages 仍通过 Service Binding 使用此 Worker", nil)
				}
			case "durable_objects", "dispatch_outbounds":
				var entries []json.RawMessage
				if json.Unmarshal(raw, &entries) != nil || entries == nil || len(entries) > 0 {
					block("存在 Durable Object 或 Dispatch 依赖，需先单独处理", nil)
				}
			default:
				block("存在尚未支持的依赖信息："+key, nil)
			}
		}
	}
	var tails []json.RawMessage
	info, err = c.JSON(ctx, token, http.MethodGet, "/accounts/"+accountID+"/workers/tails/by-consumer/"+name, nil, &tails)
	if err != nil {
		block("无法核对 Tail Worker 依赖", err)
	} else if tails == nil || !completeDeleteList(info, len(tails)) || len(tails) > 0 {
		block("Tail 依赖未确认为空，需先单独处理", nil)
	}
	dev, err := c.ReadWorkerDev(ctx, token, accountID, name)
	if err != nil {
		block("无法读取 workers.dev 状态", err)
	} else {
		preview.Dev = &dev
	}
	latest, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return preview, err
	}
	latestDigest, err := workerSettingsDigest(latest.Settings)
	if err != nil || latestDigest != digest || latest.Tag != worker.Tag || latest.ETag != worker.ETag || latest.ModifiedAt != worker.ModifiedAt {
		return preview, ErrWorkerUpdateChanged
	}
	if len(preview.Domains)+len(preview.Routes) > 100 {
		block("关联入口超过单次删除上限，请先分批解除", nil)
	}
	sort.Slice(preview.Routes, func(i, j int) bool { return preview.Routes[i].ID < preview.Routes[j].ID })
	sort.Slice(preview.DetachRoutes, func(i, j int) bool { return preview.DetachRoutes[i].ID < preview.DetachRoutes[j].ID })
	sort.Strings(preview.Blockers)
	preview.Fingerprint = workerDigest(struct {
		AccountID string
		Settings  string
		Preview   WorkerDeletePreview
	}{accountID, digest, preview})
	return preview, nil
}

// DeleteWorker never forces or retries a deletion. The caller must persist an
// intent first and confirm absence using a complete, account-scoped listing.
func (c *Client) DeleteWorker(ctx context.Context, token, accountID, name string) error {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return err
	}
	res, err := c.request(ctx, token, http.MethodDelete, endpoint+"?force=false", "", nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return &Error{Status: res.StatusCode}
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 && len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var envelope struct {
		Success *bool                `json:"success"`
		Errors  []struct{ Code int } `json:"errors"`
	}
	parseErr := json.Unmarshal(data, &envelope)
	if parseErr == nil && envelope.Success != nil && *envelope.Success && res.StatusCode >= 200 && res.StatusCode < 300 {
		return nil
	}
	apiErr := &Error{Status: res.StatusCode}
	for _, item := range envelope.Errors {
		if len(apiErr.Codes) < 8 {
			apiErr.Codes = append(apiErr.Codes, item.Code)
		}
	}
	return apiErr
}
