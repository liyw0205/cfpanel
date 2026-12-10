package cloudflareapi

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const snapshotScriptSettings = `{"logpush":true,"tags":["keep"],"tail_consumers":[],"observability":{"enabled":true,"logs":{"enabled":true,"persist":true}}}`

func snapshotContent(t *testing.T) WorkerVersionContent {
	t.Helper()
	content, err := readWorkerVersionContent(versionContentRaw(t, versionEditContent()), contentVersionID)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestWorkerVersionSnapshotStatePreservesCompleteLocalBaseline(t *testing.T) {
	content := snapshotContent(t)
	script := json.RawMessage(snapshotScriptSettings)
	before, _ := json.Marshal(content)
	metadata := bytes.Clone(content.Metadata)
	state, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, script)
	if err != nil {
		t.Fatal(err)
	}
	if state.VersionID != content.ID || state.VersionNumber != content.Number || state.DeploymentID != versionEditDeploymentID || state.BundleSHA256 != content.BundleSHA256 || state.ArtifactSHA256 != content.ArtifactSHA256 || len(state.SourceMaps) != 1 || !bytes.Equal(state.Bundle.Modules[1].Content, []byte{0, 1, 255}) {
		t.Fatal("complete local version identity or artifact lost")
	}
	if state.SettingsSHA256 == state.CombinedSettingsSHA256 || state.BundleSHA256 == state.ArtifactSHA256 || len(state.Fingerprint) != 64 || !bytes.Contains(state.VersionContent.Metadata, []byte(`"containers"`)) || !bytes.Contains(state.ScriptSettings, []byte(`"persist":true`)) {
		t.Fatal("extended runtime, independent settings or complete digests lost")
	}
	encoded, _ := json.Marshal(state)
	for _, private := range []string{`"VersionContent"`, `"ScriptSettings"`, `"metadata"`, `"containers"`, `"package_dependencies"`, "fixture-secret-value", "fixture-private-value", "fixture-secret-key"} {
		if bytes.Contains(encoded, []byte(private)) {
			t.Fatalf("private baseline exposed: %s", private)
		}
	}
	after, _ := json.Marshal(content)
	if !bytes.Equal(before, after) || !bytes.Equal(metadata, content.Metadata) || string(script) != snapshotScriptSettings {
		t.Fatal("snapshot reconstruction mutated the input")
	}
	content.SourceMaps = []WorkerModule{}
	content.ArtifactSHA256 = content.BundleSHA256
	if state, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, script); err != nil || len(state.SourceMaps) != 0 {
		t.Fatal("version without source maps rejected", err)
	}
}

func TestWorkerVersionSnapshotStateRedactsRestoredMetadata(t *testing.T) {
	fixture := versionContentFixture()
	content, err := readWorkerVersionContent(versionContentRaw(t, fixture), contentVersionID)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, json.RawMessage(snapshotScriptSettings))
	if err != nil {
		t.Fatal(err)
	}
	// Restored metadata is untrusted even when the original reader redacted it.
	delete(fixture, "modules")
	content.Metadata, _ = json.Marshal(fixture)
	state, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, json.RawMessage(snapshotScriptSettings))
	if err != nil || state.Fingerprint != baseline.Fingerprint || !state.Worker.HasAssets {
		t.Fatal("safe restored baseline changed identity", err)
	}
	for _, secret := range []string{"fixture-secret-value", "fixture-private-value", "fixture-secret-key", "fixture-derived-secret", "fixture-asset-upload-token", `"env"`, `"modules"`} {
		if bytes.Contains(state.VersionContent.Metadata, []byte(secret)) {
			t.Fatalf("restored metadata exposed %s", secret)
		}
	}
	if !bytes.Contains(state.VersionContent.Metadata, []byte(`"html_handling":"none"`)) {
		t.Fatal("asset configuration was removed with its expired upload token")
	}
}

func TestWorkerVersionSnapshotStateRejectsCorruptionAndUnsafeSettings(t *testing.T) {
	cases := map[string]func(*WorkerVersionContent, *json.RawMessage){
		"version alias":        func(v *WorkerVersionContent, _ *json.RawMessage) { v.ID = "latest" },
		"version prefix":       func(v *WorkerVersionContent, _ *json.RawMessage) { v.ID = "11111111" },
		"version number":       func(v *WorkerVersionContent, _ *json.RawMessage) { v.Number++ },
		"timestamp":            func(v *WorkerVersionContent, _ *json.RawMessage) { v.CreatedAt = v.CreatedAt.Add(time.Second) },
		"entry":                func(v *WorkerVersionContent, _ *json.RawMessage) { v.Bundle.MainModule = "missing.mjs" },
		"runtime digest":       func(v *WorkerVersionContent, _ *json.RawMessage) { v.BundleSHA256 = strings.Repeat("0", 64) },
		"artifact digest":      func(v *WorkerVersionContent, _ *json.RawMessage) { v.ArtifactSHA256 = strings.Repeat("0", 64) },
		"asset flag":           func(v *WorkerVersionContent, _ *json.RawMessage) { v.HasAssets = true },
		"binary content":       func(v *WorkerVersionContent, _ *json.RawMessage) { v.Bundle.Modules[1].Content = []byte{1} },
		"map content":          func(v *WorkerVersionContent, _ *json.RawMessage) { v.SourceMaps[0].Content = []byte(`{"version":3}`) },
		"map collision":        func(v *WorkerVersionContent, _ *json.RawMessage) { v.SourceMaps[0].Name = v.Bundle.MainModule },
		"metadata":             func(v *WorkerVersionContent, _ *json.RawMessage) { v.Metadata = json.RawMessage(`null`) },
		"script JSON":          func(_ *WorkerVersionContent, s *json.RawMessage) { *s = json.RawMessage(`{"tags":[]}{}`) },
		"unknown script field": func(_ *WorkerVersionContent, s *json.RawMessage) { *s = json.RawMessage(`{"future_config":true}`) },
		"script credential": func(_ *WorkerVersionContent, s *json.RawMessage) {
			*s = json.RawMessage(`{"observability":{"enabled":true,"secret_token":"never-persist-this"}}`)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			content, script := snapshotContent(t), json.RawMessage(snapshotScriptSettings)
			change(&content, &script)
			if _, err := WorkerVersionSnapshotState("fixture", versionEditDeploymentID, content, script); err == nil || strings.Contains(err.Error(), "never-persist-this") {
				t.Fatal("unsafe or corrupt local snapshot accepted", err)
			}
		})
	}
	for _, address := range [][2]string{{"../fixture", versionEditDeploymentID}, {"fixture", "../deployment"}} {
		if _, err := WorkerVersionSnapshotState(address[0], address[1], snapshotContent(t), json.RawMessage(snapshotScriptSettings)); err == nil {
			t.Fatal("unsafe local address accepted")
		}
	}
}
