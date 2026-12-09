package sourcebuild

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

// Receipts and task logs contain only identities and digests, never variable values.
type VariableInfo struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	ValueSHA256 string `json:"valueSha256"`
}

func (v *VariableInfo) UnmarshalJSON(data []byte) error {
	type plain VariableInfo
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || len(fields) != 3 {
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
	*v = VariableInfo(value)
	return nil
}

type Variable struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

func variableInfos(variables []Variable) ([]VariableInfo, bool) {
	var infos []VariableInfo
	total := 0
	for _, variable := range variables {
		if variable.Type != "plain_text" && variable.Type != "json" || !cloudflareapi.ValidWorkerVariableValue(variable.Type, variable.Value) {
			return nil, false
		}
		total += len(variable.Value)
		infos = append(infos, VariableInfo{variable.Name, variable.Type, cloudflareapi.WorkerVariableHash(variable.Type, variable.Value)})
	}
	return infos, total <= 128<<10 && validVariableInfos(infos)
}

func validVariableInfos(infos []VariableInfo) bool {
	seen := map[string]bool{}
	if len(infos) > 100 {
		return false
	}
	for _, info := range infos {
		if !cloudflareapi.ValidWorkerBindingName(info.Name) || seen[info.Name] || info.Type != "plain_text" && info.Type != "json" || !idPattern.MatchString(info.ValueSHA256) {
			return false
		}
		seen[info.Name] = true
	}
	return true
}

func validVariables(params Params) bool {
	if !validVariableInfos(params.Variables) {
		return false
	}
	seen := map[string]bool{}
	for _, variable := range params.Variables {
		seen[variable.Name] = true
	}
	names := []string{}
	for _, resource := range params.Resources {
		names = append(names, resource.Name)
	}
	for _, service := range params.Services {
		names = append(names, service.Name)
	}
	for _, queue := range params.Queues {
		names = append(names, queue.Name)
	}
	for _, binding := range params.DurableObjects {
		names = append(names, binding.Name)
	}
	if params.Assets != nil && params.Assets.Binding != "" {
		names = append(names, params.Assets.Binding)
	}
	for _, name := range names {
		if seen[name] {
			return false
		}
	}
	return len(params.Variables)+len(names) <= 100
}

func ValidResultVariables(result Result) bool {
	infos, valid := variableInfos(result.Variables)
	return valid && slices.Equal(infos, result.Receipt.Params.Variables)
}

func inspectVariables(config map[string]any) ([]Variable, []string) {
	value, exists := config["vars"]
	if !exists {
		return nil, nil
	}
	values := object(value)
	if values == nil {
		return nil, []string{"vars 必须为变量名到文本或 JSON 值的对象"}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	var variables []Variable
	for _, name := range names {
		variable := Variable{Name: name, Type: "plain_text"}
		text, ok := values[name].(string)
		if ok {
			variable.Value = text
		} else {
			if !sourceJSONValue(values[name]) {
				return nil, []string{"vars 含非 JSON 类型的值，请检查源码配置"}
			}
			data, err := json.Marshal(values[name])
			if err != nil {
				return nil, []string{"vars 含无法编码的 JSON 值，请检查源码配置"}
			}
			variable.Type, variable.Value = "json", string(data)
		}
		variables = append(variables, variable)
	}
	if _, valid := variableInfos(variables); !valid {
		return nil, []string{"源码变量名称或值无效：最多 100 项，单值 16 KiB，总值 128 KiB"}
	}
	return variables, nil
}

func sourceJSONValue(value any) bool {
	switch value := value.(type) {
	case nil, string, bool, json.Number, int64, float64:
		return true
	case []any:
		for _, item := range value {
			if !sourceJSONValue(item) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, item := range value {
			if !sourceJSONValue(item) {
				return false
			}
		}
		return true
	}
	return false
}
