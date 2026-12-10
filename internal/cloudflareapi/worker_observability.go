package cloudflareapi

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"
)

// Settings distinguish an omitted field, an explicit null and a value, including 0/false.
type WorkerSettingField[T any] struct {
	Value   T
	Present bool
	Null    bool
	raw     json.RawMessage
}

func WorkerSettingValue[T any](value T) WorkerSettingField[T] {
	return WorkerSettingField[T]{Value: value, Present: true}
}

func (f WorkerSettingField[T]) IsZero() bool { return !f.Present }

func (f *WorkerSettingField[T]) UnmarshalJSON(data []byte) error {
	*f = WorkerSettingField[T]{Present: true, Null: bytes.Equal(bytes.TrimSpace(data), []byte("null")), raw: bytes.Clone(data)}
	if f.Null {
		return nil
	}
	return json.Unmarshal(data, &f.Value)
}

func (f WorkerSettingField[T]) MarshalJSON() ([]byte, error) {
	if f.Null || !f.Present {
		return []byte("null"), nil
	}
	return json.Marshal(f.Value)
}

type WorkerObservabilityChange struct {
	Enabled           WorkerSettingField[bool]                            `json:"enabled,omitzero"`
	HeadSamplingRate  WorkerSettingField[float64]                         `json:"headSamplingRate,omitzero"`
	RedactQueryString WorkerSettingField[bool]                            `json:"redactQueryString,omitzero"`
	Agents            WorkerSettingField[WorkerObservabilityAgentsChange] `json:"agents,omitzero"`
	Issues            WorkerSettingField[WorkerObservabilityIssuesChange] `json:"issues,omitzero"`
	Logs              WorkerSettingField[WorkerObservabilityLogsChange]   `json:"logs,omitzero"`
	Traces            WorkerSettingField[WorkerObservabilityTracesChange] `json:"traces,omitzero"`
}

type WorkerObservabilityAgentsChange struct {
	Enabled          WorkerSettingField[bool]    `json:"enabled,omitzero"`
	HeadSamplingRate WorkerSettingField[float64] `json:"headSamplingRate,omitzero"`
	Persist          WorkerSettingField[bool]    `json:"persist,omitzero"`
}

type WorkerObservabilityIssuesChange struct {
	Enabled WorkerSettingField[bool] `json:"enabled,omitzero"`
}

type WorkerObservabilityLogsChange struct {
	Enabled          WorkerSettingField[bool]     `json:"enabled,omitzero"`
	InvocationLogs   WorkerSettingField[bool]     `json:"invocationLogs,omitzero"`
	HeadSamplingRate WorkerSettingField[float64]  `json:"headSamplingRate,omitzero"`
	Persist          WorkerSettingField[bool]     `json:"persist,omitzero"`
	Destinations     WorkerSettingField[[]string] `json:"destinations,omitzero"`
}

type WorkerObservabilityTracesChange struct {
	Enabled           WorkerSettingField[bool]     `json:"enabled,omitzero"`
	HeadSamplingRate  WorkerSettingField[float64]  `json:"headSamplingRate,omitzero"`
	Persist           WorkerSettingField[bool]     `json:"persist,omitzero"`
	Destinations      WorkerSettingField[[]string] `json:"destinations,omitzero"`
	PropagationPolicy WorkerSettingField[string]   `json:"propagationPolicy,omitzero"`
}

type workerObservabilityField struct {
	name     string
	kind     string
	nullable bool
	required bool
	children map[string]workerObservabilityField
}

var workerObservabilityShape = map[string]workerObservabilityField{
	"enabled":           {name: "enabled", kind: "bool", required: true},
	"headSamplingRate":  {name: "head_sampling_rate", kind: "rate", nullable: true},
	"redactQueryString": {name: "redact_query_string", kind: "bool"},
	"agents": {name: "agents", kind: "object", nullable: true, children: map[string]workerObservabilityField{
		"enabled":          {name: "enabled", kind: "bool"},
		"headSamplingRate": {name: "head_sampling_rate", kind: "rate", nullable: true},
		"persist":          {name: "persist", kind: "bool"},
	}},
	"issues": {name: "issues", kind: "object", nullable: true, children: map[string]workerObservabilityField{
		"enabled": {name: "enabled", kind: "bool"},
	}},
	"logs": {name: "logs", kind: "object", nullable: true, children: map[string]workerObservabilityField{
		"enabled":          {name: "enabled", kind: "bool", required: true},
		"invocationLogs":   {name: "invocation_logs", kind: "bool", required: true},
		"headSamplingRate": {name: "head_sampling_rate", kind: "rate", nullable: true},
		"persist":          {name: "persist", kind: "bool"},
		"destinations":     {name: "destinations", kind: "destinations"},
	}},
	"traces": {name: "traces", kind: "object", nullable: true, children: map[string]workerObservabilityField{
		"enabled":           {name: "enabled", kind: "bool"},
		"headSamplingRate":  {name: "head_sampling_rate", kind: "rate", nullable: true},
		"persist":           {name: "persist", kind: "bool"},
		"destinations":      {name: "destinations", kind: "destinations"},
		"propagationPolicy": {name: "propagation_policy", kind: "policy", nullable: true},
	}},
}

// Input uses the existing camelCase contract; Cloudflare settings use snake_case.
func workerObservabilityObject(raw json.RawMessage, shape map[string]workerObservabilityField, input, complete bool) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || input && len(fields) == 0 {
		return nil, ErrWorkerUpdateUnsupported
	}
	result := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		field, found := shape[key]
		if !input {
			found = false
			for _, candidate := range shape {
				if candidate.name == key {
					field, found = candidate, true
					break
				}
			}
		}
		if !found {
			return nil, ErrWorkerUpdateUnsupported
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			if !field.nullable {
				return nil, ErrWorkerUpdateUnsupported
			}
			result[field.name] = json.RawMessage("null")
			continue
		}
		switch field.kind {
		case "object":
			children, err := workerObservabilityObject(value, field.children, input, complete)
			if err != nil {
				return nil, err
			}
			value, _ = json.Marshal(children)
		case "bool":
			var flag bool
			if json.Unmarshal(value, &flag) != nil {
				return nil, ErrWorkerUpdateUnsupported
			}
		case "rate":
			var rate float64
			if json.Unmarshal(value, &rate) != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 1 {
				return nil, ErrWorkerUpdateUnsupported
			}
		case "destinations":
			var destinations []string
			if json.Unmarshal(value, &destinations) != nil || destinations == nil {
				return nil, ErrWorkerUpdateUnsupported
			}
			for _, destination := range destinations {
				if !utf8.ValidString(destination) || destination == "" || strings.TrimSpace(destination) != destination || strings.ContainsAny(destination, "\r\n\x00") {
					return nil, ErrWorkerUpdateUnsupported
				}
			}
		case "policy":
			var policy string
			if json.Unmarshal(value, &policy) != nil || policy != "authenticated" && policy != "accept" {
				return nil, ErrWorkerUpdateUnsupported
			}
		default:
			return nil, ErrWorkerUpdateUnsupported
		}
		result[field.name] = value
	}
	if complete {
		for _, field := range shape {
			if field.required && result[field.name] == nil {
				return nil, ErrWorkerUpdateUnsupported
			}
		}
	}
	return result, nil
}

func workerObservabilityChangeJSON(change WorkerSettingField[WorkerObservabilityChange]) (json.RawMessage, error) {
	if !change.Present {
		return nil, ErrWorkerUpdateUnsupported
	}
	raw := change.raw
	if raw == nil {
		var err error
		raw, err = json.Marshal(change)
		if err != nil {
			return nil, ErrWorkerUpdateUnsupported
		}
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return json.RawMessage("null"), nil
	}
	fields, err := workerObservabilityObject(raw, workerObservabilityShape, true, false)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func workerObservabilityEditable(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	_, err := workerObservabilityObject(raw, workerObservabilityShape, false, false)
	return err == nil
}

func mergeWorkerObservabilityObject(before, change json.RawMessage, shape map[string]workerObservabilityField) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(change), []byte("null")) {
		return json.RawMessage("null"), nil
	}
	fields := map[string]json.RawMessage{}
	if len(before) > 0 && !bytes.Equal(bytes.TrimSpace(before), []byte("null")) {
		if json.Unmarshal(before, &fields) != nil || fields == nil {
			return nil, ErrWorkerUpdateUnsupported
		}
	}
	var changes map[string]json.RawMessage
	if json.Unmarshal(change, &changes) != nil || changes == nil {
		return nil, ErrWorkerUpdateUnsupported
	}
	for _, field := range shape {
		if value, present := changes[field.name]; present {
			if field.kind == "object" {
				var err error
				value, err = mergeWorkerObservabilityObject(fields[field.name], value, field.children)
				if err != nil {
					return nil, err
				}
			}
			fields[field.name] = value
		}
	}
	return json.Marshal(fields)
}

func mergeWorkerObservability(before json.RawMessage, change WorkerSettingField[WorkerObservabilityChange]) (json.RawMessage, error) {
	if !workerObservabilityEditable(before) {
		return nil, ErrWorkerUpdateUnsupported
	}
	patch, err := workerObservabilityChangeJSON(change)
	if err != nil {
		return nil, err
	}
	raw, err := mergeWorkerObservabilityObject(before, patch, workerObservabilityShape)
	if err != nil || bytes.Equal(raw, []byte("null")) {
		return raw, err
	}
	if _, err := workerObservabilityObject(raw, workerObservabilityShape, false, true); err != nil {
		return nil, err
	}
	return raw, nil
}

func workerObservabilityExtended(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return true
	}
	for key, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return true
		}
		switch key {
		case "enabled", "head_sampling_rate":
		case "logs":
			var logs map[string]json.RawMessage
			if json.Unmarshal(value, &logs) != nil {
				return true
			}
			for name, value := range logs {
				if name != "enabled" && name != "invocation_logs" || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
					return true
				}
			}
		default:
			return true
		}
	}
	return false
}
