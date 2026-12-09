package apps

import (
	"bytes"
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

func TestWorkerHistoryRetentionIntegrityAndAccountIsolation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	registry, err := cloudflared.NewAccountRegistry(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	accountID := strings.Repeat("a", 32)
	if err := registry.SetIdentity("legacy", accountID); err != nil {
		t.Fatal(err)
	}
	m := New(s, registry)
	credential := Credential{Schema: 1, AccountID: accountID, Token: "fixture-history-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := s.WriteJSON("cloudflare/app-token.json", credential); err != nil {
		t.Fatal(err)
	}
	record := &Record{Schema: 1, ProfileID: "legacy", AccountID: accountID, Name: "fixture", Provider: "workers", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.WriteJSON(RecordPath("legacy", "workers", "fixture"), record); err != nil {
		t.Fatal(err)
	}
	bundle := cloudflareapi.SingleWorkerBundle("src/index.mjs", "export default {}")
	bundle.Modules = append(bundle.Modules, cloudflareapi.WorkerModule{Name: "data.bin", Type: "data", Content: []byte{0, 255, 128}})
	state := cloudflareapi.WorkerEditState{Worker: cloudflareapi.Worker{HasAssets: true, Settings: json.RawMessage(`{"bindings":[{"name":"TOKEN","type":"secret_text","text":"private-secret","unexpected":"private-secret"},{"name":"KEY","type":"secret_key","key_base64":"private-key"},{"name":"MODE","type":"plain_text","text":"original"},{"name":"OBJECT","type":"json","json":{"nested":true}}],"compatibility_date":"2026-01-01","unknown_setting":{"value":42}}`)}, Bundle: bundle, BundleSHA256: cloudflareapi.WorkerBundleHash(bundle), VersionID: "v1", DeploymentID: "d1", Fingerprint: strings.Repeat("2", 64), SettingsSHA256: strings.Repeat("3", 64)}
	for i := 1; i <= WorkerHistoryLimit+2; i++ {
		if err := m.saveWorkerSnapshot(record, credential, state, fmt.Sprintf("%024x", i)); err != nil {
			t.Fatal(err)
		}
	}
	items, err := m.WorkerHistory("legacy", "fixture")
	if err != nil || len(items) != WorkerHistoryLimit || items[0].ID != fmt.Sprintf("%024x", WorkerHistoryLimit+2) {
		t.Fatalf("retention: %d %v", len(items), err)
	}
	files, err := os.ReadDir(s.Path(workerHistoryRoot(accountID, "fixture")))
	if err != nil || len(files) != WorkerHistoryLimit+1 {
		t.Fatalf("unpruned payloads: %d %v", len(files), err)
	}
	if _, err := m.ReadWorkerHistory("legacy", "fixture", fmt.Sprintf("%024x", 1)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pruned history is accessible", err)
	}
	detail, err := m.ReadWorkerHistory("legacy", "fixture", items[0].ID)
	if err != nil || !bytes.Equal(detail.Bundle.Modules[1].Content, bundle.Modules[1].Content) || strings.Contains(string(detail.Settings), "private-") || !strings.Contains(string(detail.Settings), "unknown_setting") || !strings.Contains(string(detail.Settings), "nested") {
		t.Fatalf("incomplete or unsafe snapshot: %v", err)
	}
	encoded, _ := json.Marshal(items)
	if bytes.Contains(encoded, []byte("original")) || bytes.Contains(encoded, []byte("export default")) {
		t.Fatal("history list leaked contents")
	}
	root := workerHistoryRoot(accountID, "fixture")
	for _, file := range []string{root, root + "/index.json", root + "/" + items[0].ID + ".json"} {
		info, err := s.Stat(file)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("snapshot is not private: %v", err)
		}
	}
	// History survives unmanagement and process restart without requiring a Token.
	if err := s.Remove(RecordPath("legacy", "workers", "fixture")); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("cloudflare/app-token.json"); err != nil {
		t.Fatal(err)
	}
	m = New(s, registry)
	if _, err := m.ReadWorkerHistory("legacy", "fixture", items[0].ID); err != nil {
		t.Fatal(err)
	}
	archive, err := m.WorkerHistoryArchive("legacy")
	if err != nil || len(archive) != 1 || archive[0].Name != "fixture" || archive[0].Count != WorkerHistoryLimit {
		t.Fatal("history archive requires remote resource or token", archive, err)
	}
	if _, err := m.ReadWorkerHistory("legacy", "other", items[0].ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cross-worker snapshot exposed", err)
	}
	if _, err := m.ReadWorkerHistory("legacy", "fixture", "../index"); !errors.Is(err, ErrInput) {
		t.Fatal("invalid history ID accepted", err)
	}
	if err := s.WriteJSON("cloudflare/accounts/registry.json", map[string]any{"schema": 1, "legacyAccountId": strings.Repeat("b", 32), "profiles": []any{}}); err != nil {
		t.Fatal(err)
	}
	otherRegistry, err := cloudflared.NewAccountRegistry(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(s, otherRegistry).ReadWorkerHistory("legacy", "fixture", items[0].ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("restored profile exposed another account's history", err)
	}
	if archive, err := New(s, otherRegistry).WorkerHistoryArchive("legacy"); err != nil || len(archive) != 0 {
		t.Fatal("archive exposed another account's history", archive, err)
	}
	if err := s.Write(root+"/"+items[0].ID+".json", []byte("corrupt")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadWorkerHistory("legacy", "fixture", items[0].ID); !errors.Is(err, ErrWorkerHistory) {
		t.Fatal("corrupt payload accepted", err)
	}
}

func TestWorkerCronHistoryPurposeAndLegacyValidation(t *testing.T) {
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
	m := New(s, registry)
	credential := Credential{Schema: 1, AccountID: account, Token: "fixture-cron-history", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := s.WriteJSON("cloudflare/app-token.json", credential); err != nil {
		t.Fatal(err)
	}
	record := &Record{Schema: 1, ProfileID: "legacy", AccountID: account, Name: "fixture", Provider: "workers", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("1", 64), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.WriteJSON(RecordPath("legacy", "workers", "fixture"), record); err != nil {
		t.Fatal(err)
	}
	bundle := cloudflareapi.SingleWorkerBundle("worker.js", "addEventListener('scheduled', event => event.waitUntil(Promise.resolve()));")
	state := cloudflareapi.WorkerEditState{Worker: cloudflareapi.Worker{Settings: json.RawMessage(`{"bindings":[]}`)}, Bundle: bundle, BundleSHA256: cloudflareapi.WorkerBundleHash(bundle), Fingerprint: strings.Repeat("2", 64), SettingsSHA256: strings.Repeat("3", 64)}
	for i, modules := range []bool{false, true} {
		state.Worker.HasModules = modules
		id := fmt.Sprintf("%024x", i+1)
		if err := m.saveWorkerCronSnapshot(record, credential, state, id, []string{}); err != nil {
			t.Fatal(err)
		}
		detail, err := m.ReadWorkerHistory("legacy", "fixture", id)
		wantType := "service_worker"
		if modules {
			wantType = "modules"
		}
		if err != nil || detail.Entry.Purpose != "cron" || !detail.Entry.HasCronSnapshot || detail.Schema != 3 || detail.ScriptType != wantType || detail.Crons == nil || *detail.Crons == nil || len(*detail.Crons) != 0 || detail.Entry.VersionID != "" || detail.Entry.DeploymentID != "" || detail.Deletion != nil {
			t.Fatal("classic Cron snapshot is not independent and complete", detail, err)
		}
	}
	root := workerHistoryRoot(account, "fixture")
	index, err := readWorkerHistoryIndex(s, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*workerHistoryIndex){
		func(v *workerHistoryIndex) { v.Schema = 2 },
		func(v *workerHistoryIndex) { v.Items[0].Purpose = "" },
		func(v *workerHistoryIndex) { v.Items[0].HasCronSnapshot = false },
		func(v *workerHistoryIndex) { v.Items[0].VersionID = "fake-version" },
	} {
		copyIndex := index
		copyIndex.Items = append([]WorkerHistoryEntry{}, index.Items...)
		change(&copyIndex)
		if err := s.WriteJSON(root+"/index.json", copyIndex); err != nil {
			t.Fatal(err)
		}
		if _, err := readWorkerHistoryIndex(s, root); !errors.Is(err, ErrWorkerHistory) {
			t.Fatal("Cron relaxed legacy history guards", err)
		}
	}
	if err := s.WriteJSON(root+"/index.json", index); err != nil {
		t.Fatal(err)
	}
	if err := m.saveWorkerCronSnapshot(record, credential, state, fmt.Sprintf("%024x", 3), nil); !errors.Is(err, ErrWorkerHistory) {
		t.Fatal("nil cron snapshot accepted", err)
	}
	state.VersionID, state.DeploymentID = "version-1", "deployment-1"
	if err := m.saveWorkerSnapshot(record, credential, state, fmt.Sprintf("%024x", 4)); err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory("legacy", "fixture", fmt.Sprintf("%024x", 4))
	if err != nil || detail.Entry.Purpose != "" || detail.Schema != 1 || detail.Crons != nil {
		t.Fatal("legacy history no longer readable", detail, err)
	}
}
