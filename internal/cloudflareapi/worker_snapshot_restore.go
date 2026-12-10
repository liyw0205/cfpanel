package cloudflareapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
)

type WorkerSnapshotReferences struct {
	// IDs must come from a fresh account-scoped read, not a historical queue name.
	QueueIDs map[string]string
}

// Plaintext configuration is transient. Never serialize these inputs into a task or intent.
type WorkerSnapshotChanges struct {
	Input            WorkerUpdateInput
	PreservedSecrets []string
}

func snapshotValueEqual(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	decode := func(raw json.RawMessage) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		err := decoder.Decode(&value)
		return value, err
	}
	left, leftErr := decode(a)
	right, rightErr := decode(b)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}

func snapshotKeys(a, b map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(a)+len(b))
	for key := range a {
		keys = append(keys, key)
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

func snapshotSettings(raw json.RawMessage) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	clean, err := WorkerSnapshotSettings(raw)
	if err != nil {
		return nil, nil, err
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(clean, &settings) != nil || bytes.Equal(bytes.TrimSpace(settings["bindings"]), []byte("null")) {
		return nil, nil, ErrWorkerUpdateUnsupported
	}
	bindings, err := workerRawBindings(settings["bindings"])
	delete(settings, "bindings")
	return settings, bindings, err
}

// Conversion is not authorization: callers still verify identity, revision,
// targets and permissions, then prepare an upload against a freshly read baseline.
func PrepareWorkerSnapshotChanges(current, snapshot json.RawMessage, refs WorkerSnapshotReferences) (WorkerSnapshotChanges, error) {
	changes, err := prepareWorkerSnapshotChanges(current, snapshot, refs)
	if err != nil {
		return WorkerSnapshotChanges{}, err
	}
	input := changes.Input
	if len(input.Bindings)+len(input.Resources)+len(input.Services)+len(input.Queues)+len(input.DurableObjects) > 0 || input.Compatibility != nil || input.ScriptSettings != nil {
		if err := ValidateWorkerUpdate(input); err != nil {
			return WorkerSnapshotChanges{}, ErrWorkerUpdateUnsupported
		}
	}
	return changes, nil
}

func prepareWorkerSnapshotChanges(current, snapshot json.RawMessage, refs WorkerSnapshotReferences) (WorkerSnapshotChanges, error) {
	result := WorkerSnapshotChanges{PreservedSecrets: []string{}}
	before, beforeBindings, err := snapshotSettings(current)
	if err != nil {
		return result, err
	}
	after, afterBindings, err := snapshotSettings(snapshot)
	if err != nil {
		return result, err
	}
	for _, name := range snapshotKeys(beforeBindings, afterBindings) {
		if !ValidWorkerBindingName(name) {
			return result, ErrWorkerUpdateUnsupported
		}
		old, target := beforeBindings[name], afterBindings[name]
		var previous, saved struct{ Type string }
		_ = json.Unmarshal(old, &previous)
		_ = json.Unmarshal(target, &saved)
		isSecret := func(kind string) bool { return kind == "secret_text" || kind == "secret_key" }
		if isSecret(previous.Type) || isSecret(saved.Type) {
			if old == nil || target == nil || previous.Type != saved.Type {
				return result, ErrWorkerUpdateUnsupported
			}
			result.PreservedSecrets = append(result.PreservedSecrets, name)
			continue
		}
		if snapshotValueEqual(old, target) {
			continue
		}
		compatibleType := previous.Type == saved.Type || previous.Type == "plain_text" && saved.Type == "json"
		if !WorkerSnapshotBindingEditable(old) || !WorkerSnapshotBindingEditable(target) || old != nil && target != nil && !compatibleType {
			return result, ErrWorkerUpdateUnsupported
		}
		kind, action, raw := saved.Type, "set", target
		if target == nil {
			kind, action, raw = previous.Type, "delete", old
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		text := func(key string) string {
			var value string
			_ = json.Unmarshal(fields[key], &value)
			return value
		}
		switch kind {
		case "plain_text", "json":
			change := WorkerBindingChange{Name: name, Action: action}
			if action == "set" {
				change.Type, change.Value = kind, text("text")
				if kind == "json" {
					change.Value = string(fields["json"])
				}
			}
			result.Input.Bindings = append(result.Input.Bindings, change)
		case "kv_namespace", "d1", "r2_bucket":
			change := WorkerResourceChange{Name: name, Type: kind, Action: action}
			if action == "set" {
				// The shared reader has already checked documented D1 aliases.
				if err := normalizeResourceBinding(fields); err != nil {
					return result, err
				}
				change.Resource = text(map[string]string{"kv_namespace": "namespace_id", "d1": "database_id", "r2_bucket": "bucket_name"}[kind])
				change.Jurisdiction = text("jurisdiction")
			}
			result.Input.Resources = append(result.Input.Resources, change)
		case "service":
			change := WorkerServiceChange{Name: name, Action: action}
			if action == "set" {
				change.Service, change.Entrypoint = text("service"), text("entrypoint")
			}
			result.Input.Services = append(result.Input.Services, change)
		case "durable_object_namespace":
			change := WorkerDurableObjectChange{Name: name, Action: action}
			if action == "set" {
				change.NamespaceID, change.ClassName, change.ScriptName = text("namespace_id"), text("class_name"), text("script_name")
			}
			result.Input.DurableObjects = append(result.Input.DurableObjects, change)
		case "queue":
			change := WorkerQueueChange{Name: name, Action: action}
			if action == "set" {
				change.QueueName, change.QueueID = text("queue_name"), refs.QueueIDs[text("queue_name")]
				if !ValidAccountID(change.QueueID) {
					return result, ErrWorkerQueue
				}
				change.DeliveryDelay, err = ParseWorkerQueueDelay(fields["delivery_delay"])
				if err != nil {
					return result, err
				}
			}
			result.Input.Queues = append(result.Input.Queues, change)
		default:
			return result, ErrWorkerUpdateUnsupported
		}
	}
	for _, key := range snapshotKeys(before, after) {
		old, target := before[key], after[key]
		if snapshotValueEqual(old, target) {
			continue
		}
		if !WorkerSnapshotSettingEditable(key, old) || !WorkerSnapshotSettingEditable(key, target) || target == nil {
			// Omission is not a reset. Unknown fields are never replayed from history.
			return result, ErrWorkerUpdateUnsupported
		}
		if key == "compatibility_date" || key == "compatibility_flags" {
			compatibility := WorkerCompatibility{Flags: []string{}}
			if json.Unmarshal(after["compatibility_date"], &compatibility.Date) != nil {
				return result, ErrWorkerUpdateUnsupported
			}
			if flags := after["compatibility_flags"]; flags != nil && (json.Unmarshal(flags, &compatibility.Flags) != nil || compatibility.Flags == nil) {
				return result, ErrWorkerUpdateUnsupported
			}
			result.Input.Compatibility = &compatibility
			continue
		}
		if result.Input.ScriptSettings == nil {
			result.Input.ScriptSettings = &WorkerScriptSettingsChange{}
		}
		settings := result.Input.ScriptSettings
		switch key {
		case "logpush":
			var value bool
			if json.Unmarshal(target, &value) != nil || bytes.Equal(bytes.TrimSpace(target), []byte("null")) {
				return result, ErrWorkerUpdateUnsupported
			}
			settings.Logpush = &value
		case "tags":
			var values []string
			if json.Unmarshal(target, &values) != nil || values == nil {
				return result, ErrWorkerUpdateUnsupported
			}
			settings.Tags = &values
		case "tail_consumers":
			var values []WorkerTailConsumer
			if json.Unmarshal(target, &values) != nil || values == nil {
				return result, ErrWorkerUpdateUnsupported
			}
			settings.TailConsumers = &values
		case "streaming_tail_consumers":
			var values []WorkerStreamingTailConsumer
			if json.Unmarshal(target, &values) != nil || values == nil {
				return result, ErrWorkerUpdateUnsupported
			}
			settings.StreamingTailConsumers = &values
		case "observability":
			input, err := snapshotObservabilityInput(old, target, workerObservabilityShape)
			if err != nil || json.Unmarshal(input, &settings.Observability) != nil {
				return result, ErrWorkerUpdateUnsupported
			}
		default:
			return result, ErrWorkerUpdateUnsupported
		}
	}
	return result, nil
}

func snapshotObservabilityInput(before, target json.RawMessage, shape map[string]workerObservabilityField) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(target), []byte("null")) {
		return json.RawMessage("null"), nil
	}
	fields, err := workerObservabilityObject(target, shape, false, true)
	if err != nil {
		return nil, err
	}
	var previous map[string]json.RawMessage
	if len(before) > 0 && json.Unmarshal(before, &previous) != nil {
		return nil, ErrWorkerUpdateUnsupported
	}
	for key := range previous {
		if _, ok := fields[key]; !ok {
			return nil, ErrWorkerUpdateUnsupported
		}
	}
	result := map[string]json.RawMessage{}
	for inputKey, field := range shape {
		if raw, ok := fields[field.name]; ok {
			if field.kind == "object" {
				raw, err = snapshotObservabilityInput(previous[field.name], raw, field.children)
				if err != nil {
					return nil, err
				}
			}
			result[inputKey] = raw
		}
	}
	return json.Marshal(result)
}
