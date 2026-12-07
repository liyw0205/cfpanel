package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
)

func updateFixture() WorkerEditState {
	return WorkerEditState{
		ModuleName: "src/worker.mjs", Source: "export default { fetch() { return new Response('old') } }",
		Worker: Worker{Name: "fixture", HasModules: true, HasAssets: true, CompatibilityDate: "2026-01-01", Settings: json.RawMessage(`{
			"bindings":[
				{"name":"MODE","type":"plain_text","text":"old"},
				{"name":"KEY","type":"secret_text","text":"must-not-be-copied"},
				{"name":"REMOVE","type":"secret_text"},
				{"name":"DATA","type":"kv_namespace","namespace_id":"kv-fixture"},
				{"name":"DB","type":"d1","id":"db-fixture"},
				{"name":"BUCKET","type":"r2_bucket","bucket_name":"bucket-fixture"},
				{"name":"OPAQUE","type":"future_binding","resource_id":"keep-me"},
				{"name":"CONFIG","type":"json","json":{"token":"private-json-value","count":9007199254740993}}
			],
			"compatibility_date":"2026-01-01", "compatibility_flags":["nodejs_compat"],
			"logpush":false, "tags":["production"], "limits":{"cpu_ms":50},
			"placement":{"mode":"smart"}, "observability":{"enabled":true},
			"tail_consumers":[], "usage_model":"standard", "migration_tag":"v1",
			"preview_urls":false, "workers_dev":true
		}`)},
	}
}

func TestWorkerUpdatePreservesBindingsSettingsAndAssetsInOneUpload(t *testing.T) {
	state := updateFixture()
	source := "export default { fetch() { return new Response('new') } }"
	input := WorkerUpdateInput{Source: &source, Bindings: []WorkerBindingChange{
		{Name: "MODE", Action: "set", Type: "plain_text", Value: ""},
		{Name: "NEW_KEY", Action: "set", Type: "secret_text", Value: "new-secret-fixture"},
		{Name: "REMOVE", Action: "delete"},
	}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NeedsAcceptance {
		t.Fatal("opaque/secret bindings must require an accepted upload before automatic verification")
	}
	serialized, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(serialized), "secret") || strings.Contains(string(serialized), "fetch()") {
		t.Fatal("a serialized update plan exposed plaintext inputs")
	}
	var mutations int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutations++
		if r.Method != http.MethodPut || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/workers/scripts/fixture" || r.URL.Query().Get("bindings_inherit") != "strict" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected upload endpoint or authorization: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Match") != "" {
			t.Error("update assumed an undocumented conditional-write guarantee")
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "metadata" {
			t.Fatal("missing metadata")
		}
		var metadata map[string]json.RawMessage
		if err := json.NewDecoder(part).Decode(&metadata); err != nil {
			t.Fatal(err)
		}
		if string(metadata["keep_assets"]) != "true" || string(metadata["main_module"]) != `"src/worker.mjs"` || string(metadata["compatibility_date"]) != `"2026-01-01"` {
			t.Error("module identity, assets, or compatibility date not preserved")
		}
		for _, key := range []string{"logpush", "compatibility_flags", "tags", "limits", "placement", "observability", "tail_consumers", "usage_model"} {
			if metadata[key] == nil {
				t.Errorf("configuration omitted: %s", key)
			}
		}
		if metadata["migration_tag"] != nil || metadata["workers_dev"] != nil || metadata["preview_urls"] != nil {
			t.Error("read-only/routing settings leaked into upload metadata")
		}
		bindings, err := workerRawBindings(metadata["bindings"])
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"KEY", "DATA", "DB", "BUCKET", "OPAQUE", "CONFIG"} {
			if string(bindings[name]) != `{"name":"`+name+`","type":"inherit"}` {
				t.Errorf("binding %s not inherited by name", name)
			}
		}
		if bindings["REMOVE"] != nil || !bytes.Contains(bindings["MODE"], []byte(`"text":""`)) || !bytes.Contains(bindings["NEW_KEY"], []byte(`"text":"new-secret-fixture"`)) {
			t.Error("explicit binding edits were not applied")
		}
		part, err = reader.NextPart()
		if err != nil || part.FormName() != "src/worker.mjs" || part.Header.Get("Content-Type") != "application/javascript+module" {
			t.Fatal("module part lost its original identity or type")
		}
		body, _ := io.ReadAll(part)
		if string(body) != source {
			t.Error("uploaded code differs from requested code")
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Fatal("unexpected upload parts")
		}
		_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	if err := client.UploadWorkerUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); err != nil {
		t.Fatal(err)
	}
	if mutations != 1 {
		t.Fatalf("expected one atomic upload, got %d", mutations)
	}
	// Remote binding order and JSON object order may change without changing the settings.
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(state.Worker.Settings, &settings)
	bindings, _ := workerRawBindings(settings["bindings"])
	delete(bindings, "REMOVE")
	bindings["MODE"] = json.RawMessage(`{"text":"","name":"MODE","type":"plain_text"}`)
	bindings["KEY"] = json.RawMessage(`{"type":"secret_text","name":"KEY"}`)
	bindings["NEW_KEY"] = json.RawMessage(`{"type":"secret_text","name":"NEW_KEY"}`)
	bindings["CONFIG"] = json.RawMessage(`{"json":{"count":9007199254740993,"token":"private-json-value"},"type":"json","name":"CONFIG"}`)
	items := []json.RawMessage{}
	for _, binding := range bindings {
		items = append(items, binding)
	}
	settings["bindings"], _ = json.Marshal(items)
	state.Worker.Settings, _ = json.Marshal(settings)
	state.Source = source
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("equivalent readback was not verified")
	}
	state.Worker.Settings = bytes.ReplaceAll(state.Worker.Settings, []byte("9007199254740993"), []byte("9007199254740992"))
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("JSON numeric drift was hidden by float rounding")
	}
}

func TestWorkerUpdateRejectsLossyOrAmbiguousEdits(t *testing.T) {
	for _, changes := range [][]WorkerBindingChange{
		{{Name: "DATA", Action: "delete"}},
		{{Name: "CONFIG", Action: "set", Type: "plain_text", Value: "replace"}},
		{{Name: "UNKNOWN", Action: "delete"}},
		{{Name: "MODE", Action: "delete", Value: "unexpected"}},
		{{Name: "MODE", Action: "set", Type: "plain_text"}, {Name: "MODE", Action: "delete"}},
		{{Name: "KEY", Action: "keep"}},
	} {
		if _, err := PrepareWorkerUpdate(updateFixture(), WorkerUpdateInput{Bindings: changes}); err == nil {
			t.Errorf("ambiguous or destructive binding changes accepted: %+v", changes)
		}
	}
	state := updateFixture()
	state.Worker.Settings = bytes.Replace(state.Worker.Settings, []byte(`"logpush":false`), []byte(`"future_setting":{"keep":true},"logpush":false`), 1)
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source}); !errors.Is(err, ErrWorkerUpdateUnsupported) {
		t.Fatalf("unsupported configuration was silently lost: %v", err)
	}
	for _, module := range []string{"../index.js", "/index.js", "bad\r\nname", `bad"name`, `bad\name`, "metadata"} {
		state = updateFixture()
		state.ModuleName = module
		if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source}); err == nil {
			t.Errorf("unsafe module accepted: %q", module)
		}
	}
}

func TestWorkerEditStateReadsCoherentDeployedCode(t *testing.T) {
	for _, scenario := range []string{"ready", "draft", "split", "missing-version", "drift", "extra-module", "invalid-utf8", "service-worker"} {
		t.Run(scenario, func(t *testing.T) {
			var reads, mutations int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					mutations++
					t.Error("edit preview mutated the remote Worker")
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/scripts"):
					_, _ = fmt.Fprintf(w, `{"success":true,"result":[{"id":"fixture","has_modules":%t,"etag":"fixed"}]}`, scenario != "service-worker")
				case strings.HasSuffix(r.URL.Path, "/versions"):
					items := `[{"id":"version-1"}]`
					if scenario == "missing-version" {
						items = `[]`
					}
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"items":%s}}`, items)
				case strings.HasSuffix(r.URL.Path, "/deployments"):
					version, percentage := "version-1", 100
					if scenario == "draft" {
						version = "version-0"
					}
					if scenario == "split" {
						percentage = 50
					}
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"deployments":[{"id":"deployment-1","versions":[{"version_id":%q,"percentage":%d}]}]}}`, version, percentage)
				case strings.HasSuffix(r.URL.Path, "/settings"):
					reads++
					value := "unchanged"
					if scenario == "drift" && reads > 1 {
						value = "changed"
					}
					// JSON bindings are hidden in the public Worker fingerprint but must affect edit preflight.
					_, _ = fmt.Fprintf(w, `{"success":true,"result":{"compatibility_date":"2026-01-01","bindings":[{"name":"CONFIG","type":"json","json":{"token":%q}}]}}`, value)
				default:
					var body bytes.Buffer
					writer := multipart.NewWriter(&body)
					header := make(textproto.MIMEHeader)
					header.Set("Content-Disposition", `form-data; name="main.mjs"; filename="main.mjs"`)
					header.Set("Content-Type", "application/javascript+module")
					part, _ := writer.CreatePart(header)
					if scenario == "invalid-utf8" {
						_, _ = part.Write([]byte{0xff, 0xfe})
					} else {
						_, _ = io.WriteString(part, "export default {}")
					}
					if scenario == "extra-module" {
						part, _ = writer.CreateFormFile("helper.js", "helper.js")
						_, _ = io.WriteString(part, "export const helper = 1")
					}
					_ = writer.Close()
					w.Header().Set("Content-Type", writer.FormDataContentType())
					_, _ = w.Write(body.Bytes())
				}
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			state, err := client.ReadWorkerEditState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if scenario == "ready" {
				if err != nil || state.Source != "export default {}" || state.ModuleName != "main.mjs" || state.VersionID != "version-1" || state.Fingerprint == "" {
					t.Fatalf("valid edit preview was not returned: %+v %v", state, err)
				}
			} else if err == nil {
				t.Fatal("incoherent or unsupported Worker was accepted for editing")
			}
			if mutations != 0 {
				t.Fatal("edit preview wrote to the remote API")
			}
		})
	}
}

func TestWorkerUpdateDoesNotReplayFailedUpload(t *testing.T) {
	state := updateFixture()
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source})
	if err != nil {
		t.Fatal(err)
	}
	var attempts int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":10000,"message":"echoed-secret-must-not-escape"}]}`)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	err = client.UploadWorkerUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
	if err == nil || strings.Contains(err.Error(), "echoed-secret") || attempts != 1 {
		t.Fatalf("failed upload retried or exposed upstream plaintext: attempts=%d error=%v", attempts, err)
	}
}
