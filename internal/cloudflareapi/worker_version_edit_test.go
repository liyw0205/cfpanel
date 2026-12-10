package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const versionEditDeploymentID = "33333333-3333-4333-8333-333333333333"
const versionEditScriptSettings = `{"logpush":true,"tags":["keep","current"],"tail_consumers":[],"observability":{"enabled":true,"secret_token":"fixture-script-private"}}`

type versionEditUpstream struct {
	content     func(int) map[string]any
	script      func(int) json.RawMessage
	deployments func(int) []WorkerDeployment
	contentGets int
	scriptGets  int
	deployGets  int
	requests    []string
	statusPath  string
	status      int
	upload      map[string]json.RawMessage
}

func versionEditContent() map[string]any {
	value := versionContentFixture()
	delete(value, "assets")
	value["containers"] = []any{map[string]any{"class_name": "Runner", "image": "fixture/image:1"}}
	value["package_dependencies"] = []any{map[string]any{"name": "fixture", "version": "1.0.0"}}
	return value
}

func newVersionEditUpstream(t *testing.T) (*Client, *versionEditUpstream) {
	t.Helper()
	fixture := &versionEditUpstream{
		content: func(int) map[string]any { return versionEditContent() },
		script:  func(int) json.RawMessage { return json.RawMessage(versionEditScriptSettings) },
		deployments: func(int) []WorkerDeployment {
			return []WorkerDeployment{{ID: versionEditDeploymentID, Versions: []WorkerTraffic{{VersionID: contentVersionID, Percentage: 100}}}}
		},
	}
	account := strings.Repeat("a", 32)
	scriptPath := "/accounts/" + account + "/workers/scripts/fixture"
	versionPath := "/accounts/" + account + "/workers/workers/fixture/versions"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.requests = append(fixture.requests, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("fixture authorization missing")
		}
		if fixture.status != 0 && r.URL.Path == fixture.statusPath {
			w.WriteHeader(fixture.status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 10000, "message": "fixture failure"}}})
			return
		}
		var result any
		switch {
		case r.Method == http.MethodGet && r.URL.Path == scriptPath+"/deployments" && r.URL.RawQuery == "":
			fixture.deployGets++
			result = map[string]any{"deployments": fixture.deployments(fixture.deployGets)}
		case r.Method == http.MethodGet && r.URL.Path == versionPath+"/"+contentVersionID && r.URL.RawQuery == "include=modules,sourcemaps":
			fixture.contentGets++
			result = fixture.content(fixture.contentGets)
		case r.Method == http.MethodGet && r.URL.Path == scriptPath+"/script-settings" && r.URL.RawQuery == "":
			fixture.scriptGets++
			result = fixture.script(fixture.scriptGets)
		case r.Method == http.MethodGet && r.URL.Path == scriptPath+"/versions" && r.URL.RawQuery == "page=1&per_page=1":
			result = map[string]any{"items": []any{map[string]any{"id": updatedContentVersionID}}}
		case r.Method == http.MethodPost && r.URL.Path == versionPath && r.URL.RawQuery == "deploy=true":
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&fixture.upload) != nil {
				t.Error("version upload is not complete JSON")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			result = map[string]any{"id": updatedContentVersionID, "number": 4, "created_on": "2026-12-10T01:00:00Z"}
		default:
			t.Errorf("unexpected latest, script-content or write request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	t.Cleanup(server.Close)
	return &Client{HTTP: server.Client(), BaseURL: server.URL}, fixture
}

func TestReadWorkerVersionEditStateUsesDeployedVersionAndIndependentSettings(t *testing.T) {
	client, upstream := newVersionEditUpstream(t)
	state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if upstream.deployGets != 2 || upstream.contentGets != 2 || upstream.scriptGets != 2 || len(upstream.requests) != 6 {
		t.Fatalf("incomplete consistency check: %v", upstream.requests)
	}
	if state.VersionID != contentVersionID || state.DeploymentID != versionEditDeploymentID || state.VersionNumber != 3 || state.ModuleName != "src/worker.mjs" || len(state.Bundle.Modules) != 2 || len(state.SourceMaps) != 1 {
		t.Fatal("deployed version identity or complete modules lost")
	}
	if !bytes.Equal(state.Bundle.Modules[1].Content, []byte{0, 1, 255}) || state.Worker.CompatibilityDate != "2026-11-01" || state.Worker.HasAssets || !state.Worker.HasModules {
		t.Fatal("binary module or version configuration changed")
	}
	settings := state.Worker.ScriptSettings
	if settings.Logpush == nil || !*settings.Logpush || settings.Tags == nil || !slices.Equal(*settings.Tags, []string{"keep", "current"}) || !settings.TailConsumersEditable || !settings.Observability.Present || !settings.Observability.Value.Enabled.Present || !settings.Observability.Value.Enabled.Value {
		t.Fatal("independent script settings were not projected")
	}
	if state.BundleSHA256 != WorkerBundleHash(state.Bundle) || state.ArtifactSHA256 == state.BundleSHA256 || state.CombinedSettingsSHA256 == state.SettingsSHA256 || len(state.Fingerprint) != 64 || len(state.Worker.Fingerprint) != 64 {
		t.Fatal("runtime, full artifact, extended configuration and identity were conflated")
	}
	mode := false
	for _, binding := range state.Worker.Bindings {
		if binding.Name == "MODE" {
			mode = binding.Text != nil && *binding.Text == "production"
		}
		if binding.Name == "AUTH" && (!binding.Sensitive || binding.Text != nil) {
			t.Fatal("old Secret was exposed")
		}
	}
	if !mode {
		t.Fatal("bindings did not come from the deployed version")
	}
	encoded, _ := json.Marshal(state)
	for _, secret := range []string{"fixture-secret-value", "fixture-private-value", "fixture-secret-key", "fixture-derived-secret", "fixture-script-private", "fixture-token"} {
		if bytes.Contains(encoded, []byte(secret)) {
			t.Fatalf("editor exposed private metadata: %s", secret)
		}
	}
	for _, key := range []string{`"VersionContent"`, `"ScriptSettings"`, `"metadata"`, `"containers"`, `"package_dependencies"`, `"env"`} {
		if bytes.Contains(encoded, []byte(key)) {
			t.Fatalf("private baseline serialized: %s", key)
		}
	}
	if len(state.VersionContent.Metadata) == 0 || len(state.ScriptSettings) == 0 {
		t.Fatal("private upload baseline missing")
	}
	// The old scripts inherit guard must still reject a newer, undeployed draft.
	if _, _, err := client.WorkerActiveVersion(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture"); !errors.Is(err, ErrWorkerVersionConflict) {
		t.Fatalf("scripts inherit guard was weakened: %v", err)
	}
}

func TestReadWorkerVersionEditStateRejectsReadDrift(t *testing.T) {
	cases := map[string]func(*versionEditUpstream){
		"code": func(f *versionEditUpstream) {
			f.content = func(n int) map[string]any {
				v := versionEditContent()
				if n == 2 {
					v["modules"].([]any)[0] = versionModule("src/worker.mjs", "application/javascript+module", []byte("export default {}"))
				}
				return v
			}
		},
		"source map": func(f *versionEditUpstream) {
			f.content = func(n int) map[string]any {
				v := versionEditContent()
				if n == 2 {
					v["modules"].([]any)[2] = versionModule("src/worker.mjs.map", "application/source-map", []byte(`{"version":3,"sources":["changed.ts"],"mappings":""}`))
				}
				return v
			}
		},
		"extended runtime settings": func(f *versionEditUpstream) {
			f.content = func(n int) map[string]any {
				v := versionEditContent()
				if n == 2 {
					v["containers"].([]any)[0].(map[string]any)["image"] = "fixture/image:2"
				}
				return v
			}
		},
		"assets config": func(f *versionEditUpstream) {
			f.content = func(n int) map[string]any {
				v := versionContentFixture()
				if n == 2 {
					v["assets"].(map[string]any)["config"] = map[string]any{"html_handling": "auto-trailing-slash"}
				}
				return v
			}
		},
		"script settings": func(f *versionEditUpstream) {
			f.script = func(n int) json.RawMessage {
				if n == 2 {
					return json.RawMessage(`{"logpush":false,"tags":[],"tail_consumers":[],"observability":{"enabled":true}}`)
				}
				return json.RawMessage(versionEditScriptSettings)
			}
		},
		"script changed during version reread": func(f *versionEditUpstream) {
			changed := false
			f.content = func(n int) map[string]any {
				changed = n == 2
				return versionEditContent()
			}
			f.script = func(int) json.RawMessage {
				if changed {
					return json.RawMessage(`{"logpush":false,"tags":[],"tail_consumers":[],"observability":{"enabled":true}}`)
				}
				return json.RawMessage(versionEditScriptSettings)
			}
		},
		"deployment id": func(f *versionEditUpstream) {
			original := f.deployments
			f.deployments = func(n int) []WorkerDeployment {
				v := original(n)
				if n == 2 {
					v[0].ID = "44444444-4444-4444-8444-444444444444"
				}
				return v
			}
		},
		"deployment version": func(f *versionEditUpstream) {
			original := f.deployments
			f.deployments = func(n int) []WorkerDeployment {
				v := original(n)
				if n == 2 {
					v[0].Versions[0].VersionID = updatedContentVersionID
				}
				return v
			}
		},
		"split traffic": func(f *versionEditUpstream) {
			original := f.deployments
			f.deployments = func(n int) []WorkerDeployment {
				v := original(n)
				if n == 2 {
					v[0].Versions = []WorkerTraffic{{VersionID: contentVersionID, Percentage: 50}, {VersionID: updatedContentVersionID, Percentage: 50}}
				}
				return v
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			client, upstream := newVersionEditUpstream(t)
			mutate(upstream)
			state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if !errors.Is(err, ErrWorkerUpdateChanged) || state.VersionID != "" || upstream.upload != nil {
				t.Fatalf("mixed baseline accepted or written: %v", err)
			}
		})
	}
}

func TestReadWorkerVersionEditStateKeepsEquivalentSettingsStable(t *testing.T) {
	client, upstream := newVersionEditUpstream(t)
	upstream.script = func(n int) json.RawMessage {
		if n == 2 {
			return json.RawMessage(`{"observability":{"secret_token":"fixture-script-private","enabled":true},"tail_consumers":[],"tags":["current","keep"],"logpush":true}`)
		}
		return json.RawMessage(versionEditScriptSettings)
	}
	upstream.content = func(n int) map[string]any {
		v := versionEditContent()
		if n == 2 {
			slices.Reverse(v["bindings"].([]any))
			slices.Reverse(v["modules"].([]any))
		}
		return v
	}
	state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
	if err != nil || state.VersionID != contentVersionID || len(upstream.requests) != 6 {
		t.Fatalf("semantically equivalent snapshot treated as drift: %v", err)
	}
}

func TestReadWorkerVersionEditStateRejectsUnsupportedBaselines(t *testing.T) {
	cases := map[string]struct {
		mutate func(*versionEditUpstream)
		want   error
	}{
		"unknown runtime": {func(f *versionEditUpstream) {
			f.content = func(int) map[string]any { v := versionEditContent(); v["unknown_runtime"] = true; return v }
		}, ErrWorkerUpdateUnsupported},
		"migrations": {func(f *versionEditUpstream) {
			f.content = func(int) map[string]any {
				v := versionEditContent()
				v["migrations"] = map[string]string{"new_tag": "private"}
				return v
			}
		}, ErrWorkerUpdateUnsupported},
		"unknown script setting": {func(f *versionEditUpstream) {
			f.script = func(int) json.RawMessage { return json.RawMessage(`{"unknown_setting":"fixture-token"}`) }
		}, ErrWorkerUpdateUnsupported},
		"split deployment": {func(f *versionEditUpstream) {
			f.deployments = func(int) []WorkerDeployment {
				return []WorkerDeployment{{ID: versionEditDeploymentID, Versions: []WorkerTraffic{{VersionID: contentVersionID, Percentage: 50}, {VersionID: updatedContentVersionID, Percentage: 50}}}}
			}
		}, ErrWorkerVersionConflict},
		"version alias": {func(f *versionEditUpstream) {
			f.deployments = func(int) []WorkerDeployment {
				return []WorkerDeployment{{ID: versionEditDeploymentID, Versions: []WorkerTraffic{{VersionID: "latest", Percentage: 100}}}}
			}
		}, ErrWorkerVersionConflict},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			client, upstream := newVersionEditUpstream(t)
			test.mutate(upstream)
			state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if !errors.Is(err, test.want) || state.VersionID != "" || upstream.upload != nil {
				t.Fatalf("unsupported baseline accepted: %v", err)
			}
		})
	}
}

func TestReadWorkerVersionEditStateNeverRetriesOrFallsBack(t *testing.T) {
	account := strings.Repeat("a", 32)
	for _, endpoint := range []struct {
		path  string
		calls int
	}{
		{"/accounts/" + account + "/workers/scripts/fixture/deployments", 1},
		{"/accounts/" + account + "/workers/workers/fixture/versions/" + contentVersionID, 2},
		{"/accounts/" + account + "/workers/scripts/fixture/script-settings", 3},
	} {
		for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", endpoint.path, status), func(t *testing.T) {
				client, upstream := newVersionEditUpstream(t)
				upstream.statusPath, upstream.status = endpoint.path, status
				state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", account, "fixture")
				var apiErr *Error
				if !errors.As(err, &apiErr) || apiErr.Status != status || state.VersionID != "" || len(upstream.requests) != endpoint.calls {
					t.Fatalf("upstream failure retried or hidden: requests=%v err=%v", upstream.requests, err)
				}
			})
		}
	}
	client, upstream := newVersionEditUpstream(t)
	if _, err := client.ReadWorkerVersionEditState(context.Background(), "", account, "fixture"); err == nil || len(upstream.requests) != 0 {
		t.Fatal("empty credential caused an upstream request")
	}
}

func TestWorkerVersionEditStateFeedsPinnedVersionUpload(t *testing.T) {
	client, upstream := newVersionEditUpstream(t)
	account := strings.Repeat("a", 32)
	state, err := client.ReadWorkerVersionEditState(context.Background(), "fixture-token", account, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareWorkerVersionUpdate("fixture", state.VersionContent, state.ScriptSettings, WorkerVersionUpdateInput{WorkerUpdateInput: WorkerUpdateInput{Bindings: []WorkerBindingChange{{Name: "NEW", Action: "set", Type: "plain_text", Value: "explicit"}}}})
	if err != nil || plan.ArtifactSHA256 != state.ArtifactSHA256 {
		t.Fatalf("fixed editor baseline cannot prepare a complete update: %v", err)
	}
	receipt, err := client.UploadWorkerVersionUpdate(context.Background(), "fixture-token", account, "fixture", plan)
	if err != nil || receipt.VersionID != updatedContentVersionID || len(upstream.requests) != 7 {
		t.Fatalf("pinned editor/upload flow failed: %v", err)
	}
	var bindings []map[string]string
	if json.Unmarshal(upstream.upload["bindings"], &bindings) != nil || len(bindings) != 4 {
		t.Fatal("bindings not uploaded")
	}
	for _, binding := range bindings {
		if binding["name"] == "NEW" {
			if binding["type"] != "plain_text" || binding["text"] != "explicit" || binding["version_id"] != "" {
				t.Fatal("explicit value inherited instead")
			}
		} else if binding["type"] != "inherit" || binding["version_id"] != state.VersionID {
			t.Fatal("old binding inherited from latest, not deployed version")
		}
	}
	var modules []map[string]string
	if json.Unmarshal(upstream.upload["modules"], &modules) != nil || len(modules) != 3 || modules[2]["content_type"] != "application/source-map" || upstream.upload["containers"] == nil || upstream.upload["package_dependencies"] == nil {
		t.Fatal("complete modules, maps or extended runtime configuration lost")
	}
	for _, key := range []string{"logpush", "tags", "observability", "tail_consumers", "keep_assets", "env"} {
		if upstream.upload[key] != nil {
			t.Fatalf("non-versioned settings or private derived state uploaded: %s", key)
		}
	}
}
