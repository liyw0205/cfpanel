package apps

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

func versionHistoryFixture(t *testing.T) (*Manager, Credential, *Record, cloudflareapi.WorkerVersionEditState) {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	registry, err := cloudflared.NewAccountRegistry(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("a", 32)
	if err := registry.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	credential := Credential{Schema: 1, AccountID: account, Token: "fixture-version-history-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := s.WriteJSON("cloudflare/app-token.json", credential); err != nil {
		t.Fatal(err)
	}
	record := &Record{Schema: 1, ProfileID: "legacy", AccountID: account, Name: "fixture", Provider: "workers", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.WriteJSON(RecordPath("legacy", "workers", "fixture"), record); err != nil {
		t.Fatal(err)
	}
	bundle := cloudflareapi.SingleWorkerBundle("src/worker.mjs", "export default {fetch(){return new Response('original')}}")
	bundle.Modules = append(bundle.Modules, cloudflareapi.WorkerModule{Name: "data.bin", Type: "data", Content: []byte{0, 255, 128}})
	maps := []cloudflareapi.WorkerModule{{Name: "src/worker.mjs.map", Type: "sourcemap", Content: []byte(`{"version":3,"sources":["worker.ts"],"mappings":""}`)}}
	content := cloudflareapi.WorkerVersionContent{
		ID: "11111111-1111-4111-8111-111111111111", Number: 3, CreatedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Bundle: bundle, SourceMaps: maps,
		BundleSHA256:   cloudflareapi.WorkerBundleHash(bundle),
		ArtifactSHA256: cloudflareapi.WorkerBundleHash(cloudflareapi.WorkerBundle{MainModule: bundle.MainModule, Modules: append(append([]cloudflareapi.WorkerModule{}, bundle.Modules...), maps...)}),
		Metadata:       json.RawMessage(`{"id":"11111111-1111-4111-8111-111111111111","number":3,"created_on":"2026-12-01T12:00:00Z","main_module":"src/worker.mjs","compatibility_date":"2026-11-01","bindings":[{"name":"MODE","type":"plain_text","text":"original"},{"name":"AUTH","type":"secret_text","text":"fixture-private-secret"}],"containers":[{"class_name":"Runner","image":"fixture/image:1"}],"package_dependencies":[{"name":"fixture","version":"1.0.0"}]}`),
	}
	state, err := cloudflareapi.WorkerVersionSnapshotState("fixture", "33333333-3333-4333-8333-333333333333", content, json.RawMessage(`{"logpush":true,"tags":["keep"],"tail_consumers":[],"observability":{"enabled":true,"logs":{"persist":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return New(s, registry), credential, record, state
}

func TestWorkerVersionHistoryRoundTripRetentionAndIsolation(t *testing.T) {
	m, credential, record, state := versionHistoryFixture(t)
	hooks := 0
	m.BeforeVersionSnapshot = func() error { hooks++; return nil }
	for i := 1; i <= WorkerHistoryLimit+2; i++ {
		if err := m.saveWorkerVersionSnapshot(record, credential, state, fmt.Sprintf("%024x", i)); err != nil {
			t.Fatal(err)
		}
	}
	items, err := m.WorkerHistory("legacy", "fixture")
	if err != nil || len(items) != WorkerHistoryLimit || hooks != WorkerHistoryLimit+2 {
		t.Fatal("snapshot retention or write-before hook failed", err, hooks)
	}
	entry := items[0]
	detail, err := m.ReadWorkerHistory("legacy", "fixture", entry.ID)
	if err != nil || detail.Schema != 4 || entry.Purpose != "version" || entry.VersionNumber != 3 || entry.SourceMapCount != 1 || entry.ArtifactSHA256 != state.ArtifactSHA256 || entry.CombinedSettingsSHA256 != state.CombinedSettingsSHA256 || !bytes.Equal(detail.Version.SourceMaps[0].Content, state.SourceMaps[0].Content) || !bytes.Equal(detail.Bundle.Modules[1].Content, state.Bundle.Modules[1].Content) {
		t.Fatal("complete fixed version did not survive storage", err)
	}
	if !bytes.Contains(detail.VersionMetadata, []byte(`"containers"`)) || !bytes.Contains(detail.VersionScriptSettings, []byte(`"persist":true`)) || !workerHistorySettingsEqual(detail.Settings, state.Worker.Settings) {
		t.Fatal("complete private baseline lost")
	}
	raw, err := m.Store.Read(workerHistoryRoot(record.AccountID, record.Name)+"/"+entry.ID+".json", maxWorkerSnapshotSize)
	if err != nil || bytes.Contains(raw, []byte("fixture-private-secret")) || !bytes.Contains(raw, []byte(`"versionMetadata"`)) || !bytes.Contains(raw, []byte(`"versionScriptSettings"`)) {
		t.Fatal("private payload was not durably stored and redacted", err)
	}
	public, _ := json.Marshal(detail)
	list, _ := json.Marshal(items)
	for _, field := range []string{`"versionMetadata"`, `"versionScriptSettings"`, `"containers"`, `"package_dependencies"`, "fixture-private-secret"} {
		if bytes.Contains(public, []byte(field)) || bytes.Contains(list, []byte(field)) {
			t.Fatal("private baseline exposed in ordinary history JSON", field)
		}
	}
	if bytes.Contains(list, []byte("export default")) || bytes.Contains(list, []byte("original")) {
		t.Fatal("list exposed source or configuration")
	}
	files, err := os.ReadDir(m.Store.Path(workerHistoryRoot(record.AccountID, record.Name)))
	if err != nil || len(files) != WorkerHistoryLimit+1 {
		t.Fatal("old payloads not pruned", err)
	}
	if err := m.Store.Remove(RecordPath("legacy", "workers", "fixture")); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.Remove("cloudflare/app-token.json"); err != nil {
		t.Fatal(err)
	}
	m = New(m.Store, m.Accounts)
	if _, err := m.ReadWorkerHistory("legacy", "fixture", entry.ID); err != nil {
		t.Fatal("local history requires Token or managed Worker after restart", err)
	}
	if _, err := m.ReadWorkerHistory("legacy", "other", entry.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cross-Worker history exposed", err)
	}
	if err := m.Store.WriteJSON("cloudflare/accounts/registry.json", map[string]any{"schema": 1, "legacyAccountId": strings.Repeat("b", 32), "profiles": []any{}}); err != nil {
		t.Fatal(err)
	}
	registry, err := cloudflared.NewAccountRegistry(m.Store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(m.Store, registry).ReadWorkerHistory("legacy", "fixture", entry.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cross-account history exposed", err)
	}
}

func TestWorkerVersionHistoryRejectsInconsistentPublicStateBeforeWrite(t *testing.T) {
	cases := map[string]func(*cloudflareapi.WorkerVersionEditState){
		"fingerprint":     func(v *cloudflareapi.WorkerVersionEditState) { v.Fingerprint = strings.Repeat("0", 64) },
		"public name":     func(v *cloudflareapi.WorkerVersionEditState) { v.Worker.Name = "other" },
		"public source":   func(v *cloudflareapi.WorkerVersionEditState) { v.Source = "export default {}" },
		"public settings": func(v *cloudflareapi.WorkerVersionEditState) { v.Worker.Settings = json.RawMessage(`{"bindings":[]}`) },
		"trailing settings JSON": func(v *cloudflareapi.WorkerVersionEditState) {
			v.Worker.Settings = append(bytes.Clone(v.Worker.Settings), []byte(`{}`)...)
		},
		"public bundle": func(v *cloudflareapi.WorkerVersionEditState) {
			v.Bundle.Modules = append([]cloudflareapi.WorkerModule{}, v.Bundle.Modules...)
			v.Bundle.Modules[0].Content = []byte("export default {}")
		},
		"public source map": func(v *cloudflareapi.WorkerVersionEditState) {
			v.SourceMaps = append([]cloudflareapi.WorkerModule{}, v.SourceMaps...)
			v.SourceMaps[0].Content = []byte(`{"version":3}`)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			m, credential, record, state := versionHistoryFixture(t)
			change(&state)
			if err := m.saveWorkerVersionSnapshot(record, credential, state, strings.Repeat("1", 24)); !errors.Is(err, ErrWorkerHistory) {
				t.Fatal("inconsistent public/private state accepted", err)
			}
			if _, err := m.Store.Stat("worker-history"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid state persisted before validation", err)
			}
		})
	}
}

func TestWorkerVersionHistoryMixedFormatsAndHookFailure(t *testing.T) {
	m, credential, record, state := versionHistoryFixture(t)
	id := fmt.Sprintf("%024x", 1)
	hookErr := errors.New("fixture schema failure")
	m.BeforeVersionSnapshot = func() error { return hookErr }
	if err := m.saveWorkerVersionSnapshot(record, credential, state, id); !errors.Is(err, hookErr) {
		t.Fatal("failed schema hook did not block snapshot", err)
	}
	if _, err := m.Store.Stat("worker-history"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("snapshot saved before schema hook", err)
	}
	m.BeforeVersionSnapshot = nil
	if err := m.saveWorkerVersionSnapshot(record, credential, state, id); err != nil {
		t.Fatal(err)
	}
	if err := m.saveWorkerSnapshot(record, credential, state.WorkerEditState, fmt.Sprintf("%024x", 2)); err != nil {
		t.Fatal(err)
	}
	preview := &cloudflareapi.WorkerDeletePreview{Name: "fixture", IdentityFingerprint: state.Fingerprint}
	if err := m.saveWorkerSnapshot(record, credential, state.WorkerEditState, fmt.Sprintf("%024x", 3), preview); err != nil {
		t.Fatal(err)
	}
	if err := m.saveWorkerCronSnapshot(record, credential, state.WorkerEditState, fmt.Sprintf("%024x", 4), []string{}); err != nil {
		t.Fatal(err)
	}
	index, err := readWorkerHistoryIndex(m.Store, workerHistoryRoot(record.AccountID, record.Name))
	if err != nil || index.Schema != 4 || len(index.Items) != 4 {
		t.Fatal("legacy save downgraded schema4 manifest", err)
	}
	for i, schema := range []int{3, 2, 1, 4} {
		if detail, err := m.ReadWorkerHistory("legacy", "fixture", index.Items[i].ID); err != nil || detail.Schema != schema {
			t.Fatal("mixed history format no longer readable", schema, err)
		}
	}
}

func TestWorkerVersionHistoryRejectsSemanticCorruptionWithValidOuterChecksum(t *testing.T) {
	cases := map[string]func(*workerHistoryPayload, *WorkerHistoryEntry){
		"map content": func(p *workerHistoryPayload, _ *WorkerHistoryEntry) {
			p.Version.SourceMaps[0].Content = []byte(`{"version":3}`)
		},
		"map count":      func(_ *workerHistoryPayload, e *WorkerHistoryEntry) { e.SourceMapCount++ },
		"version number": func(p *workerHistoryPayload, _ *WorkerHistoryEntry) { p.Version.Number++ },
		"view settings":  func(p *workerHistoryPayload, _ *WorkerHistoryEntry) { p.Settings = json.RawMessage(`{"bindings":[]}`) },
		"independent settings": func(p *workerHistoryPayload, _ *WorkerHistoryEntry) {
			p.VersionScriptSettings = json.RawMessage(`{"logpush":false}`)
		},
		"independent credential": func(p *workerHistoryPayload, _ *WorkerHistoryEntry) {
			p.VersionScriptSettings = json.RawMessage(`{"observability":{"secret_token":"fixture-unsafe"}}`)
		},
		"extended configuration digest": func(_ *workerHistoryPayload, e *WorkerHistoryEntry) {
			e.CombinedSettingsSHA256 = strings.Repeat("0", 64)
		},
		"version purpose in old schema": func(p *workerHistoryPayload, _ *WorkerHistoryEntry) { p.Schema = 3 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			m, credential, record, state := versionHistoryFixture(t)
			id, root := strings.Repeat("1", 24), workerHistoryRoot(record.AccountID, record.Name)
			if err := m.saveWorkerVersionSnapshot(record, credential, state, id); err != nil {
				t.Fatal(err)
			}
			index, err := readWorkerHistoryIndex(m.Store, root)
			if err != nil {
				t.Fatal(err)
			}
			data, err := m.Store.Read(root+"/"+id+".json", maxWorkerSnapshotSize)
			var payload workerHistoryPayload
			if err != nil || json.Unmarshal(data, &payload) != nil {
				t.Fatal("fixture payload missing", err)
			}
			change(&payload, &index.Items[0])
			data, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			index.Items[0].Size, index.Items[0].SHA256 = len(data), fmt.Sprintf("%x", sha256.Sum256(data))
			if err := m.Store.Write(root+"/"+id+".json", data); err != nil {
				t.Fatal(err)
			}
			if err := m.Store.WriteJSON(root+"/index.json", index); err != nil {
				t.Fatal(err)
			}
			if _, err := m.ReadWorkerHistory("legacy", "fixture", id); !errors.Is(err, ErrWorkerHistory) {
				t.Fatal("semantic corruption accepted with valid outer checksum", err)
			}
		})
	}
}
