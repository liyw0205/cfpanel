package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var ErrWorkerUpdateUnsupported = errors.New("当前 Worker 的代码或配置暂不能完整保留，未提交更新")
var ErrWorkerVersionConflict = errors.New("当前部署与最新上传版本不一致，可能存在未部署版本、回滚或流量分配；为避免继承错误配置，暂不支持编辑，请先确认当前部署")
var ErrWorkerUpdateChanged = errors.New("Worker 代码或配置已经变化，请重新读取后确认更新")
var workerVersionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidWorkerVersionID(value string) bool { return workerVersionIDPattern.MatchString(value) }

// An omitted binding is inherited. Deletion is always explicit, including for secrets.
type WorkerBindingChange struct {
	Name   string `json:"name"`
	Action string `json:"action"`
	Type   string `json:"type,omitempty"`
	Value  string `json:"value,omitempty"`
}

type WorkerUpdateInput struct {
	Source               *string                     `json:"source,omitempty"`
	Bundle               *WorkerBundle               `json:"bundle,omitempty"`
	Bindings             []WorkerBindingChange       `json:"bindings"`
	Resources            []WorkerResourceChange      `json:"resources,omitempty"`
	Services             []WorkerServiceChange       `json:"services,omitempty"`
	Queues               []WorkerQueueChange         `json:"queues,omitempty"`
	DurableObjects       []WorkerDurableObjectChange `json:"durableObjects,omitempty"`
	DurableObjectClasses []WorkerDurableObjectClass  `json:"durableObjectClasses,omitempty"`
	Assets               *WorkerAssets               `json:"assets,omitempty"`
	Compatibility        *WorkerCompatibility        `json:"compatibility,omitempty"`
	ScriptSettings       *WorkerScriptSettingsChange `json:"scriptSettings,omitempty"`
}

type WorkerScriptSettingsChange struct {
	Logpush                *bool                          `json:"logpush,omitempty"`
	Tags                   *[]string                      `json:"tags,omitempty"`
	TailConsumers          *[]WorkerTailConsumer          `json:"tailConsumers,omitempty"`
	StreamingTailConsumers *[]WorkerStreamingTailConsumer `json:"streamingTailConsumers,omitempty"`
	Observability          *WorkerObservabilityChange     `json:"observability,omitempty"`
}

type WorkerObservabilityChange struct {
	Enabled          *bool                          `json:"enabled,omitempty"`
	HeadSamplingRate *float64                       `json:"headSamplingRate,omitempty"`
	Logs             *WorkerObservabilityLogsChange `json:"logs,omitempty"`
}

type WorkerObservabilityLogsChange struct {
	Enabled        *bool `json:"enabled,omitempty"`
	InvocationLogs *bool `json:"invocationLogs,omitempty"`
}

type WorkerCompatibility struct {
	Date  string   `json:"date"`
	Flags []string `json:"flags"`
}

type WorkerEditState struct {
	Worker         Worker       `json:"worker"`
	Source         string       `json:"source"`
	ModuleName     string       `json:"moduleName"`
	VersionID      string       `json:"versionId"`
	DeploymentID   string       `json:"deploymentId"`
	Fingerprint    string       `json:"fingerprint"`
	SourceSHA256   string       `json:"sourceSha256"`
	SettingsSHA256 string       `json:"settingsSha256"`
	Bundle         WorkerBundle `json:"bundle"`
	BundleSHA256   string       `json:"bundleSha256"`
}

// This contains plaintext inputs and must never be serialized to tasks or state files.
type WorkerUpdatePlan struct {
	SourceSHA256         string
	SettingsSHA256       string
	NeedsAcceptance      bool
	BundleSHA256         string
	MainModule           string
	HasStreamingTail     bool
	Assets               *WorkerAssetsSummary
	LiveExports          map[string]WorkerLiveExport
	DurableObjectClasses []WorkerDurableObjectClass
	bundle               WorkerBundle
	metadata             map[string]json.RawMessage
	expectedSettings     json.RawMessage
}

func ValidateWorkerUpdate(input WorkerUpdateInput) error {
	if input.Source == nil && input.Bundle == nil && len(input.Bindings) == 0 && len(input.Resources) == 0 && len(input.Services) == 0 && len(input.Queues) == 0 && len(input.DurableObjects) == 0 && len(input.DurableObjectClasses) == 0 && input.Assets == nil && input.Compatibility == nil && input.ScriptSettings == nil || len(input.Bindings)+len(input.Resources)+len(input.Services)+len(input.Queues)+len(input.DurableObjects)+len(input.DurableObjectClasses) > 100 {
		return errors.New("请填写要更新的代码或配置")
	}
	if input.Compatibility != nil && validateWorkerCompatibility(input.Compatibility.Date, input.Compatibility.Flags) != nil {
		return errors.New("兼容日期或标记无效；标记最多 32 项且不能重复")
	}
	if input.Bundle != nil && (input.Source != nil || ValidateWorkerBundle(*input.Bundle) != nil) {
		return ErrWorkerBundle
	}
	if input.Source != nil && (strings.TrimSpace(*input.Source) == "" || !utf8.ValidString(*input.Source) || len(*input.Source) > MaxWorkerSourceSize) {
		return errors.New("JavaScript 必须是非空 UTF-8 文本，且不超过 16 MiB")
	}
	if input.ScriptSettings != nil {
		if input.ScriptSettings.Logpush == nil && input.ScriptSettings.Tags == nil && input.ScriptSettings.TailConsumers == nil && input.ScriptSettings.StreamingTailConsumers == nil && input.ScriptSettings.Observability == nil {
			return errors.New("Worker 脚本设置没有可保存的字段")
		}
		if tags := input.ScriptSettings.Tags; tags != nil {
			if len(*tags) > 10 {
				return errors.New("Worker 标签最多 10 项")
			}
			seenTags := map[string]bool{}
			for _, tag := range *tags {
				if tag == "" || len(tag) > 100 || !utf8.ValidString(tag) || strings.TrimSpace(tag) != tag || strings.ContainsAny(tag, "\r\n\x00") || seenTags[tag] {
					return errors.New("Worker 标签为空、重复或无效")
				}
				seenTags[tag] = true
			}
		}
		if consumers := input.ScriptSettings.TailConsumers; consumers != nil {
			if len(*consumers) > 100 {
				return errors.New("Tail Consumer 最多 100 项")
			}
			seenConsumers := map[string]bool{}
			for _, consumer := range *consumers {
				key := consumer.Service + "\x00" + consumer.Environment + "\x00" + consumer.Namespace
				if !ValidWorkerName(consumer.Service) || len(consumer.Environment) > 100 || len(consumer.Namespace) > 100 || !utf8.ValidString(consumer.Environment+consumer.Namespace) || strings.ContainsAny(consumer.Environment+consumer.Namespace, "\r\n\x00") || seenConsumers[key] {
					return errors.New("Tail Consumer 名称无效或重复")
				}
				seenConsumers[key] = true
			}
		}
		if consumers := input.ScriptSettings.StreamingTailConsumers; consumers != nil && !validWorkerStreamingTailConsumers(*consumers) {
			return errors.New("Streaming Tail Consumer 名称无效或重复，最多 100 项")
		}
		if observation := input.ScriptSettings.Observability; observation != nil {
			if observation.HeadSamplingRate != nil && (math.IsNaN(*observation.HeadSamplingRate) || math.IsInf(*observation.HeadSamplingRate, 0) || *observation.HeadSamplingRate < 0 || *observation.HeadSamplingRate > 1) {
				return errors.New("采样比例必须在 0 到 1 之间")
			}
			if observation.Enabled == nil && observation.HeadSamplingRate == nil && observation.Logs == nil {
				return errors.New("Observability 设置没有可保存的字段")
			}
			if observation.Logs != nil && observation.Logs.Enabled == nil && observation.Logs.InvocationLogs == nil {
				return errors.New("Worker 日志设置没有可保存的字段")
			}
		}
	}
	seen := map[string]bool{}
	if input.Assets != nil {
		if err := ValidateWorkerAssets(*input.Assets); err != nil {
			return err
		}
		if input.Assets.Binding != "" {
			seen[input.Assets.Binding] = true
		}
	}
	for _, change := range input.Bindings {
		if !ValidWorkerBindingName(change.Name) || seen[change.Name] {
			return errors.New("变量名称无效或重复")
		}
		seen[change.Name] = true
		switch change.Action {
		case "set":
			if !ValidWorkerVariableValue(change.Type, change.Value) {
				return errors.New("变量类型或值无效")
			}
		case "delete":
			if change.Type != "" || change.Value != "" {
				return errors.New("删除变量不能同时提交值或类型")
			}
		default:
			return errors.New("变量操作必须是设置或删除")
		}
	}
	for _, change := range input.Resources {
		if !ValidWorkerBindingName(change.Name) || seen[change.Name] || !IsWorkerResource(change.Type) {
			return ErrWorkerResource
		}
		seen[change.Name] = true
		switch change.Action {
		case "set":
			if !ValidResourceReference(change.Type, change.Resource, change.Jurisdiction) {
				return ErrWorkerResource
			}
		case "delete":
			if change.Resource != "" || change.Jurisdiction != "" {
				return ErrWorkerResource
			}
		default:
			return ErrWorkerResource
		}
	}
	for _, change := range input.Services {
		if !ValidWorkerBindingName(change.Name) || seen[change.Name] {
			return ErrWorkerService
		}
		seen[change.Name] = true
		if change.Action == "set" {
			if !ValidWorkerService(change.Service, change.Entrypoint) {
				return ErrWorkerService
			}
		} else if change.Action != "delete" || change.Service != "" || change.Entrypoint != "" {
			return ErrWorkerService
		}
	}
	for _, change := range input.Queues {
		if !ValidWorkerBindingName(change.Name) || seen[change.Name] {
			return ErrWorkerQueue
		}
		seen[change.Name] = true
		if change.Action == "set" {
			if !ValidWorkerQueueName(change.QueueName) || !ValidAccountID(change.QueueID) || !ValidWorkerQueueDelay(change.DeliveryDelay) {
				return ErrWorkerQueue
			}
		} else if change.Action != "delete" || change.QueueName != "" || change.QueueID != "" || change.DeliveryDelay != nil {
			return ErrWorkerQueue
		}
	}
	for _, change := range input.DurableObjects {
		if !ValidWorkerBindingName(change.Name) || seen[change.Name] {
			return ErrWorkerDurableObject
		}
		seen[change.Name] = true
		if change.Action == "set" {
			if !ValidWorkerDurableObject(change.NamespaceID, change.ClassName, change.ScriptName) {
				return ErrWorkerDurableObject
			}
		} else if change.Action != "delete" || change.NamespaceID != "" || change.ClassName != "" || change.ScriptName != "" {
			return ErrWorkerDurableObject
		}
	}
	if len(input.DurableObjectClasses) > 0 {
		reserved := make([]UploadBinding, 0, len(seen))
		for name := range seen {
			reserved = append(reserved, UploadBinding{Name: name})
		}
		if err := ValidateWorkerDurableObjectClasses(input.DurableObjectClasses, reserved, ""); err != nil {
			return err
		}
	}
	return nil
}

func workerDigest(value any) string {
	data, _ := json.Marshal(value)
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var canonical any
	if decoder.Decode(&canonical) == nil {
		data, _ = json.Marshal(canonical)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Use the complete settings for drift checks. Secret text is not readable and is
// excluded even if an upstream unexpectedly returns it; bindings are order-independent.
func workerSettingsDigest(settings json.RawMessage) (string, error) {
	return workerSettingsDigestWithOptions(settings, true, true)
}

func workerSettingsDigestWithAliases(settings json.RawMessage, normalize bool) (string, error) {
	return workerSettingsDigestWithOptions(settings, normalize, false)
}

func workerSettingsDigestWithOptions(settings json.RawMessage, normalize, sortSets bool) (string, error) {
	var value map[string]json.RawMessage
	if json.Unmarshal(settings, &value) != nil || value == nil {
		return "", ErrWorkerUpdateUnsupported
	}
	bindings, err := workerRawBindings(value["bindings"])
	if err != nil {
		return "", err
	}
	for name, raw := range bindings {
		var binding map[string]json.RawMessage
		_ = json.Unmarshal(raw, &binding)
		var kind string
		_ = json.Unmarshal(binding["type"], &kind)
		if kind == "secret_text" || kind == "secret_key" {
			delete(binding, "text")
			delete(binding, "value")
			delete(binding, "key_base64")
		}
		if normalize {
			if err := normalizeResourceBinding(binding); err != nil {
				return "", err
			}
		}
		bindings[name], _ = json.Marshal(binding)
	}
	value["bindings"], _ = json.Marshal(bindings)
	if sortSets {
		for _, field := range []string{"tags", "tail_consumers", "streaming_tail_consumers"} {
			if raw, exists := value[field]; exists {
				var items []json.RawMessage
				if json.Unmarshal(raw, &items) != nil {
					return "", ErrWorkerUpdateUnsupported
				}
				items = append([]json.RawMessage{}, items...)
				slices.SortFunc(items, func(a, b json.RawMessage) int { return strings.Compare(workerDigest(a), workerDigest(b)) })
				value[field], _ = json.Marshal(items)
			}
		}
	}
	return workerDigest(value), nil
}

func workerRawBindings(data json.RawMessage) (map[string]json.RawMessage, error) {
	var items []json.RawMessage
	if len(data) == 0 || json.Unmarshal(data, &items) != nil || len(items) > 1000 {
		return nil, ErrWorkerUpdateUnsupported
	}
	bindings := make(map[string]json.RawMessage, len(items))
	for _, raw := range items {
		var item struct{ Name, Type string }
		if json.Unmarshal(raw, &item) != nil || item.Name == "" || item.Type == "" || bindings[item.Name] != nil {
			return nil, ErrWorkerUpdateUnsupported
		}
		bindings[item.Name] = raw
	}
	return bindings, nil
}

// Inherit on the scripts endpoint resolves against the latest upload, not
// necessarily the deployed version. Never silently promote a draft or a split deployment.
func (c *Client) WorkerActiveVersion(ctx context.Context, token, accountID, name string) (versionID, deploymentID string, err error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return "", "", err
	}
	var versions struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/versions?page=1&per_page=1", nil, &versions); err != nil {
		return "", "", err
	}
	var deployments struct {
		Deployments []struct {
			ID       string `json:"id"`
			Versions []struct {
				ID         string  `json:"version_id"`
				Percentage float64 `json:"percentage"`
			} `json:"versions"`
		} `json:"deployments"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/deployments", nil, &deployments); err != nil {
		return "", "", err
	}
	if len(versions.Items) != 1 || !ValidWorkerVersionID(versions.Items[0].ID) || len(deployments.Deployments) == 0 {
		return "", "", ErrWorkerVersionConflict
	}
	latest := deployments.Deployments[0]
	if !ValidWorkerVersionID(latest.ID) || len(latest.Versions) != 1 || latest.Versions[0].ID != versions.Items[0].ID || latest.Versions[0].Percentage != 100 {
		return "", "", ErrWorkerVersionConflict
	}
	return versions.Items[0].ID, latest.ID, nil
}

func (c *Client) ReadWorkerEditState(ctx context.Context, token, accountID, name string) (WorkerEditState, error) {
	worker, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	if !worker.HasModules {
		return WorkerEditState{}, ErrWorkerUpdateUnsupported
	}
	version, deployment, err := c.WorkerActiveVersion(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	bundle, err := c.ReadWorkerBundle(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	digest, err := workerSettingsDigest(worker.Settings)
	if err != nil {
		return WorkerEditState{}, err
	}
	latest, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	latestDigest, err := workerSettingsDigest(latest.Settings)
	if err != nil || latestDigest != digest || latest.Fingerprint != worker.Fingerprint {
		return WorkerEditState{}, ErrWorkerUpdateChanged
	}
	latestVersion, latestDeployment, err := c.WorkerActiveVersion(ctx, token, accountID, name)
	if err != nil {
		return WorkerEditState{}, err
	}
	if latestVersion != version || latestDeployment != deployment {
		return WorkerEditState{}, ErrWorkerUpdateChanged
	}
	source := WorkerBundleEntry(bundle)
	state := WorkerEditState{Worker: worker, Source: source, ModuleName: bundle.MainModule, VersionID: version, DeploymentID: deployment, Bundle: bundle, BundleSHA256: WorkerBundleHash(bundle)}
	state.SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	state.SettingsSHA256 = digest
	state.Fingerprint = workerDigest([]string{worker.Fingerprint, digest, state.BundleSHA256, version, deployment})
	return state, nil
}

func ValidWorkerModuleName(name string) bool {
	if name == "" || len(name) > 240 || name == "metadata" || name == "." || !utf8.ValidString(name) || strings.Contains(name, ":") || path.IsAbs(name) || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
		return false
	}
	for _, char := range name {
		if char < 32 || char == 127 || char == '\\' || char == '"' {
			return false
		}
	}
	return true
}

func workerTailConsumersEditable(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	var consumers []map[string]json.RawMessage
	if json.Unmarshal(raw, &consumers) != nil || consumers == nil {
		return false
	}
	for _, consumer := range consumers {
		if consumer == nil {
			return false
		}
		for field := range consumer {
			if field != "service" && field != "environment" && field != "namespace" {
				return false
			}
		}
	}
	return true
}

func applyWorkerScriptSettings(settings, metadata map[string]json.RawMessage, change WorkerScriptSettingsChange) error {
	set := func(key string, value any) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return ErrWorkerUpdateUnsupported
		}
		metadata[key], settings[key] = raw, raw
		return nil
	}
	if change.Logpush != nil {
		if err := set("logpush", *change.Logpush); err != nil {
			return err
		}
	}
	if change.Tags != nil {
		if err := set("tags", append([]string{}, (*change.Tags)...)); err != nil {
			return err
		}
	}
	if change.TailConsumers != nil {
		if !workerTailConsumersEditable(settings["tail_consumers"]) {
			return ErrWorkerUpdateUnsupported
		}
		if err := set("tail_consumers", append([]WorkerTailConsumer{}, (*change.TailConsumers)...)); err != nil {
			return err
		}
	}
	if change.StreamingTailConsumers != nil {
		if !workerStreamingTailConsumersEditable(settings["streaming_tail_consumers"]) {
			return ErrWorkerUpdateUnsupported
		}
		if err := set("streaming_tail_consumers", append([]WorkerStreamingTailConsumer{}, (*change.StreamingTailConsumers)...)); err != nil {
			return err
		}
	}
	if change.Observability == nil {
		return nil
	}
	observability := map[string]json.RawMessage{}
	if current := settings["observability"]; len(current) > 0 && string(current) != "null" {
		if json.Unmarshal(current, &observability) != nil || observability == nil {
			return ErrWorkerUpdateUnsupported
		}
	}
	put := func(target map[string]json.RawMessage, key string, value any) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return ErrWorkerUpdateUnsupported
		}
		target[key] = raw
		return nil
	}
	if value := change.Observability.Enabled; value != nil {
		if err := put(observability, "enabled", *value); err != nil {
			return err
		}
	}
	if value := change.Observability.HeadSamplingRate; value != nil {
		if err := put(observability, "head_sampling_rate", *value); err != nil {
			return err
		}
	}
	if change.Observability.Logs != nil {
		logs := map[string]json.RawMessage{}
		if current := observability["logs"]; len(current) > 0 && string(current) != "null" {
			if json.Unmarshal(current, &logs) != nil || logs == nil {
				return ErrWorkerUpdateUnsupported
			}
		}
		if value := change.Observability.Logs.Enabled; value != nil {
			if err := put(logs, "enabled", *value); err != nil {
				return err
			}
		}
		if value := change.Observability.Logs.InvocationLogs; value != nil {
			if err := put(logs, "invocation_logs", *value); err != nil {
				return err
			}
		}
		for _, field := range []string{"enabled", "invocation_logs"} {
			var value bool
			if len(logs[field]) == 0 || string(logs[field]) == "null" || json.Unmarshal(logs[field], &value) != nil {
				return ErrWorkerUpdateUnsupported
			}
		}
		observability["logs"], _ = json.Marshal(logs)
	}
	var enabled bool
	if len(observability["enabled"]) == 0 || string(observability["enabled"]) == "null" || json.Unmarshal(observability["enabled"], &enabled) != nil {
		return ErrWorkerUpdateUnsupported
	}
	raw, err := json.Marshal(observability)
	if err != nil {
		return ErrWorkerUpdateUnsupported
	}
	metadata["observability"], settings["observability"] = raw, raw
	return nil
}

func PrepareWorkerUpdate(state WorkerEditState, input WorkerUpdateInput) (WorkerUpdatePlan, error) {
	if err := ValidateWorkerUpdate(input); err != nil {
		return WorkerUpdatePlan{}, err
	}
	if !state.Worker.HasModules || !ValidWorkerModuleName(state.ModuleName) {
		return WorkerUpdatePlan{}, ErrWorkerUpdateUnsupported
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(state.Worker.Settings, &settings) != nil || settings == nil {
		return WorkerUpdatePlan{}, ErrWorkerUpdateUnsupported
	}
	bindings, err := workerRawBindings(settings["bindings"])
	if err != nil {
		return WorkerUpdatePlan{}, err
	}
	metadata := map[string]json.RawMessage{}
	liveExports, err := ReadWorkerLiveExports(state.Worker.Settings)
	if err != nil {
		return WorkerUpdatePlan{}, err
	}
	newClasses := map[string]WorkerDurableObjectClass{}
	if len(input.DurableObjectClasses) > 0 {
		originalExports := liveExports
		liveExports = WorkerOriginalLiveExports(liveExports, nil)
		for _, class := range input.DurableObjectClasses {
			if _, exists := originalExports[class.ClassName]; exists || bindings[class.Name] != nil {
				return WorkerUpdatePlan{}, ErrWorkerDurableObjectClass
			}
			for _, raw := range bindings {
				var binding struct {
					Type       string
					ClassName  string `json:"class_name"`
					ScriptName string `json:"script_name"`
				}
				_ = json.Unmarshal(raw, &binding)
				if binding.Type == "durable_object_namespace" && binding.ClassName == class.ClassName && (binding.ScriptName == "" || binding.ScriptName == state.Worker.Name) {
					return WorkerUpdatePlan{}, ErrWorkerDurableObjectClass
				}
			}
			liveExports[class.ClassName] = WorkerLiveExport{Type: "durable-object", Storage: "sqlite"}
			newClasses[class.Name] = class
		}
		if !ValidWorkerClassUpdate(liveExports, input.DurableObjectClasses) {
			return WorkerUpdatePlan{}, ErrWorkerDurableObjectClass
		}
	}
	for key, value := range settings {
		switch key {
		case "bindings", "migration_tag", "preview_urls", "workers_dev":
			// Migration state and routing are not script-upload inputs.
		case "compatibility_date", "compatibility_flags", "usage_model", "logpush", "tail_consumers", "streaming_tail_consumers", "limits", "placement", "observability", "tags", "annotations", "cache_options", "exports":
			metadata[key] = value
		default:
			// Unknown settings must not be silently reset by a full script upload.
			return WorkerUpdatePlan{}, ErrWorkerUpdateUnsupported
		}
	}
	if state.Worker.CompatibilityDate == "" {
		return WorkerUpdatePlan{}, ErrWorkerUpdateUnsupported
	}
	if len(newClasses) > 0 {
		metadata["exports"], _ = json.Marshal(liveExports)
		settings["exports"] = metadata["exports"]
	}
	if input.Compatibility != nil {
		metadata["compatibility_date"], _ = json.Marshal(input.Compatibility.Date)
		metadata["compatibility_flags"], _ = json.Marshal(append([]string{}, input.Compatibility.Flags...))
		settings["compatibility_date"] = metadata["compatibility_date"]
		settings["compatibility_flags"] = metadata["compatibility_flags"]
	}
	if input.ScriptSettings != nil {
		if err := applyWorkerScriptSettings(settings, metadata, *input.ScriptSettings); err != nil {
			return WorkerUpdatePlan{}, err
		}
	}
	changes := map[string]WorkerBindingChange{}
	for _, change := range input.Bindings {
		if previous := bindings[change.Name]; previous != nil {
			var item struct{ Type string }
			_ = json.Unmarshal(previous, &item)
			if item.Type == "json" && change.Action == "set" && change.Type != "json" {
				return WorkerUpdatePlan{}, errors.New("JSON 变量只能明确替换为 JSON，不能转为普通变量或 Secret")
			}
			if item.Type != "plain_text" && item.Type != "secret_text" && !(item.Type == "json" && EditableWorkerJSON(previous)) {
				return WorkerUpdatePlan{}, errors.New("此绑定是资源或其他配置，不能作为普通变量修改或删除")
			}
		} else if change.Action == "delete" {
			return WorkerUpdatePlan{}, ErrWorkerUpdateChanged
		}
		changes[change.Name] = change
	}
	resourceChanges := map[string]WorkerResourceChange{}
	for _, change := range input.Resources {
		if previous := bindings[change.Name]; previous != nil {
			var item struct{ Type string }
			_ = json.Unmarshal(previous, &item)
			if item.Type != change.Type || !editableResourceBinding(previous) {
				return WorkerUpdatePlan{}, ErrWorkerResource
			}
		} else if change.Action == "delete" {
			return WorkerUpdatePlan{}, ErrWorkerUpdateChanged
		}
		resourceChanges[change.Name] = change
	}
	serviceChanges := map[string]WorkerServiceChange{}
	for _, change := range input.Services {
		if previous := bindings[change.Name]; previous != nil {
			if !EditableWorkerService(previous) {
				return WorkerUpdatePlan{}, ErrWorkerService
			}
		} else if change.Action == "delete" {
			return WorkerUpdatePlan{}, ErrWorkerUpdateChanged
		}
		serviceChanges[change.Name] = change
	}
	durableObjectChanges := map[string]WorkerDurableObjectChange{}
	queueChanges := map[string]WorkerQueueChange{}
	for _, change := range input.Queues {
		if previous := bindings[change.Name]; previous != nil {
			if !EditableWorkerQueue(previous) {
				return WorkerUpdatePlan{}, ErrWorkerQueue
			}
		} else if change.Action == "delete" {
			return WorkerUpdatePlan{}, ErrWorkerUpdateChanged
		}
		queueChanges[change.Name] = change
	}
	for _, change := range input.DurableObjects {
		if previous := bindings[change.Name]; previous != nil {
			if !EditableWorkerDurableObject(previous) {
				return WorkerUpdatePlan{}, ErrWorkerDurableObject
			}
		} else if change.Action == "delete" {
			return WorkerUpdatePlan{}, ErrWorkerUpdateChanged
		}
		durableObjectChanges[change.Name] = change
	}
	bundle := state.Bundle
	if len(bundle.Modules) == 0 {
		bundle = SingleWorkerBundle(state.ModuleName, state.Source)
	}
	bundle.Modules = append([]WorkerModule(nil), bundle.Modules...)
	if input.Source != nil {
		for i := range bundle.Modules {
			if bundle.Modules[i].Name == bundle.MainModule {
				bundle.Modules[i].Content = []byte(*input.Source)
			}
		}
	}
	if input.Bundle != nil {
		bundle = *input.Bundle
	}
	if err := ValidateWorkerBundle(bundle); err != nil {
		return WorkerUpdatePlan{}, err
	}
	plan := WorkerUpdatePlan{bundle: bundle, metadata: metadata, MainModule: bundle.MainModule, BundleSHA256: WorkerBundleHash(bundle), LiveExports: liveExports, DurableObjectClasses: append([]WorkerDurableObjectClass(nil), input.DurableObjectClasses...)}
	if input.Assets != nil {
		summary := SummarizeWorkerAssets(*input.Assets)
		plan.Assets, plan.NeedsAcceptance = &summary, true
		for name, raw := range bindings {
			var item struct{ Type string }
			_ = json.Unmarshal(raw, &item)
			if item.Type == "assets" && name != summary.Binding || name == summary.Binding && item.Type != "assets" {
				return WorkerUpdatePlan{}, ErrWorkerAssets
			}
		}
		if summary.Binding != "" && bindings[summary.Binding] == nil {
			bindings[summary.Binding], _ = json.Marshal(map[string]string{"name": summary.Binding, "type": "assets"})
		}
	}
	uploadBindings := []any{}
	expectedBindings := map[string]json.RawMessage{}
	names := make([]string, 0, len(bindings)+len(changes))
	for name := range bindings {
		names = append(names, name)
	}
	for name := range changes {
		if bindings[name] == nil {
			names = append(names, name)
		}
	}
	for name := range resourceChanges {
		if bindings[name] == nil {
			names = append(names, name)
		}
	}
	for name := range serviceChanges {
		if bindings[name] == nil {
			names = append(names, name)
		}
	}
	for name := range durableObjectChanges {
		if bindings[name] == nil {
			names = append(names, name)
		}
	}
	for name := range queueChanges {
		if bindings[name] == nil {
			names = append(names, name)
		}
	}
	for name := range newClasses {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if class, ok := newClasses[name]; ok {
			binding := map[string]string{"name": name, "type": "durable_object_namespace", "class_name": class.ClassName}
			uploadBindings = append(uploadBindings, binding)
			expectedBindings[name], _ = json.Marshal(binding)
		} else if plan.Assets != nil && name == plan.Assets.Binding {
			uploadBindings = append(uploadBindings, map[string]string{"name": name, "type": "assets"})
			expectedBindings[name] = bindings[name]
		} else if change, ok := durableObjectChanges[name]; ok {
			if change.Action == "delete" {
				continue
			}
			binding := uploadBindingMetadata(durableObjectUpload(change))
			uploadBindings = append(uploadBindings, binding)
			// The API resolves this read-only identifier from class/script; verify the selected namespace too.
			binding = uploadBindingMetadata(durableObjectUpload(change))
			binding["namespace_id"] = change.NamespaceID
			expectedBindings[name], _ = json.Marshal(binding)
		} else if change, ok := queueChanges[name]; ok {
			if change.Action == "delete" {
				continue
			}
			binding := uploadBindingMetadata(UploadBinding{Name: name, Type: "queue", QueueName: change.QueueName, QueueID: change.QueueID, DeliveryDelay: change.DeliveryDelay})
			uploadBindings = append(uploadBindings, binding)
			expectedBindings[name], _ = json.Marshal(binding)
		} else if change, ok := serviceChanges[name]; ok {
			if change.Action == "delete" {
				continue
			}
			binding := uploadBindingMetadata(UploadBinding{Name: name, Type: "service", Service: change.Service, Entrypoint: change.Entrypoint})
			uploadBindings = append(uploadBindings, binding)
			expectedBindings[name], _ = json.Marshal(binding)
		} else if change, ok := resourceChanges[name]; ok {
			if change.Action == "delete" {
				continue
			}
			binding := uploadBindingMetadata(UploadBinding{Name: name, Type: change.Type, Resource: change.Resource, Jurisdiction: change.Jurisdiction})
			uploadBindings = append(uploadBindings, binding)
			expectedBindings[name], _ = json.Marshal(binding)
		} else if change, ok := changes[name]; ok {
			if change.Action == "delete" {
				continue
			}
			binding := uploadBindingMetadata(UploadBinding{Name: name, Type: change.Type, Value: change.Value})
			uploadBindings = append(uploadBindings, binding)
			expectedBindings[name], _ = json.Marshal(binding)
			plan.NeedsAcceptance = plan.NeedsAcceptance || change.Type == "secret_text"
		} else {
			uploadBindings = append(uploadBindings, map[string]string{"name": name, "type": "inherit"})
			expectedBindings[name] = bindings[name]
			var binding struct{ Type string }
			_ = json.Unmarshal(bindings[name], &binding)
			// Opaque bindings cannot prove preservation merely by matching their names.
			switch binding.Type {
			case "plain_text", "json", "kv_namespace", "d1", "r2_bucket":
			default:
				plan.NeedsAcceptance = true
			}
		}
	}
	if len(uploadBindings) > 1000 {
		return WorkerUpdatePlan{}, ErrWorkerUpdateUnsupported
	}
	if len(newClasses) > 0 && len(uploadBindings) > 100 {
		return WorkerUpdatePlan{}, ErrWorkerDurableObjectClass
	}
	metadata["bindings"], _ = json.Marshal(uploadBindings)
	metadata["main_module"], _ = json.Marshal(bundle.MainModule)
	metadata["keep_assets"] = json.RawMessage("true")
	expected := make([]json.RawMessage, 0, len(expectedBindings))
	for _, name := range names {
		if binding := expectedBindings[name]; binding != nil {
			expected = append(expected, binding)
		}
	}
	settings["bindings"], _ = json.Marshal(expected)
	expectedSettings, _ := json.Marshal(settings)
	if len(newClasses) > 0 {
		plan.SettingsSHA256, err = workerClassUpdateDigest(expectedSettings, state.Worker.Name, input.DurableObjectClasses)
	} else {
		plan.SettingsSHA256, err = workerSettingsDigest(expectedSettings)
	}
	if err != nil {
		return WorkerUpdatePlan{}, err
	}
	plan.SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(WorkerBundleEntry(bundle))))
	plan.expectedSettings = expectedSettings
	_, plan.HasStreamingTail = settings["streaming_tail_consumers"]
	return plan, nil
}

func (c *Client) UploadWorkerUpdate(ctx context.Context, token, accountID, name string, plan WorkerUpdatePlan, assetsJWT ...string) error {
	_, err := c.UploadWorkerUpdateWithExports(ctx, token, accountID, name, plan, assetsJWT...)
	return err
}

func (c *Client) UploadWorkerUpdateWithExports(ctx context.Context, token, accountID, name string, plan WorkerUpdatePlan, assetsJWT ...string) (*WorkerExportsReconciliation, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || token == "" || len(plan.metadata) == 0 {
		return nil, ErrWorkerUpdateUnsupported
	}
	metadata := plan.metadata
	if plan.Assets != nil {
		if len(assetsJWT) != 1 || !validAssetsJWT(assetsJWT[0]) {
			return nil, ErrWorkerAssets
		}
		metadata = make(map[string]json.RawMessage, len(plan.metadata))
		for key, value := range plan.metadata {
			metadata[key] = value
		}
		delete(metadata, "keep_assets")
		metadata["assets"], _ = json.Marshal(map[string]any{"jwt": assetsJWT[0], "config": plan.Assets.Config})
	}
	// Strict inheritance makes missing bindings a rejection rather than a silent deletion.
	var result struct {
		Reconciliation *WorkerExportsReconciliation `json:"exports_reconciliation"`
	}
	if err := c.uploadWorkerBundleResult(ctx, token, endpoint+"?bindings_inherit=strict", metadata, plan.bundle, nil, &result); err != nil {
		return nil, err
	}
	if plan.LiveExports == nil {
		return nil, nil
	}
	if !ValidWorkerUpdateExportsReconciliation(result.Reconciliation, plan.LiveExports, plan.DurableObjectClasses) {
		return nil, invalidWorkerExportsResponse()
	}
	var bindings []map[string]string
	_ = json.Unmarshal(metadata["bindings"], &bindings)
	secrets := []UploadBinding{}
	for _, binding := range bindings {
		if binding["type"] == "secret_text" {
			secrets = append(secrets, UploadBinding{Type: "secret_text", Value: binding["text"]})
		}
	}
	jwt := ""
	if len(assetsJWT) == 1 {
		jwt = assetsJWT[0]
	}
	redactWorkerExportsNotices(result.Reconciliation, token, jwt, secrets)
	if !ValidWorkerUpdateExportsReconciliation(result.Reconciliation, plan.LiveExports, plan.DurableObjectClasses) {
		return nil, invalidWorkerExportsResponse()
	}
	return result.Reconciliation, nil
}

func WorkerUpdateMatches(state WorkerEditState, sourceSHA256, settingsSHA256 string) bool {
	digest, err := workerSettingsDigest(state.Worker.Settings)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256([]byte(state.Source))) != sourceSHA256 {
		return false
	}
	if digest == settingsSHA256 {
		return true
	}
	// Keep verification compatible with earlier ordered settings and resource aliases.
	ordered, err := workerSettingsDigestWithAliases(state.Worker.Settings, true)
	if err == nil && ordered == settingsSHA256 {
		return true
	}
	legacy, err := workerSettingsDigestWithAliases(state.Worker.Settings, false)
	return err == nil && legacy == settingsSHA256
}
