package cloudflareapi

import "encoding/json"

// Snapshot settings are private, like source files. Secret bindings keep only
// their identity even if an upstream unexpectedly returns the secret value.
func WorkerSnapshotSettings(settings json.RawMessage) (json.RawMessage, error) {
	var value map[string]json.RawMessage
	if len(settings) > 1<<20 || json.Unmarshal(settings, &value) != nil || value == nil {
		return nil, ErrWorkerUpdateUnsupported
	}
	if _, err := workerRawBindings(value["bindings"]); err != nil {
		return nil, err
	}
	var bindings []map[string]json.RawMessage
	if json.Unmarshal(value["bindings"], &bindings) != nil {
		return nil, ErrWorkerUpdateUnsupported
	}
	for i, binding := range bindings {
		var kind string
		_ = json.Unmarshal(binding["type"], &kind)
		if kind == "secret_text" || kind == "secret_key" {
			bindings[i] = map[string]json.RawMessage{"name": binding["name"], "type": binding["type"]}
		}
	}
	value["bindings"], _ = json.Marshal(bindings)
	return json.Marshal(value)
}
