package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type WorkerConfigurationChange struct {
	Section  string `json:"section"`
	Key      string `json:"key"`
	Action   string `json:"action"`
	Current  string `json:"current"`
	Snapshot string `json:"snapshot"`
	ReadOnly bool   `json:"readOnly"`
}

type WorkerConfigurationIssue struct {
	Code    string `json:"code"`
	Key     string `json:"key,omitempty"`
	Message string `json:"message"`
}

type WorkerConfigurationPreview struct {
	AccountID   string                      `json:"accountId"`
	Name        string                      `json:"name"`
	SnapshotID  string                      `json:"snapshotId"`
	Revision    int64                       `json:"revision"`
	Fingerprint string                      `json:"fingerprint"`
	CheckedAt   time.Time                   `json:"checkedAt"`
	Changes     []WorkerConfigurationChange `json:"changes"`
	Issues      []WorkerConfigurationIssue  `json:"issues"`
}

func configurationKeys[T any](before, after map[string]T) []string {
	keys := make([]string, 0, len(before)+len(after))
	for key := range before {
		keys = append(keys, key)
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

func (p *WorkerConfigurationPreview) issue(code, key, message string) {
	p.Issues = append(p.Issues, WorkerConfigurationIssue{Code: code, Key: key, Message: message})
}

func (p *WorkerConfigurationPreview) change(section, key, before, after string, present, saved, equal, readOnly bool) {
	action := "change"
	if equal {
		action = "same"
	} else if !present {
		action = "add"
	} else if !saved {
		action = "remove"
	}
	p.Changes = append(p.Changes, WorkerConfigurationChange{Section: section, Key: key, Action: action, Current: before, Snapshot: after, ReadOnly: readOnly})
}

func previewSettings(raw json.RawMessage) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	safe, err := cloudflareapi.WorkerSnapshotSettings(raw)
	if err != nil {
		return nil, nil, ErrWorkerHistory
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(safe, &settings) != nil || settings == nil {
		return nil, nil, ErrWorkerHistory
	}
	bindings := map[string]json.RawMessage{}
	if raw, ok := settings["bindings"]; ok {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil {
			return nil, nil, ErrWorkerHistory
		}
		for _, raw := range items {
			var item struct{ Name, Type string }
			if json.Unmarshal(raw, &item) != nil || !cloudflareapi.ValidWorkerBindingName(item.Name) || item.Type == "" || bindings[item.Name] != nil {
				return nil, nil, ErrWorkerHistory
			}
			bindings[item.Name] = raw
		}
	}
	delete(settings, "bindings")
	return settings, bindings, nil
}

func previewPresent(raw json.RawMessage) string {
	if raw == nil {
		return "未设置"
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return "null"
	}
	return "已设置"
}

func previewBindingType(raw json.RawMessage) string {
	if raw == nil {
		return "无绑定"
	}
	var item struct{ Type string }
	_ = json.Unmarshal(raw, &item)
	return item.Type
}

func previewSourceMaps(items []cloudflareapi.WorkerModule) string {
	if len(items) == 0 {
		return "无源码映射"
	}
	items = append([]cloudflareapi.WorkerModule{}, items...)
	slices.SortFunc(items, func(a, b cloudflareapi.WorkerModule) int { return strings.Compare(a.Name, b.Name) })
	raw, _ := json.Marshal(items)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func previewVersionExtras(raw json.RawMessage) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(raw) > 0 && (json.Unmarshal(raw, &fields) != nil || fields == nil) {
		return nil, ErrWorkerHistory
	}
	extra := map[string]json.RawMessage{}
	for _, key := range []string{"containers", "package_dependencies"} {
		if value, ok := fields[key]; ok {
			extra[key] = value
		}
	}
	return extra, nil
}

// Preview contains keys and digests, never source, binding values or opaque data.
func workerConfigurationPreview(detail WorkerHistoryDetail, current workerConfigurationState, revision int64) (WorkerConfigurationPreview, error) {
	p := WorkerConfigurationPreview{AccountID: detail.AccountID, Name: detail.Name, SnapshotID: detail.ID, Revision: revision, Changes: []WorkerConfigurationChange{}, Issues: []WorkerConfigurationIssue{}}
	if detail.Configuration == nil || detail.Schema != 5 || detail.Entry.Purpose != "configuration" {
		return p, ErrWorkerHistory
	}
	saved := detail.Configuration
	if saved.Routing.Tag != current.Worker.Tag {
		p.issue("worker_replaced", "", "同名 Worker 身份已改变，不能将旧快照直接恢复到当前应用")
	}
	modules := detail.ScriptType == "modules"
	if modules != current.Worker.HasModules {
		p.issue("script_type", "", "脚本格式不同，不自动转换经典脚本与 ES Module")
	}
	assets := detail.Entry.HasAssets || current.Worker.HasAssets
	if assets {
		p.issue("assets", "", "快照没有静态资产文件，不能据此恢复或确认原 Assets 无损保留")
	}
	p.change("code", "bundle", current.Content.BundleSHA256, detail.Entry.BundleSHA256, true, true, current.Content.BundleSHA256 == detail.Entry.BundleSHA256, assets || modules != current.Worker.HasModules)
	if modules || current.Version != nil {
		var before, after []cloudflareapi.WorkerModule
		if current.Version != nil {
			before = current.Version.SourceMaps
		}
		if detail.Version != nil {
			after = detail.Version.SourceMaps
		}
		beforeDigest, afterDigest := previewSourceMaps(before), previewSourceMaps(after)
		p.change("code", "sourcemaps", beforeDigest, afterDigest, len(before) > 0, len(after) > 0, beforeDigest == afterDigest, assets || modules != current.Worker.HasModules)
		var metadata json.RawMessage
		if current.Version != nil {
			metadata = current.Version.VersionContent.Metadata
		}
		beforeExtras, err := previewVersionExtras(metadata)
		if err != nil {
			return p, err
		}
		afterExtras, err := previewVersionExtras(detail.VersionMetadata)
		if err != nil {
			return p, err
		}
		if len(beforeExtras)+len(afterExtras) > 0 {
			beforeRaw, _ := json.Marshal(beforeExtras)
			afterRaw, _ := json.Marshal(afterExtras)
			p.change("settings", "version_extras", fmt.Sprintf("%x", sha256.Sum256(beforeRaw)), fmt.Sprintf("%x", sha256.Sum256(afterRaw)), len(beforeExtras) > 0, len(afterExtras) > 0, workerHistorySettingsEqual(beforeRaw, afterRaw), true)
			p.issue("version_extras_read_only", "", "固定版本包含未开放编辑的扩展配置，仅比较摘要，不自动重放")
		}
	}
	beforeSettings, beforeBindings, err := previewSettings(current.Content.Worker.Settings)
	if err != nil {
		return p, err
	}
	afterSettings, afterBindings, err := previewSettings(detail.Settings)
	if err != nil {
		return p, err
	}
	for _, key := range configurationKeys(beforeSettings, afterSettings) {
		before, after := beforeSettings[key], afterSettings[key]
		known := cloudflareapi.WorkerSnapshotSettingEditable(key, before) && cloudflareapi.WorkerSnapshotSettingEditable(key, after)
		p.change("settings", key, previewPresent(before), previewPresent(after), before != nil, after != nil, workerHistorySettingsEqual(before, after), !known)
		if !known {
			p.issue("settings_read_only", key, "扩展配置仅比较已保存摘要，不自动重放")
		}
	}
	for _, key := range configurationKeys(beforeBindings, afterBindings) {
		before, after := beforeBindings[key], afterBindings[key]
		beforeType, afterType := previewBindingType(before), previewBindingType(after)
		secret := strings.HasPrefix(beforeType, "secret_") || strings.HasPrefix(afterType, "secret_")
		readOnly := !cloudflareapi.WorkerSnapshotBindingEditable(before) || !cloudflareapi.WorkerSnapshotBindingEditable(after)
		p.change("bindings", key, beforeType, afterType, before != nil, after != nil, workerHistorySettingsEqual(before, after), readOnly)
		if secret {
			p.issue("secret_values", key, "Secret 原值未保存，类型相同不表示原值相同")
		} else if readOnly {
			p.issue("bindings_read_only", key, "绑定包含不支持的类型或扩展字段，仅比较，不自动重放")
		}
	}
	beforeDomains, afterDomains := map[string]cloudflareapi.WorkerRoutingDomain{}, map[string]cloudflareapi.WorkerRoutingDomain{}
	for _, item := range current.Routing.Domains {
		beforeDomains[item.ID] = item
	}
	for _, item := range saved.Routing.Domains {
		afterDomains[item.ID] = item
	}
	readOnlyRouting := false
	for _, key := range configurationKeys(beforeDomains, afterDomains) {
		before, present := beforeDomains[key]
		after, exists := afterDomains[key]
		readOnly := present && !before.Editable || exists && !after.Editable
		readOnlyRouting = readOnlyRouting || readOnly
		p.change("domains", key, before.Hostname, after.Hostname, present, exists, present && exists && cloudflareapi.WorkerDomainFingerprint(before.WorkerDomain) == cloudflareapi.WorkerDomainFingerprint(after.WorkerDomain), readOnly)
	}
	beforeRoutes, afterRoutes := map[string]cloudflareapi.WorkerRoutingRoute{}, map[string]cloudflareapi.WorkerRoutingRoute{}
	for _, item := range current.Routing.Routes {
		beforeRoutes[item.ZoneID+":"+item.ID] = item
	}
	for _, item := range saved.Routing.Routes {
		afterRoutes[item.ZoneID+":"+item.ID] = item
	}
	for _, key := range configurationKeys(beforeRoutes, afterRoutes) {
		before, present := beforeRoutes[key]
		after, exists := afterRoutes[key]
		readOnly := present && !before.Editable || exists && !after.Editable
		readOnlyRouting = readOnlyRouting || readOnly
		p.change("routes", key, before.Pattern, after.Pattern, present, exists, present && exists && before.Pattern == after.Pattern && before.Script == after.Script && before.ZoneName == after.ZoneName, readOnly)
	}
	p.change("workers_dev", "enabled", fmt.Sprint(current.Routing.Dev.Enabled), fmt.Sprint(saved.Routing.Dev.Enabled), true, true, current.Routing.Dev.Enabled == saved.Routing.Dev.Enabled, false)
	p.change("workers_dev", "previews_enabled", fmt.Sprint(current.Routing.Dev.PreviewsEnabled), fmt.Sprint(saved.Routing.Dev.PreviewsEnabled), true, true, current.Routing.Dev.PreviewsEnabled == saved.Routing.Dev.PreviewsEnabled, false)
	if readOnlyRouting {
		p.issue("routing_read_only", "", "域名或路由包含扩展配置或旧规则，保持只读；完整摘要不能由安全投影重建")
	}
	if saved.Routing.SourceFingerprint != current.Routing.Fingerprint {
		p.change("routing", "opaque", current.Routing.Fingerprint, saved.Routing.SourceFingerprint, true, true, false, true)
	}
	beforeCrons, afterCrons := cronValues(current.Crons.Items), cronValues(saved.Crons.Items)
	readOnlyCrons := !current.Crons.Editable || !saved.Crons.Editable
	p.change("crons", "triggers", strings.Join(beforeCrons, ", "), strings.Join(afterCrons, ", "), true, true, slices.Equal(beforeCrons, afterCrons), readOnlyCrons)
	if readOnlyCrons {
		p.issue("cron_read_only", "", "Cron 包含扩展配置，安全投影不能替代完整配置，保持只读")
		if saved.Crons.SourceFingerprint != current.Crons.Fingerprint {
			p.change("crons", "opaque", current.Crons.Fingerprint, saved.Crons.SourceFingerprint, true, true, false, true)
		}
	}
	return p, nil
}

func (m *Manager) PreviewWorkerConfiguration(ctx context.Context, id, name, snapshotID string) (WorkerConfigurationPreview, error) {
	if err := ctx.Err(); err != nil {
		return WorkerConfigurationPreview{}, err
	}
	profile, credential, err := m.workerCredential(id)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	detail, err := m.ReadWorkerHistory(id, name, snapshotID)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	if detail.AccountID != profile.AccountID || detail.Configuration == nil || detail.Schema != 5 {
		return WorkerConfigurationPreview{}, ErrWorkerHistory
	}
	record, err := m.record(id, name)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	if record == nil || record.Status != "ready" {
		return WorkerConfigurationPreview{}, ErrWorkerUnmanaged
	}
	if WorkerConfigurationRestorePending(record) {
		return WorkerConfigurationPreview{}, ErrWorkerConfigurationRestorePending
	}
	if rollbackPending(record) || record.DomainIntent != nil || record.AccessIntent != nil || record.DeleteIntent != nil || record.CronIntent != nil {
		return WorkerConfigurationPreview{}, ErrWorkerPending
	}
	first, err := m.readWorkerConfiguration(ctx, credential, profile.AccountID, name)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	preview, err := workerConfigurationPreview(detail, first, record.Revision)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	if first.Worker.Fingerprint != record.Fingerprint {
		preview.issue("management_drift", "", "当前远端状态与本机管理记录不同；这里只显示差异，不更新管理记录")
	}
	m.checkWorkerConfigurationTargets(ctx, credential, detail, first, &preview)
	if err := ctx.Err(); err != nil {
		return WorkerConfigurationPreview{}, err
	}
	current, err := m.readWorkerConfiguration(ctx, credential, profile.AccountID, name)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	if workerConfigurationStateDigest(first) != workerConfigurationStateDigest(current) {
		return WorkerConfigurationPreview{}, ErrWorkerConfigurationChanged
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return WorkerConfigurationPreview{}, err
	}
	latestProfile, latestCredential, _, _, err := m.resolve(id)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	latest, err := m.record(id, name)
	if err != nil {
		return WorkerConfigurationPreview{}, err
	}
	if latestProfile.AccountID != profile.AccountID || tokenFingerprint(latestCredential) != tokenFingerprint(credential) || latest == nil || latest.Revision != record.Revision || latest.Fingerprint != record.Fingerprint || latest.Status != record.Status {
		return WorkerConfigurationPreview{}, ErrRevision
	}
	preview.Fingerprint, preview.CheckedAt = workerConfigurationStateDigest(current), time.Now().UTC()
	return preview, nil
}

// Missing historical targets may now belong to another application. Checking
// them is read-only and failures become safe issues, not replay permission.
func (m *Manager) checkWorkerConfigurationTargets(ctx context.Context, credential Credential, detail WorkerHistoryDetail, current workerConfigurationState, preview *WorkerConfigurationPreview) {
	saved := detail.Configuration.Routing
	zoneIDs := map[string]bool{}
	for _, domain := range saved.Domains {
		zoneIDs[domain.ZoneID] = true
	}
	for _, route := range saved.Routes {
		zoneIDs[route.ZoneID] = true
	}
	zones := map[string]cloudflareapi.WorkerZone{}
	for _, zoneID := range configurationKeys(zoneIDs, nil) {
		if ctx.Err() != nil {
			return
		}
		zone, err := m.Client.WorkerRouteZone(ctx, credential.Token, detail.AccountID, zoneID)
		if err != nil || zone.Status != "active" || zone.Paused {
			preview.issue("zone_unverified", zoneID, "历史区域不可用、已变更或当前 Token 无法读取，不能据此恢复关联")
			continue
		}
		zones[zoneID] = zone
	}
	var domains []cloudflareapi.WorkerDomain
	var domainErr error
	currentDomains := map[string]bool{}
	for _, domain := range current.Routing.Domains {
		currentDomains[domain.Hostname] = true
	}
	missing := slices.ContainsFunc(saved.Domains, func(domain cloudflareapi.WorkerRoutingDomain) bool {
		return !currentDomains[domain.Hostname]
	})
	if missing && ctx.Err() == nil {
		domains, domainErr = m.Client.WorkerDomains(ctx, credential.Token, detail.AccountID)
	}
	occupiedDomains := map[string]bool{}
	for _, domain := range domains {
		occupiedDomains[domain.Hostname] = true
	}
	for _, domain := range saved.Domains {
		if ctx.Err() != nil {
			return
		}
		zone, ok := zones[domain.ZoneID]
		if !ok {
			continue
		}
		if zone.Name != domain.ZoneName || domain.Hostname != zone.Name && !strings.HasSuffix(domain.Hostname, "."+zone.Name) {
			preview.issue("domain_zone_changed", domain.ID, "历史域名不再属于原区域")
			continue
		}
		if currentDomains[domain.Hostname] {
			continue
		}
		if domainErr != nil {
			preview.issue("domain_unverified", domain.ID, "无法核对账号内的域名占用情况")
			continue
		}
		if occupiedDomains[domain.Hostname] {
			preview.issue("domain_conflict", domain.ID, "历史域名已有应用绑定，不能直接覆盖")
			continue
		}
		if err := m.Client.CheckWorkerDomainZone(ctx, credential.Token, detail.AccountID, domain.ZoneID, domain.Hostname); err != nil {
			preview.issue("domain_unverified", domain.ID, "历史域名的 DNS 存在冲突或当前 Token 无法完成核对")
		}
	}
	routeZones := map[string][]cloudflareapi.WorkerRoutingRoute{}
	for _, route := range saved.Routes {
		if _, ok := zones[route.ZoneID]; ok {
			routeZones[route.ZoneID] = append(routeZones[route.ZoneID], route)
		}
	}
	for _, zoneID := range configurationKeys(routeZones, nil) {
		if ctx.Err() != nil {
			return
		}
		routes, err := m.Client.WorkerRoutes(ctx, credential.Token, zoneID)
		if err != nil {
			preview.issue("routes_unverified", zoneID, "无法完整核对历史区域的路由占用情况")
			continue
		}
		foreignPatterns, foreignIDs := map[string]bool{}, map[string]bool{}
		for _, route := range routes {
			if route.Script != detail.Name {
				foreignPatterns[route.Pattern], foreignIDs[route.ID] = true, true
			}
		}
		for _, savedRoute := range routeZones[zoneID] {
			_, host, err := cloudflareapi.NormalizeWorkerRoute(savedRoute.Pattern)
			if savedRoute.Editable && (err != nil || zones[zoneID].Name != savedRoute.ZoneName || host != zones[zoneID].Name && !strings.HasSuffix(host, "."+zones[zoneID].Name)) {
				preview.issue("route_zone_changed", savedRoute.ID, "历史规则不再属于原区域")
			}
			if foreignPatterns[savedRoute.Pattern] || foreignIDs[savedRoute.ID] {
				preview.issue("route_conflict", savedRoute.ID, "历史路由已被其他规则或应用占用，不能直接覆盖")
			}
		}
	}
}
