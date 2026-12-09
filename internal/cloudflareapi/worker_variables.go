package cloudflareapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

func ValidWorkerVariableValue(kind, value string) bool {
	if len(value) > 16<<10 || !utf8.ValidString(value) {
		return false
	}
	if kind == "json" {
		return json.Valid([]byte(value))
	}
	return kind == "plain_text" || kind == "secret_text"
}

// Canonicalize objects without converting JSON numbers through float64.
func WorkerVariableHash(kind, value string) string {
	data := []byte(value)
	if kind == "json" {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var parsed any
		if !json.Valid(data) || decoder.Decode(&parsed) != nil {
			return ""
		}
		data, _ = json.Marshal(parsed)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func EditableWorkerJSON(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 {
		return false
	}
	var name, kind string
	if json.Unmarshal(fields["name"], &name) != nil || json.Unmarshal(fields["type"], &kind) != nil || !ValidWorkerBindingName(name) || kind != "json" {
		return false
	}
	return ValidWorkerVariableValue(kind, string(fields["json"]))
}
