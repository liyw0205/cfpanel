package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerVariableJSONValidationHashAndEditableExtensions(t *testing.T) {
	for _, value := range []string{`null`, `false`, `9007199254740993`, `[1,{"key":"value"}]`, `"text"`, `{}`} {
		if !ValidWorkerVariableValue("json", value) || WorkerVariableHash("json", value) == "" {
			t.Fatal("valid JSON rejected", value)
		}
	}
	for _, value := range []string{"", "{", "null true", strings.Repeat(" ", 16<<10) + "null"} {
		if ValidWorkerVariableValue("json", value) {
			t.Fatal("invalid or oversized JSON accepted")
		}
	}
	if !ValidWorkerVariableValue("plain_text", "") || ValidWorkerVariableValue("plain_text", string([]byte{0xff})) || ValidWorkerVariableValue("future", "value") {
		t.Fatal("text type/UTF8/empty handling failed")
	}
	if WorkerVariableHash("json", `{"b":2,"a":9007199254740993}`) != WorkerVariableHash("json", ` { "a":9007199254740993, "b":2 } `) || WorkerVariableHash("json", `9007199254740993`) == WorkerVariableHash("json", `9007199254740992`) {
		t.Fatal("JSON hash lost key normalization or numeric precision")
	}
	if !EditableWorkerJSON(json.RawMessage(`{"name":"CONFIG","type":"json","json":null}`)) {
		t.Fatal("complete known JSON binding is not editable")
	}
	for _, raw := range []string{`{"name":"CONFIG","type":"json"}`, `{"name":"CONFIG","type":"json","json":{},"future":true}`, `{"name":"CONFIG","type":"plain_text","json":{}}`} {
		if EditableWorkerJSON(json.RawMessage(raw)) {
			t.Fatal("unknown/incomplete JSON binding editable", raw)
		}
	}
}

func TestReadWorkerJSONFingerprintDriftAndSecretOnlyPrivacy(t *testing.T) {
	account := strings.Repeat("a", 32)
	reads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/scripts") {
			_, _ = fmt.Fprint(w, `{"success":true,"result":[{"id":"fixture","has_modules":true,"etag":"fixed"}]}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/settings") || r.Method != http.MethodGet {
			t.Error("unexpected JSON fingerprint request", r.Method, r.URL)
			w.WriteHeader(500)
			return
		}
		reads++
		value, secret := "9007199254740993", "secret-one"
		if reads >= 2 {
			secret = "secret-two"
		}
		if reads == 3 {
			value = "9007199254740992"
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"result":{"compatibility_date":"2026-01-01","bindings":[{"name":"SECRET","type":"secret_text","text":%q},{"name":"CONFIG","type":"json","json":{"private":"hidden-json-value","number":%s}},{"name":"UNKNOWN","type":"json","json":{},"future":true}]}}`, secret, value)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	workers := []Worker{}
	for range 3 {
		worker, err := client.ReadWorker(context.Background(), "fixture-token", account, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		workers = append(workers, worker)
		data, _ := json.Marshal(worker)
		if strings.Contains(string(data), "hidden-json-value") || strings.Contains(string(data), "secret-one") || strings.Contains(string(data), "secret-two") || strings.Contains(string(data), "valueSha256") {
			t.Fatal("public Worker exposed sensitive JSON/Secret/hash", string(data))
		}
		if !worker.Bindings[1].VariableEditable || worker.Bindings[2].VariableEditable || !worker.Bindings[1].Sensitive || len(worker.Bindings[1].Value) != 0 {
			t.Fatal("JSON editability or privacy failed", worker.Bindings)
		}
	}
	if workers[0].Fingerprint != workers[1].Fingerprint || workers[1].Fingerprint == workers[2].Fingerprint {
		t.Fatal("JSON-only drift or Secret-only fingerprint semantics failed")
	}
}

func TestCreateWorkerJSONUsesRawValueInMultipart(t *testing.T) {
	value := `{"number":9007199254740993,"private":"new-json-value"}`
	writes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes++
		if r.Method != http.MethodPut || r.Header.Get("If-None-Match") != "*" {
			t.Error("JSON creation lost non-overwrite upload")
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Error(err)
			return
		}
		var metadata struct{ Bindings []map[string]json.RawMessage }
		if json.NewDecoder(part).Decode(&metadata) != nil || len(metadata.Bindings) != 1 || string(metadata.Bindings[0]["type"]) != `"json"` || string(metadata.Bindings[0]["json"]) != value || metadata.Bindings[0]["text"] != nil {
			t.Error("JSON value converted to string or rounded", metadata)
		}
		_, _ = fmt.Fprint(w, `{"success":true,"result":{}}`)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	if err := client.CreateWorker(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", "export default {}", "2026-01-01", nil, []UploadBinding{{Name: "CONFIG", Type: "json", Value: value}}); err != nil || writes != 1 {
		t.Fatal("JSON creation failed", writes, err)
	}
}

func TestWorkerJSONUpdateReplaceDeleteInheritAndUnknownProtection(t *testing.T) {
	value := `{"number":9007199254740993,"private":"new-json-value"}`
	for _, action := range []string{"set", "delete"} {
		change := WorkerBindingChange{Name: "CONFIG", Action: action}
		if action == "set" {
			change.Type, change.Value = "json", value
		}
		plan, err := PrepareWorkerUpdate(updateFixture(), WorkerUpdateInput{Bindings: []WorkerBindingChange{change}})
		if err != nil {
			t.Fatal(action, err)
		}
		bindings, _ := workerRawBindings(plan.metadata["bindings"])
		if action == "delete" && bindings["CONFIG"] != nil || action == "set" && (!bytes.Contains(bindings["CONFIG"], []byte(value)) || bytes.Contains(bindings["CONFIG"], []byte(`"text"`))) {
			t.Fatal("JSON change not applied atomically", action, string(plan.metadata["bindings"]))
		}
		if string(bindings["KEY"]) != `{"name":"KEY","type":"inherit"}` {
			t.Fatal("JSON edit did not inherit existing Secret")
		}
		encoded, _ := json.Marshal(plan)
		if bytes.Contains(encoded, []byte("new-json-value")) || bytes.Contains(encoded, []byte("must-not-be-copied")) {
			t.Fatal("serialized JSON update exposed raw values")
		}
	}
	state := updateFixture()
	state.Worker.Settings = bytes.Replace(state.Worker.Settings, []byte(`"type":"json","json"`), []byte(`"type":"json","future":true,"json"`), 1)
	for _, change := range []WorkerBindingChange{{Name: "CONFIG", Action: "set", Type: "json", Value: value}, {Name: "CONFIG", Action: "delete"}} {
		if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Bindings: []WorkerBindingChange{change}}); err == nil {
			t.Fatal("unknown JSON extension overwritten", change)
		}
	}
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source})
	bindings, _ := workerRawBindings(plan.metadata["bindings"])
	if err != nil || string(bindings["CONFIG"]) != `{"name":"CONFIG","type":"inherit"}` {
		t.Fatal("unknown JSON could not be safely inherited", err)
	}
}
