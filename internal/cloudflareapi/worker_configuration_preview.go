package cloudflareapi

import "encoding/json"

// Supported shape only; this does not grant permission to replay a snapshot.
func WorkerSnapshotSettingEditable(key string, raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	switch key {
	case "tail_consumers":
		return workerTailConsumersEditable(raw)
	case "streaming_tail_consumers":
		return workerStreamingTailConsumersEditable(raw)
	case "observability":
		return workerObservabilityEditable(raw)
	case "compatibility_date":
		var date string
		return json.Unmarshal(raw, &date) == nil && validateWorkerCompatibility(date, nil) == nil
	case "compatibility_flags":
		var flags []string
		return json.Unmarshal(raw, &flags) == nil && validateWorkerCompatibility("2026-01-01", flags) == nil
	case "logpush":
		var value bool
		return string(raw) != "null" && json.Unmarshal(raw, &value) == nil
	case "tags":
		var tags []string
		return json.Unmarshal(raw, &tags) == nil
	}
	return false
}

func WorkerSnapshotBindingEditable(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var binding struct{ Type string }
	if json.Unmarshal(raw, &binding) != nil {
		return false
	}
	switch binding.Type {
	case "plain_text":
		var fields map[string]json.RawMessage
		var text string
		if json.Unmarshal(raw, &fields) != nil || fields["text"] == nil || string(fields["text"]) == "null" || json.Unmarshal(fields["text"], &text) != nil {
			return false
		}
		for key := range fields {
			if key != "name" && key != "type" && key != "text" {
				return false
			}
		}
		return true
	case "json":
		return EditableWorkerJSON(raw)
	case "kv_namespace", "d1", "r2_bucket":
		return editableResourceBinding(raw)
	case "service":
		return EditableWorkerService(raw)
	case "queue":
		return EditableWorkerQueue(raw)
	case "durable_object_namespace":
		return EditableWorkerDurableObject(raw)
	}
	return false
}
