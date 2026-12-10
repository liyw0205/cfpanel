package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/config"
)

func TestWorkerVersionHistoryHTTPZIPAndConfigurationBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	account, name, id := strings.Repeat("a", 32), "fixture", strings.Repeat("1", 24)
	if err := a.Accounts.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.BeforeVersionSnapshot(); err != nil || a.Config().SchemaVersion != 48 {
		t.Fatal("snapshot schema hook not wired", err)
	}
	if cfg, err := config.Load(a.Store); err != nil || cfg.SchemaVersion != 48 {
		t.Fatal("snapshot schema not durable", err)
	}
	bundle := cloudflareapi.SingleWorkerBundle("src/worker.mjs", "export default {fetch(){return new Response('original')}}")
	bundle.Modules = append(bundle.Modules, cloudflareapi.WorkerModule{Name: "data.bin", Type: "data", Content: []byte{0, 255, 128}})
	maps := []cloudflareapi.WorkerModule{{Name: "src/worker.mjs.map", Type: "sourcemap", Content: []byte(`{"version":3,"sources":["worker.ts"],"mappings":""}`)}}
	content := cloudflareapi.WorkerVersionContent{
		ID: "11111111-1111-4111-8111-111111111111", Number: 3, CreatedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Bundle: bundle, SourceMaps: maps,
		BundleSHA256:   cloudflareapi.WorkerBundleHash(bundle),
		ArtifactSHA256: cloudflareapi.WorkerBundleHash(cloudflareapi.WorkerBundle{MainModule: bundle.MainModule, Modules: append(append([]cloudflareapi.WorkerModule{}, bundle.Modules...), maps...)}),
		Metadata:       json.RawMessage(`{"id":"11111111-1111-4111-8111-111111111111","number":3,"created_on":"2026-12-01T12:00:00Z","main_module":"src/worker.mjs","compatibility_date":"2026-11-01","bindings":[{"name":"MODE","type":"plain_text","text":"original"},{"name":"AUTH","type":"secret_text","text":"fixture-version-secret"}],"containers":[{"class_name":"Runner","image":"fixture/image:1"}]}`),
	}
	state, err := cloudflareapi.WorkerVersionSnapshotState(name, "33333333-3333-4333-8333-333333333333", content, json.RawMessage(`{"logpush":true,"tags":["keep"],"tail_consumers":[],"observability":{"enabled":true,"logs":{"persist":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	// Build a valid local payload without exposing a production snapshot-save API.
	payload := map[string]any{
		"schema": 4, "id": id, "accountId": account, "name": name, "scriptType": "modules", "bundle": state.Bundle, "settings": state.Worker.Settings,
		"version":         map[string]any{"number": 3, "createdAt": state.VersionContent.CreatedAt, "sourceMaps": state.SourceMaps},
		"versionMetadata": state.VersionContent.Metadata, "versionScriptSettings": state.ScriptSettings,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	entry := apps.WorkerHistoryEntry{Purpose: "version", ID: id, AccountID: account, Name: name, CreatedAt: time.Now().UTC(), VersionID: state.VersionID, DeploymentID: state.DeploymentID, Fingerprint: state.Fingerprint, BundleSHA256: state.BundleSHA256, SettingsSHA256: state.SettingsSHA256, ModuleCount: 2, VersionNumber: 3, SourceMapCount: 1, ArtifactSHA256: state.ArtifactSHA256, CombinedSettingsSHA256: state.CombinedSettingsSHA256, Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	root := fmt.Sprintf("worker-history/%x", sha256.Sum256([]byte(account+":"+name)))
	if err := a.Store.Write(root+"/"+id+".json", data); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.WriteJSON(root+"/index.json", map[string]any{"schema": 4, "items": []apps.WorkerHistoryEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	base := "/api/apps/accounts/legacy/workers/fixture/history"
	for _, target := range []string{base, base + "/" + id, base + "/" + id + "/download"} {
		if response := call(s, http.MethodGet, target, "", nil, "", ""); response.Code != http.StatusUnauthorized {
			t.Fatal("snapshot data or ZIP is public", target)
		}
	}
	response := call(s, http.MethodGet, base+"/"+id, "", cookie, csrf, "")
	var detail apps.WorkerHistoryDetail
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &detail) != nil || detail.Version == nil || len(detail.Version.SourceMaps) != 1 {
		t.Fatal("authenticated full snapshot detail failed", response.Code)
	}
	for _, field := range []string{`"versionMetadata"`, `"versionScriptSettings"`, `"containers"`, "fixture-version-secret"} {
		if strings.Contains(response.Body.String(), field) {
			t.Fatal("ordinary JSON exposed private baseline", field)
		}
	}
	response = call(s, http.MethodGet, base+"/"+id+"/download", "", cookie, csrf, "")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/zip" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("explicit snapshot ZIP failed", response.Code)
	}
	reader, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range reader.File {
		if file.Mode().Perm() != 0600 {
			t.Fatal("snapshot ZIP permissions are not private")
		}
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil || bytes.Contains(data, []byte("fixture-version-secret")) {
			t.Fatal("snapshot ZIP exposed a Secret", err)
		}
		files[file.Name] = data
	}
	if len(files) != 7 || !bytes.Equal(files["modules/data.bin"], bundle.Modules[1].Content) || !bytes.Equal(files["sourcemaps/src/worker.mjs.map"], maps[0].Content) || !bytes.Contains(files["modules/src/worker.mjs"], []byte("original")) || !bytes.Contains(files["version-metadata.json"], []byte(`"containers"`)) || !bytes.Contains(files["script-settings.json"], []byte(`"persist":true`)) || !bytes.Contains(files["manifest.json"], []byte(`"sourceMaps"`)) {
		t.Fatal("explicit ZIP lost full version inputs")
	}
	collected, err := backup.Collect(a.Store)
	if err != nil || collected[root+"/index.json"] != nil || collected[root+"/"+id+".json"] != nil {
		t.Fatal("large independent history entered configuration backup", err)
	}
	packed, err := backup.Pack(collected, "test-config48")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("Config48 backup rejected", err)
	}
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	a.Apps = apps.New(a.Store, a.Accounts)
	if detail, err := a.Apps.ReadWorkerHistory("legacy", name, id); err != nil || detail.Entry.SHA256 != entry.SHA256 || a.Config().SchemaVersion != 48 {
		t.Fatal("configuration restore/restart modified independent history", err)
	}
}
