package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const updatedContentVersionID = "22222222-2222-4222-8222-222222222222"

func versionUpdateContent(t *testing.T, assets bool) WorkerVersionContent {
	t.Helper()
	fixture := versionContentFixture()
	if !assets {
		delete(fixture, "assets")
	}
	fixture["containers"] = []any{map[string]any{"class_name": "Runner", "image": "fixture/image:1"}}
	fixture["package_dependencies"] = []any{map[string]any{"name": "fixture", "version": "1.0.0"}}
	content, err := readWorkerVersionContent(versionContentRaw(t, fixture), contentVersionID)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestUploadWorkerVersionUpdateUsesPinnedBindingsAndCompleteModules(t *testing.T) {
	content := versionUpdateContent(t, false)
	tags := []string{"changed"}
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{"logpush":false,"tags":["keep"],"observability":{"enabled":true},"tail_consumers":[]}`), WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{
		Bindings:       []WorkerBindingChange{{Name: "MODE", Action: "delete"}, {Name: "NEW_SECRET", Action: "set", Type: "secret_text", Value: "fixture-new-secret"}},
		ScriptSettings: &WorkerScriptSettingsChange{Tags: &tags},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if string(plan.ScriptSettingsPatch()) != `{"tags":["changed"]}` || plan.ArtifactSHA256 != content.ArtifactSHA256 || plan.CombinedSettingsSHA256 == plan.SettingsSHA256 {
		t.Fatal("script patch, complete artifact or opaque runtime settings were lost")
	}
	patch := plan.ScriptSettingsPatch()
	patch[0] = 'x'
	if plan.ScriptSettingsPatch()[0] != '{' {
		t.Fatal("patch accessor exposes mutable private state")
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/workers/workers/fixture/versions" || r.URL.RawQuery != "deploy=true" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected version upload: %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid JSON upload")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, field := range []string{"keep_assets", "env", "id", "number", "created_on", "logpush", "tags", "tail_consumers", "observability", "assets"} {
			if body[field] != nil {
				t.Errorf("unexpected version field %s", field)
			}
		}
		if string(body["main_module"]) != `"src/worker.mjs"` || string(body["compatibility_date"]) != `"2026-11-01"` || body["containers"] == nil || body["package_dependencies"] == nil {
			t.Error("runtime settings were discarded")
		}
		var bindings []map[string]string
		if json.Unmarshal(body["bindings"], &bindings) != nil || len(bindings) != 3 {
			t.Error("explicit binding change was lost")
		}
		for _, binding := range bindings {
			if binding["name"] == "NEW_SECRET" {
				if binding["type"] != "secret_text" || binding["text"] != "fixture-new-secret" || binding["version_id"] != "" {
					t.Error("new secret was inherited or corrupted")
				}
			} else if binding["type"] != "inherit" || binding["version_id"] != contentVersionID {
				t.Error("binding did not inherit the exact source version")
			}
		}
		var modules []struct {
			Name          string `json:"name"`
			ContentType   string `json:"content_type"`
			ContentBase64 string `json:"content_base64"`
		}
		if json.Unmarshal(body["modules"], &modules) != nil || len(modules) != 3 {
			t.Error("complete module set was lost")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		want := append(append([]WorkerModule{}, content.Bundle.Modules...), content.SourceMaps...)
		for i, module := range modules {
			data, err := base64.StdEncoding.DecodeString(module.ContentBase64)
			if err != nil || module.Name != want[i].Name || !bytes.Equal(data, want[i].Content) || i == 2 && module.ContentType != "application/source-map" {
				t.Error("binary module or independent source map changed")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": updatedContentVersionID, "number": 4, "created_on": "2026-12-10T01:00:00Z", "env": map[string]string{"SECRET": "fixture-response-secret"}, "assets": map[string]string{"jwt": "fixture-response-jwt"}}})
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), BaseURL: server.URL}
	receipt, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
	if err != nil || calls != 1 || receipt.VersionID != updatedContentVersionID || receipt.Number != 4 || receipt.CreatedAt.IsZero() || !receipt.ScriptSettingsPending {
		t.Fatalf("upload did not return a distinct, pending receipt: calls=%d err=%v", calls, err)
	}
	raw, _ := json.Marshal(receipt)
	for _, secret := range []string{"fixture-token", "fixture-new-secret", "fixture-response-secret", "fixture-response-jwt"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("receipt exposes private inputs or response metadata")
		}
	}
	if bytes.Contains(content.Metadata, []byte(`"version_id"`)) || len(content.SourceMaps) != 1 {
		t.Fatal("upload mutated the source version snapshot")
	}
}

func TestPrepareWorkerVersionUpdateRequiresExplicitSourceMapChanges(t *testing.T) {
	content := versionUpdateContent(t, false)
	source := "export default { fetch() { return new Response('new') } }"
	input := WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Source: &source}}
	if _, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input); !errors.Is(err, ErrWorkerVersionSourceMaps) {
		t.Fatal("stale mapping silently uploaded", err)
	}
	empty := []WorkerModule{}
	input.SourceMaps = &empty
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input)
	if err != nil || len(plan.sourceMaps) != 0 || WorkerBundleEntry(plan.bundle) != source || plan.ArtifactSHA256 != plan.BundleSHA256 {
		t.Fatal("explicit mapping removal or source update failed", err)
	}
	maps := []WorkerModule{{Name: "src/worker.mjs.map", Type: "sourcemap", Content: []byte(`{"version":3,"sources":["new.ts"],"mappings":""}`)}}
	input.SourceMaps = &maps
	if plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input); err != nil || len(plan.sourceMaps) != 1 || plan.ArtifactSHA256 == plan.BundleSHA256 {
		t.Fatal("explicit mapping replacement failed", err)
	}
	if _, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), WorkerVersionUpdateInput{SourceMaps: &empty}); err != nil {
		t.Fatal("source-map-only edit rejected", err)
	}
	maps[0].Name = content.Bundle.MainModule
	if _, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input); err == nil {
		t.Fatal("conflicting map filename accepted")
	}
}

func TestWorkerVersionUpdateAssetsAreExplicitAndNeverUseOldJWT(t *testing.T) {
	content := versionUpdateContent(t, true)
	input := WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Compatibility: &WorkerCompatibility{Date: "2026-12-01"}}}
	if _, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input); !errors.Is(err, ErrWorkerVersionAssetsPreserve) {
		t.Fatal("unproven asset preservation accepted", err)
	}
	assets := assetsFixture()
	input.Assets = &assets
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), input)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Assets struct {
				JWT    string             `json:"jwt"`
				Config WorkerAssetsConfig `json:"config"`
			} `json:"assets"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Assets.JWT != "fixture-fresh-completion-jwt" || body.Assets.Config != assets.Config {
			t.Error("fresh asset completion/config was lost")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": updatedContentVersionID, "number": 4, "created_on": "2026-12-10T01:00:00Z"}})
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), BaseURL: server.URL}
	if _, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); !errors.Is(err, ErrWorkerAssets) || calls != 0 {
		t.Fatal("asset version submitted without fresh completion", err)
	}
	receipt, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan, "fixture-fresh-completion-jwt")
	if err != nil || calls != 1 || receipt.ScriptSettingsPending {
		t.Fatal("explicit complete asset replacement failed", err)
	}
	plan.Assets = nil
	if _, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); !errors.Is(err, ErrWorkerVersionAssetsPreserve) || calls != 1 {
		t.Fatal("writer allowed unproven asset preservation", err)
	}
}

func TestReadWorkerScriptSettingsIsIndependentAndPreservesCompleteJSON(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+strings.Repeat("a", 32)+"/workers/scripts/fixture/script-settings" || r.URL.RawQuery != "" {
			t.Error("script settings were read from the version or latest settings")
		}
		_, _ = fmt.Fprint(w, `{"success":true,"result":{"logpush":false,"tags":[],"tail_consumers":[],"observability":{"enabled":false,"logs":{"enabled":true,"invocation_logs":false,"persist":true}},"future_setting":{"value":1}}}`)
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), BaseURL: server.URL}
	settings, err := client.ReadWorkerScriptSettings(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
	if err != nil || calls != 1 || !bytes.Contains(settings, []byte(`"persist":true`)) || !bytes.Contains(settings, []byte(`"future_setting"`)) {
		t.Fatal("complete independent settings lost", err)
	}
	content := versionUpdateContent(t, false)
	input := WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Compatibility: &WorkerCompatibility{Date: "2026-12-01"}}}
	if _, err := PrepareWorkerVersionUpdate("fixture", content, settings, input); !errors.Is(err, ErrWorkerUpdateUnsupported) {
		t.Fatal("unknown non-versioned setting silently discarded", err)
	}
	for _, settings := range []string{`null`, `[]`, `{"logpush":"true"}`} {
		if _, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(settings), input); err == nil {
			t.Fatal("invalid independent settings accepted")
		}
	}
	for _, field := range []string{"future_version_setting", "migrations"} {
		copy := content
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(content.Metadata, &fields)
		fields[field] = json.RawMessage(`{"value":1}`)
		copy.Metadata, _ = json.Marshal(fields)
		if _, err := PrepareWorkerVersionUpdate("fixture", copy, json.RawMessage(`{}`), input); !errors.Is(err, ErrWorkerUpdateUnsupported) {
			t.Fatal("unknown configuration or lifecycle migration was replayed", err)
		}
	}
}

func TestUploadWorkerVersionUpdateValidatesAndRedactsExportsReceipt(t *testing.T) {
	content := versionUpdateContent(t, false)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(content.Metadata, &fields)
	fields["exports"] = json.RawMessage(`{"ChatRoom":{"type":"durable-object","storage":"sqlite"}}`)
	content.Metadata, _ = json.Marshal(fields)
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Bindings: []WorkerBindingChange{{Name: "NEW", Action: "set", Type: "secret_text", Value: "fixture-new-secret"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"valid", "missing", "deleted"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				reconciliation := classReceipt(t)
				reconciliation.Created = []string{}
				reconciliation.Info = []WorkerExportsNotice{{Class: "ChatRoom", Message: "fixture-token fixture-new-secret", Scenario: "already-existing"}}
				if mode == "missing" {
					reconciliation = nil
				} else if mode == "deleted" {
					reconciliation.Deleted = []string{"ChatRoom"}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": updatedContentVersionID, "number": 4, "created_on": "2026-12-10T01:00:00Z", "exports_reconciliation": reconciliation}})
			}))
			defer server.Close()
			client := &Client{HTTP: server.Client(), BaseURL: server.URL}
			receipt, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
			if calls != 1 || (err == nil) != (mode == "valid") {
				t.Fatal("unsafe or missing reconciliation was accepted/retried", err)
			}
			if mode == "valid" {
				raw, _ := json.Marshal(receipt)
				if receipt.Reconciliation == nil || bytes.Contains(raw, []byte("fixture-token")) || bytes.Contains(raw, []byte("fixture-new-secret")) {
					t.Fatal("reconciliation notice exposed credentials")
				}
			}
		})
	}
}

func TestUploadWorkerVersionUpdateDoesNotRetryUncertainResults(t *testing.T) {
	content := versionUpdateContent(t, false)
	plan, err := PrepareWorkerVersionUpdate("fixture", content, json.RawMessage(`{}`), WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Compatibility: &WorkerCompatibility{Date: "2026-12-01"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"403", "429", "500", "missing-result", "same-version", "alias-version", "missing-number", "missing-time"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				result := map[string]any{"id": updatedContentVersionID, "number": 4, "created_on": "2026-12-10T01:00:00Z"}
				switch mode {
				case "403", "429", "500":
					status := map[string]int{"403": 403, "429": 429, "500": 500}[mode]
					w.WriteHeader(status)
					_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":10000,"message":"fixture-private-response"}]}`)
					return
				case "missing-result":
					result = nil
				case "same-version":
					result["id"] = contentVersionID
				case "alias-version":
					result["id"] = "latest"
				case "missing-number":
					delete(result, "number")
				case "missing-time":
					delete(result, "created_on")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer server.Close()
			client := &Client{HTTP: server.Client(), BaseURL: server.URL}
			receipt, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan)
			if err == nil || calls != 1 || receipt.VersionID != "" || strings.Contains(err.Error(), "fixture-private") {
				t.Fatal("uncertain upload was retried, accepted or exposed upstream messages", err)
			}
		})
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()
	client := &Client{HTTP: server.Client(), BaseURL: server.URL}
	for _, input := range [][3]string{{"invalid", "fixture", "fixture-token"}, {strings.Repeat("a", 32), "other", "fixture-token"}, {strings.Repeat("a", 32), "fixture", ""}} {
		if _, err := client.UploadWorkerVersionUpdate(context.Background(), input[2], input[0], input[1], plan); err == nil {
			t.Fatal("invalid upload address accepted")
		}
	}
	if calls != 0 {
		t.Fatal("invalid identity made a request")
	}
}
