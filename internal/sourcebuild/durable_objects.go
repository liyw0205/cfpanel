package sourcebuild

import (
	"bytes"
	"encoding/json"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

// Source bindings identify a class, not an account-specific namespace ID.
type DurableObjectParams struct {
	Name        string `json:"name"`
	ClassName   string `json:"className"`
	ScriptName  string `json:"scriptName,omitempty"`
	Environment string `json:"environment,omitempty"`
}

func (d *DurableObjectParams) UnmarshalJSON(data []byte) error {
	type plain DurableObjectParams
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return ErrInput
	}
	for _, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return ErrInput
		}
	}
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil {
		return ErrInput
	}
	*d = DurableObjectParams(value)
	return nil
}

func validDurableObjects(params Params) bool {
	if len(params.DurableObjects) == 0 {
		return true
	}
	if params.Target != "workers" || len(params.DurableObjects) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, item := range params.Services {
		seen[item.Name] = true
	}
	for _, item := range params.Queues {
		seen[item.Name] = true
	}
	for _, item := range params.Resources {
		seen[item.Name] = true
	}
	for _, item := range params.Variables {
		seen[item.Name] = true
	}
	count := len(params.Services) + len(params.Queues) + len(params.Resources) + len(params.Variables) + len(params.DurableObjects)
	if params.Assets != nil && params.Assets.Binding != "" {
		seen[params.Assets.Binding] = true
		count++
	}
	if count > 100 {
		return false
	}
	for _, item := range params.DurableObjects {
		if seen[item.Name] || !cloudflareapi.ValidWorkerBindingName(item.Name) || !cloudflareapi.ValidWorkerDurableObjectClassName(item.ClassName) || item.ScriptName != "" && !cloudflareapi.ValidWorkerName(item.ScriptName) || item.Environment != "" && (item.ScriptName == "" || !envPattern.MatchString(item.Environment)) {
			return false
		}
		seen[item.Name] = true
	}
	return true
}

func inspectDurableObjects(value any) ([]DurableObjectParams, []string, []string) {
	config := object(value)
	if config == nil {
		return nil, nil, []string{"durable_objects 必须为对象"}
	}
	for key := range config {
		if key != "bindings" {
			return nil, nil, []string{"durable_objects." + key + " 暂不支持载入，请单独核对"}
		}
	}
	items, ok := config["bindings"].([]any)
	if !ok {
		return nil, nil, []string{"durable_objects.bindings 必须为数组"}
	}
	var bindings []DurableObjectParams
	review := []string{}
	for _, value := range items {
		item := object(value)
		if item == nil {
			return nil, review, []string{"durable_objects.bindings 每项必须为对象"}
		}
		for key, value := range item {
			if key != "name" && key != "class_name" && key != "script_name" && key != "environment" {
				return nil, review, []string{"durable_objects.bindings." + key + " 暂不支持载入，请单独核对"}
			}
			if _, ok := value.(string); !ok {
				return nil, review, []string{"durable_objects.bindings." + key + " 必须为字符串"}
			}
		}
		binding := DurableObjectParams{Name: stringValue(item["name"]), ClassName: stringValue(item["class_name"]), ScriptName: stringValue(item["script_name"]), Environment: stringValue(item["environment"])}
		bindings = append(bindings, binding)
		if binding.Environment != "" {
			review = append(review, "DO 绑定 "+binding.Name+" 指定旧式目标环境 "+binding.Environment+"，当前编辑器不能载入；请核对完整脚本名称，不会忽略目标环境")
		}
	}
	if !validDurableObjects(Params{Target: "workers", DurableObjects: bindings}) {
		return nil, review, []string{"源码 DO 绑定名称、类、脚本或环境无效，名称不能重复，最多 100 项"}
	}
	return bindings, review, nil
}
