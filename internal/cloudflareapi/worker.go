package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var workerNamePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
var workerBindingNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
var workerCompatibilityDatePattern = regexp.MustCompile(`^20[0-9]{2}-[0-9]{2}-[0-9]{2}$`)
var workerCompatibilityFlagPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
var ErrWorkerMissing = errors.New("当前账号的 Workers 列表中没有此应用，请刷新列表")

func ValidWorkerName(name string) bool        { return workerNamePattern.MatchString(name) }
func ValidWorkerBindingName(name string) bool { return workerBindingNamePattern.MatchString(name) }

type WorkerBinding struct {
	Name                  string          `json:"name"`
	Type                  string          `json:"type"`
	Text                  *string         `json:"text,omitempty"`
	Value                 json.RawMessage `json:"value,omitempty"`
	Resource              string          `json:"resource,omitempty"`
	Jurisdiction          string          `json:"jurisdiction,omitempty"`
	ResourceEditable      bool            `json:"resourceEditable,omitempty"`
	Service               string          `json:"service,omitempty"`
	Entrypoint            string          `json:"entrypoint,omitempty"`
	ServiceEditable       bool            `json:"serviceEditable,omitempty"`
	QueueName             string          `json:"queueName,omitempty"`
	DeliveryDelay         *int            `json:"deliveryDelay,omitempty"`
	QueueEditable         bool            `json:"queueEditable,omitempty"`
	NamespaceID           string          `json:"namespaceId,omitempty"`
	ClassName             string          `json:"className,omitempty"`
	ScriptName            string          `json:"scriptName,omitempty"`
	DurableObjectEditable bool            `json:"durableObjectEditable,omitempty"`
	Sensitive             bool            `json:"sensitive"`
	VariableEditable      bool            `json:"variableEditable,omitempty"`
	ValueSHA256           string          `json:"-"`
}

type Worker struct {
	Name               string               `json:"name"`
	ETag               string               `json:"etag"`
	Tag                string               `json:"tag"`
	ModifiedAt         string               `json:"modifiedAt"`
	HasModules         bool                 `json:"hasModules"`
	HasAssets          bool                 `json:"hasAssets"`
	CompatibilityDate  string               `json:"compatibilityDate"`
	CompatibilityFlags []string             `json:"compatibilityFlags"`
	Bindings           []WorkerBinding      `json:"bindings"`
	ScriptSettings     WorkerScriptSettings `json:"scriptSettings"`
	Fingerprint        string               `json:"fingerprint"`
	Settings           json.RawMessage      `json:"-"`
}

type WorkerScriptSettings struct {
	Logpush                        *bool                                   `json:"logpush,omitempty"`
	Tags                           *[]string                               `json:"tags,omitempty"`
	TailConsumers                  *[]WorkerTailConsumer                   `json:"tail_consumers,omitempty"`
	TailConsumersEditable          bool                                    `json:"tailConsumersEditable"`
	StreamingTailConsumers         *[]WorkerStreamingTailConsumer          `json:"streaming_tail_consumers,omitempty"`
	StreamingTailConsumersEditable bool                                    `json:"streamingTailConsumersEditable"`
	Observability                  WorkerSettingField[WorkerObservability] `json:"observability,omitzero"`
	ObservabilityEditable          bool                                    `json:"observabilityEditable"`
}

type WorkerTailConsumer struct {
	Service     string `json:"service"`
	Environment string `json:"environment,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
}

type WorkerObservability struct {
	Enabled           WorkerSettingField[bool]                      `json:"enabled,omitzero"`
	HeadSamplingRate  WorkerSettingField[float64]                   `json:"head_sampling_rate,omitzero"`
	RedactQueryString WorkerSettingField[bool]                      `json:"redact_query_string,omitzero"`
	Agents            WorkerSettingField[WorkerObservabilityAgents] `json:"agents,omitzero"`
	Issues            WorkerSettingField[WorkerObservabilityIssues] `json:"issues,omitzero"`
	Logs              WorkerSettingField[WorkerObservabilityLogs]   `json:"logs,omitzero"`
	Traces            WorkerSettingField[WorkerObservabilityTraces] `json:"traces,omitzero"`
}

type WorkerObservabilityAgents struct {
	Enabled          WorkerSettingField[bool]    `json:"enabled,omitzero"`
	HeadSamplingRate WorkerSettingField[float64] `json:"head_sampling_rate,omitzero"`
	Persist          WorkerSettingField[bool]    `json:"persist,omitzero"`
}

type WorkerObservabilityIssues struct {
	Enabled WorkerSettingField[bool] `json:"enabled,omitzero"`
}

type WorkerObservabilityLogs struct {
	Enabled          WorkerSettingField[bool]     `json:"enabled,omitzero"`
	InvocationLogs   WorkerSettingField[bool]     `json:"invocation_logs,omitzero"`
	HeadSamplingRate WorkerSettingField[float64]  `json:"head_sampling_rate,omitzero"`
	Persist          WorkerSettingField[bool]     `json:"persist,omitzero"`
	Destinations     WorkerSettingField[[]string] `json:"destinations,omitzero"`
}

type WorkerObservabilityTraces struct {
	Enabled           WorkerSettingField[bool]     `json:"enabled,omitzero"`
	HeadSamplingRate  WorkerSettingField[float64]  `json:"head_sampling_rate,omitzero"`
	Persist           WorkerSettingField[bool]     `json:"persist,omitzero"`
	Destinations      WorkerSettingField[[]string] `json:"destinations,omitzero"`
	PropagationPolicy WorkerSettingField[string]   `json:"propagation_policy,omitzero"`
}

type UploadBinding struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Value         string `json:"value"`
	Resource      string `json:"resource,omitempty"`
	Jurisdiction  string `json:"jurisdiction,omitempty"`
	Service       string `json:"service,omitempty"`
	Entrypoint    string `json:"entrypoint,omitempty"`
	NamespaceID   string `json:"namespaceId,omitempty"`
	ClassName     string `json:"className,omitempty"`
	ScriptName    string `json:"scriptName,omitempty"`
	QueueName     string `json:"queueName,omitempty"`
	QueueID       string `json:"queueId,omitempty"`
	DeliveryDelay *int   `json:"deliveryDelay,omitempty"`
}

const MaxWorkerSourceSize = 16 << 20

func ValidateWorkerUpload(name, source, compatibilityDate string, flags []string, bindings []UploadBinding) error {
	if !ValidWorkerName(name) || strings.TrimSpace(source) == "" || !utf8.ValidString(source) || len(source) > MaxWorkerSourceSize || len(bindings) > 100 {
		return errors.New("invalid Worker deployment input")
	}
	if err := validateWorkerCompatibility(compatibilityDate, flags); err != nil {
		return err
	}
	seen := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		if !workerBindingNamePattern.MatchString(binding.Name) || seen[binding.Name] || !validUploadBinding(binding) {
			return errors.New("invalid Worker binding")
		}
		seen[binding.Name] = true
	}
	return nil
}

func validateWorkerCompatibility(date string, flags []string) error {
	if !workerCompatibilityDatePattern.MatchString(date) {
		return errors.New("invalid Worker compatibility date")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return errors.New("invalid Worker compatibility date")
	}
	if len(flags) > 32 {
		return errors.New("invalid Worker compatibility flags")
	}
	seenFlags := make(map[string]bool, len(flags))
	for _, flag := range flags {
		if !workerCompatibilityFlagPattern.MatchString(flag) || seenFlags[flag] {
			return errors.New("invalid Worker compatibility flag")
		}
		seenFlags[flag] = true
	}
	return nil
}

func (c *Client) CreateWorker(ctx context.Context, token, accountID, name, source, compatibilityDate string, flags []string, bindings []UploadBinding) error {
	return c.CreateWorkerBundle(ctx, token, accountID, name, SingleWorkerBundle("index.js", source), compatibilityDate, flags, bindings)
}

func (c *Client) CreateWorkerBundle(ctx context.Context, token, accountID, name string, bundle WorkerBundle, compatibilityDate string, flags []string, bindings []UploadBinding) error {
	return c.CreateWorkerBundleWithAssets(ctx, token, accountID, name, bundle, compatibilityDate, flags, bindings, nil, "")
}

func (c *Client) CreateWorkerBundleWithAssets(ctx context.Context, token, accountID, name string, bundle WorkerBundle, compatibilityDate string, flags []string, bindings []UploadBinding, assets *WorkerAssets, assetsJWT string) error {
	_, err := c.createWorkerBundle(ctx, token, accountID, name, bundle, compatibilityDate, flags, bindings, assets, assetsJWT, nil)
	return err
}

func (c *Client) createWorkerBundle(ctx context.Context, token, accountID, name string, bundle WorkerBundle, compatibilityDate string, flags []string, bindings []UploadBinding, assets *WorkerAssets, assetsJWT string, classes []WorkerDurableObjectClass) (*WorkerExportsReconciliation, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil || token == "" {
		return nil, errors.New("invalid Worker deployment input")
	}
	if err := ValidateWorkerUpload(name, WorkerBundleEntry(bundle), compatibilityDate, flags, bindings); err != nil {
		return nil, err
	}
	if err := ValidateWorkerBundle(bundle); err != nil {
		return nil, err
	}
	metadataBindings := make([]any, 0, len(bindings))
	for _, binding := range bindings {
		// The upload protocol accepts secret_text bindings in the same atomic deployment.
		metadataBindings = append(metadataBindings, uploadBindingMetadata(binding))
	}
	metadata := map[string]any{"main_module": bundle.MainModule, "compatibility_date": compatibilityDate}
	if len(flags) > 0 {
		metadata["compatibility_flags"] = flags
	}
	if assets != nil {
		if ValidateWorkerAssets(*assets) != nil || !validAssetsJWT(assetsJWT) {
			return nil, ErrWorkerAssets
		}
		for _, binding := range bindings {
			if binding.Name == assets.Binding {
				return nil, ErrWorkerAssets
			}
		}
		if assets.Binding != "" {
			metadataBindings = append(metadataBindings, map[string]string{"name": assets.Binding, "type": "assets"})
		}
		metadata["assets"] = workerAssetsMetadata(*assets, assetsJWT)
	}
	if len(metadataBindings) > 0 {
		metadata["bindings"] = metadataBindings
	}
	assetsBinding := ""
	if assets != nil {
		assetsBinding = assets.Binding
	}
	if len(classes) == 0 {
		return nil, c.uploadWorkerBundle(ctx, token, endpoint, metadata, bundle, http.Header{"If-None-Match": {"*"}})
	}
	if err := ValidateWorkerDurableObjectClasses(classes, bindings, assetsBinding); err != nil {
		return nil, err
	}
	exports := map[string]map[string]string{}
	for _, class := range classes {
		exports[class.ClassName] = map[string]string{"type": "durable-object", "storage": "sqlite"}
		metadataBindings = append(metadataBindings, map[string]string{"name": class.Name, "type": "durable_object_namespace", "class_name": class.ClassName})
	}
	metadata["exports"], metadata["bindings"] = exports, metadataBindings
	var result struct {
		Reconciliation *WorkerExportsReconciliation `json:"exports_reconciliation"`
	}
	if err := c.uploadWorkerBundleResult(ctx, token, endpoint, metadata, bundle, http.Header{"If-None-Match": {"*"}}, &result); err != nil {
		return nil, err
	}
	if !ValidWorkerExportsReconciliation(result.Reconciliation, classes) {
		return nil, invalidWorkerExportsResponse()
	}
	redactWorkerExportsNotices(result.Reconciliation, token, assetsJWT, bindings)
	if !ValidWorkerExportsReconciliation(result.Reconciliation, classes) {
		return nil, invalidWorkerExportsResponse()
	}
	return result.Reconciliation, nil
}

// WorkerSourceHash reads only the single-module format deployed by this panel.
// Unknown modules never count as a matching upload, and source is not returned to logs.
func (c *Client) WorkerSourceHash(ctx context.Context, token, accountID, name string) (string, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return "", err
	}
	res, err := c.request(ctx, token, http.MethodGet, endpoint, "", nil, http.Header{"Accept": {"application/javascript"}})
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", &Error{Status: res.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxWorkerSourceSize+(64<<10)+1))
	if err != nil || len(data) > MaxWorkerSourceSize+(64<<10) {
		return "", &Error{Status: http.StatusOK}
	}
	media, params, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil {
		return "", &Error{Status: http.StatusOK}
	}
	source := data
	switch media {
	case "application/javascript", "text/javascript", "application/javascript+module":
	case "multipart/form-data":
		reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "index.js" {
			return "", &Error{Status: http.StatusOK}
		}
		source, err = io.ReadAll(part)
		if err != nil {
			return "", &Error{Status: http.StatusOK}
		}
		if _, err := reader.NextPart(); err != io.EOF {
			return "", &Error{Status: http.StatusOK}
		}
	default:
		return "", &Error{Status: http.StatusOK}
	}
	if len(source) > MaxWorkerSourceSize {
		return "", &Error{Status: http.StatusOK}
	}
	return fmt.Sprintf("%x", sha256.Sum256(source)), nil
}

func workerEndpoint(accountID, name string) (string, error) {
	if !ValidAccountID(accountID) || !ValidWorkerName(name) {
		return "", errors.New("invalid Worker identity")
	}
	return "/accounts/" + accountID + "/workers/scripts/" + url.PathEscape(name), nil
}

func (c *Client) ReadWorker(ctx context.Context, token, accountID, name string) (Worker, error) {
	endpoint, err := workerEndpoint(accountID, name)
	if err != nil {
		return Worker{}, err
	}
	items, err := c.ListApplications(ctx, token, accountID, "workers")
	if err != nil {
		return Worker{}, err
	}
	var worker Worker
	for _, item := range items {
		if item.Name == name {
			worker = Worker{Name: name, ETag: item.ETag, Tag: item.Tag, ModifiedAt: item.ModifiedAt, HasModules: item.HasModules, HasAssets: item.HasAssets}
			break
		}
	}
	if worker.Name == "" {
		return Worker{}, ErrWorkerMissing
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, endpoint+"/settings", nil, &worker.Settings); err != nil {
		return Worker{}, err
	}
	return readWorkerSettings(worker)
}

func readWorkerSettings(worker Worker) (Worker, error) {
	if len(worker.Settings) == 0 || len(worker.Settings) > 1<<20 {
		return Worker{}, &Error{Status: http.StatusOK}
	}
	var settings struct {
		Date     string            `json:"compatibility_date"`
		Flags    []string          `json:"compatibility_flags"`
		Bindings []json.RawMessage `json:"bindings"`
	}
	if json.Unmarshal(worker.Settings, &settings) != nil || len(settings.Bindings) > 1000 {
		return Worker{}, &Error{Status: 200}
	}
	if json.Unmarshal(worker.Settings, &worker.ScriptSettings) != nil {
		return Worker{}, &Error{Status: http.StatusOK}
	}
	var rawSettings map[string]json.RawMessage
	_ = json.Unmarshal(worker.Settings, &rawSettings)
	worker.ScriptSettings.TailConsumersEditable = workerTailConsumersEditable(rawSettings["tail_consumers"])
	worker.ScriptSettings.StreamingTailConsumersEditable = workerStreamingTailConsumersEditable(rawSettings["streaming_tail_consumers"])
	worker.ScriptSettings.ObservabilityEditable = workerObservabilityEditable(rawSettings["observability"])
	worker.CompatibilityDate, worker.CompatibilityFlags = settings.Date, settings.Flags
	worker.Bindings = []WorkerBinding{}
	fingerprintBindings := make([]any, 0, len(settings.Bindings))
	seen := map[string]bool{}
	for _, raw := range settings.Bindings {
		var binding struct {
			Name          string          `json:"name"`
			Type          string          `json:"type"`
			Text          *string         `json:"text"`
			Value         json.RawMessage `json:"json"`
			NamespaceID   string          `json:"namespace_id"`
			DatabaseID    string          `json:"id"`
			DatabaseIDNew string          `json:"database_id"`
			BucketName    string          `json:"bucket_name"`
			Jurisdiction  string          `json:"jurisdiction"`
			Service       string          `json:"service"`
			Entrypoint    string          `json:"entrypoint"`
			ClassName     string          `json:"class_name"`
			ScriptName    string          `json:"script_name"`
			QueueName     string          `json:"queue_name"`
		}
		if json.Unmarshal(raw, &binding) != nil || binding.Name == "" || binding.Type == "" || seen[binding.Name] {
			return Worker{}, &Error{Status: 200}
		}
		seen[binding.Name] = true
		view := WorkerBinding{Name: binding.Name, Type: binding.Type}
		fingerprintBinding := map[string]any{"name": binding.Name, "type": binding.Type}
		switch binding.Type {
		case "plain_text":
			view.Text = binding.Text
			if binding.Text != nil {
				fingerprintBinding["text"] = *binding.Text
			}
		case "json":
			// Existing JSON values remain private; only an explicit full replacement is editable.
			view.Sensitive = true
			view.VariableEditable = EditableWorkerJSON(raw)
			view.ValueSHA256 = WorkerVariableHash("json", string(binding.Value))
			fingerprintBinding["valueSha256"] = view.ValueSHA256
		case "kv_namespace":
			view.Resource = binding.NamespaceID
			fingerprintBinding["namespace_id"] = binding.NamespaceID
		case "d1":
			if binding.DatabaseIDNew != "" {
				if binding.DatabaseID != "" && binding.DatabaseID != binding.DatabaseIDNew {
					return Worker{}, ErrWorkerResource
				}
				binding.DatabaseID = binding.DatabaseIDNew
			}
			view.Resource = binding.DatabaseID
			fingerprintBinding["id"] = binding.DatabaseID
		case "r2_bucket":
			view.Resource = binding.BucketName
			view.Jurisdiction = binding.Jurisdiction
			if view.Jurisdiction == "default" {
				view.Jurisdiction = ""
			}
			fingerprintBinding["bucket_name"] = binding.BucketName
			if view.Jurisdiction != "" {
				fingerprintBinding["jurisdiction"] = view.Jurisdiction
			}
		case "queue":
			if ValidWorkerQueueName(binding.QueueName) {
				view.QueueName = binding.QueueName
				fingerprintBinding["queue_name"] = binding.QueueName
			}
			view.QueueEditable = EditableWorkerQueue(raw)
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(raw, &fields)
			if delay, err := ParseWorkerQueueDelay(fields["delivery_delay"]); err == nil && delay != nil {
				view.DeliveryDelay = delay
				fingerprintBinding["delivery_delay"] = *delay
			}
		case "service":
			if ValidWorkerService(binding.Service, binding.Entrypoint) {
				view.Service, view.Entrypoint = binding.Service, binding.Entrypoint
				fingerprintBinding["service"], fingerprintBinding["entrypoint"] = binding.Service, binding.Entrypoint
			}
			view.ServiceEditable = EditableWorkerService(raw)
		case "durable_object_namespace":
			if ValidWorkerDurableObject(binding.NamespaceID, binding.ClassName, binding.ScriptName) {
				view.NamespaceID, view.ClassName, view.ScriptName = binding.NamespaceID, binding.ClassName, binding.ScriptName
				fingerprintBinding["namespace_id"], fingerprintBinding["class_name"], fingerprintBinding["script_name"] = binding.NamespaceID, binding.ClassName, binding.ScriptName
			}
			view.DurableObjectEditable = EditableWorkerDurableObject(raw)
		default:
			// Unknown bindings can contain credentials; show only their name and type.
			view.Sensitive = true
		}
		view.ResourceEditable = editableResourceBinding(raw)
		worker.Bindings = append(worker.Bindings, view)
		fingerprintBindings = append(fingerprintBindings, fingerprintBinding)
	}
	var canonical any
	if json.Unmarshal(worker.Settings, &canonical) != nil {
		return Worker{}, &Error{Status: 200}
	}
	canonicalMap, ok := canonical.(map[string]any)
	if !ok {
		return Worker{}, &Error{Status: http.StatusOK}
	}
	fingerprintSettings := map[string]any{"bindings": fingerprintBindings}
	for _, key := range []string{"compatibility_date", "compatibility_flags", "usage_model", "logpush", "tags", "tail_consumers", "streaming_tail_consumers", "limits", "placement", "observability", "preview_urls", "workers_dev"} {
		if value, exists := canonicalMap[key]; exists {
			fingerprintSettings[key] = redactWorkerSettings(value)
		}
	}
	data, err := json.Marshal([]any{worker.Name, worker.Tag, worker.ETag, worker.ModifiedAt, fingerprintSettings})
	if err != nil {
		return Worker{}, &Error{Status: 200}
	}
	worker.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
	return worker, nil
}

func redactWorkerSettings(value any) any {
	switch item := value.(type) {
	case map[string]any:
		redacted := make(map[string]any, len(item))
		for key, child := range item {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "credential") || strings.Contains(lower, "private_key") {
				continue
			}
			redacted[key] = redactWorkerSettings(child)
		}
		return redacted
	case []any:
		redacted := make([]any, len(item))
		for i := range item {
			redacted[i] = redactWorkerSettings(item[i])
		}
		return redacted
	default:
		return value
	}
}
