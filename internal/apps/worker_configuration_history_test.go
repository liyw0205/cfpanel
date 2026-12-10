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

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func configurationHistoryFixture(t *testing.T, modules bool) (*Manager, Credential, *Record, workerConfigurationState) {
	t.Helper()
	m, credential, record, fixed := versionHistoryFixture(t)
	account, routing := routingProjectionFixture()
	routing.Name, routing.Dev.Hostname = record.Name, record.Name+".fixture.workers.dev"
	routing.Domains[0].Service, routing.Routes[0].Script = record.Name, record.Name
	routing.Domains[0].Fingerprint = cloudflareapi.WorkerDomainFingerprint(routing.Domains[0].WorkerDomain)
	routing.Dev.Fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%t:%t", account, record.Name, routing.Dev.Enabled, routing.Dev.PreviewsEnabled))))
	worker := fixed.Worker
	worker.Tag, worker.Fingerprint, worker.HasModules = routing.Tag, record.Fingerprint, modules
	snapshot := workerConfigurationState{Worker: worker, Content: fixed.WorkerEditState, Version: &fixed, Routing: routing,
		Crons: cloudflareapi.WorkerCronState{Items: []cloudflareapi.WorkerCron{{Cron: "0 0 * * *", Editable: true}}, Fingerprint: strings.Repeat("7", 64), Editable: true}}
	if !modules {
		bundle := cloudflareapi.SingleWorkerBundle("worker.js", "addEventListener('fetch', event => event.respondWith(new Response('original')))")
		snapshot.Content = cloudflareapi.WorkerEditState{Worker: worker, Bundle: bundle, BundleSHA256: cloudflareapi.WorkerBundleHash(bundle), SettingsSHA256: fixed.SettingsSHA256, Fingerprint: cloudflareapi.WorkerDeletionIdentity(worker)}
		snapshot.Version = nil
	}
	return m, credential, record, snapshot
}

func TestWorkerConfigurationHistoryRoundTripAndRetention(t *testing.T) {
	for _, modules := range []bool{false, true} {
		t.Run(fmt.Sprint(modules), func(t *testing.T) {
			m, credential, record, snapshot := configurationHistoryFixture(t, modules)
			hooks := 0
			m.BeforeWorkerConfiguration = func() error { hooks++; return nil }
			for i := 1; i <= WorkerHistoryLimit+1; i++ {
				entry, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, fmt.Sprintf("%024x", i))
				if err != nil || entry.Purpose != "configuration" {
					t.Fatal("save configuration", entry, err)
				}
			}
			index, err := readWorkerHistoryIndex(m.Store, workerHistoryRoot(record.AccountID, record.Name))
			if err != nil || index.Schema != 5 || len(index.Items) != WorkerHistoryLimit || hooks != WorkerHistoryLimit+1 {
				t.Fatal("schema5 or retention missing", err, index)
			}
			entry := index.Items[0]
			detail, err := m.ReadWorkerHistory("legacy", record.Name, entry.ID)
			if err != nil || detail.Schema != 5 || detail.Configuration == nil || detail.Entry.DomainCount != 1 || detail.Entry.RouteCount != 1 || detail.Entry.CronCount != 1 || detail.Crons != nil || (detail.Version != nil) != modules || (detail.ScriptType == "modules") != modules {
				t.Fatal("combined history lost components", err, detail)
			}
			if detail.Configuration.Routing.SourceFingerprint != snapshot.Routing.Fingerprint || detail.Configuration.Crons.SourceFingerprint != snapshot.Crons.Fingerprint || !detail.Configuration.Crons.Editable {
				t.Fatal("opaque baseline lost")
			}
			public, _ := json.Marshal(detail)
			list, _ := json.Marshal(index)
			for _, value := range []string{"fixture-private-secret", credential.Token, "versionMetadata", "versionScriptSettings", "containers", "package_dependencies"} {
				if bytes.Contains(public, []byte(value)) || bytes.Contains(list, []byte(value)) {
					t.Fatal("private baseline leaked", value)
				}
			}
			if err := m.saveWorkerCronSnapshot(record, credential, snapshot.Content, strings.Repeat("f", 24), []string{}); err != nil {
				t.Fatal("legacy history rejected after configuration", err)
			}
			index, err = readWorkerHistoryIndex(m.Store, workerHistoryRoot(record.AccountID, record.Name))
			if err != nil || index.Schema != 5 {
				t.Fatal("old write downgraded schema5", err)
			}
			if err := m.Store.Remove(RecordPath("legacy", "workers", record.Name)); err != nil {
				t.Fatal(err)
			}
			if err := m.Store.Remove("cloudflare/app-token.json"); err != nil {
				t.Fatal(err)
			}
			if _, err := New(m.Store, m.Accounts).ReadWorkerHistory("legacy", record.Name, entry.ID); err != nil {
				t.Fatal("local history requires Token or managed Worker after restart", err)
			}
			if _, err := m.ReadWorkerHistory("legacy", "other", entry.ID); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("cross-Worker history exposed", err)
			}
		})
	}
}

func TestWorkerConfigurationHistoryKeepsUnknownReadOnly(t *testing.T) {
	m, credential, record, snapshot := configurationHistoryFixture(t, true)
	snapshot.Routing.Domains[0].Editable, snapshot.Routing.Routes[0].Editable = false, false
	snapshot.Crons.Items[0].Editable, snapshot.Crons.Editable = false, false
	entry, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, strings.Repeat("1", 24))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory("legacy", record.Name, entry.ID)
	if err != nil || detail.Configuration.Routing.Domains[0].Editable || detail.Configuration.Routing.Routes[0].Editable || detail.Configuration.Crons.Editable || detail.Configuration.Crons.Items[0].Editable {
		t.Fatal("unknown configuration promoted to editable", err)
	}
}

func TestWorkerConfigurationHistoryRejectsCorruptProjectionAndVersion(t *testing.T) {
	cases := map[string]func(*WorkerHistoryDocument){
		"wrong account":         func(d *WorkerHistoryDocument) { d.Configuration.Routing.AccountID = strings.Repeat("b", 32) },
		"wrong worker":          func(d *WorkerHistoryDocument) { d.Configuration.Routing.Name = "other" },
		"invalid routing":       func(d *WorkerHistoryDocument) { d.Configuration.Routing.Digest = strings.Repeat("0", 64) },
		"invalid cron":          func(d *WorkerHistoryDocument) { d.Configuration.Crons.Items[0].Cron = "invalid" },
		"read-only cron":        func(d *WorkerHistoryDocument) { d.Configuration.Crons.Items[0].Editable = false },
		"missing configuration": func(d *WorkerHistoryDocument) { d.Configuration = nil },
		"missing version":       func(d *WorkerHistoryDocument) { d.Version = nil },
		"source map":            func(d *WorkerHistoryDocument) { d.Version.SourceMaps[0].Content = []byte("corrupt") },
		"settings":              func(d *WorkerHistoryDocument) { d.Settings = json.RawMessage(`{"bindings":[]}`) },
		"wrong schema":          func(d *WorkerHistoryDocument) { d.Schema = 4 },
	}
	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			m, credential, record, snapshot := configurationHistoryFixture(t, true)
			id := strings.Repeat("1", 24)
			if _, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, id); err != nil {
				t.Fatal(err)
			}
			root := workerHistoryRoot(record.AccountID, record.Name)
			raw, err := m.Store.Read(root+"/"+id+".json", maxWorkerSnapshotSize)
			if err != nil {
				t.Fatal(err)
			}
			var payload workerHistoryPayload
			if json.Unmarshal(raw, &payload) != nil {
				t.Fatal("decode fixture")
			}
			corrupt(&payload.WorkerHistoryDocument)
			raw, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			index, err := readWorkerHistoryIndex(m.Store, root)
			if err != nil {
				t.Fatal(err)
			}
			index.Items[0].Size, index.Items[0].SHA256 = len(raw), fmt.Sprintf("%x", sha256.Sum256(raw))
			if err := m.Store.Write(root+"/"+id+".json", raw); err != nil {
				t.Fatal(err)
			}
			if err := m.Store.WriteJSON(root+"/index.json", index); err != nil {
				t.Fatal(err)
			}
			if _, err := m.ReadWorkerHistory("legacy", record.Name, id); !errors.Is(err, ErrWorkerHistory) {
				t.Fatal("corrupt configuration accepted", err)
			}
		})
	}
}

func TestWorkerConfigurationHistoryWriteGuards(t *testing.T) {
	for _, mode := range []string{"hook", "token", "revision", "wrong tag", "future index"} {
		t.Run(mode, func(t *testing.T) {
			m, credential, record, snapshot := configurationHistoryFixture(t, true)
			root := workerHistoryRoot(record.AccountID, record.Name)
			switch mode {
			case "hook":
				m.BeforeWorkerConfiguration = func() error { return ErrWorkerHistory }
			case "token":
				current := credential
				current.Token = "replacement-fixture-token"
				if err := m.Store.WriteJSON("cloudflare/app-token.json", current); err != nil {
					t.Fatal(err)
				}
			case "revision":
				current := *record
				current.Revision++
				if err := m.Store.WriteJSON(RecordPath("legacy", "workers", record.Name), current); err != nil {
					t.Fatal(err)
				}
			case "wrong tag":
				snapshot.Worker.Tag = strings.Repeat("e", 32)
			case "future index":
				if err := m.Store.WriteJSON(root+"/index.json", workerHistoryIndex{Schema: 6, Items: []WorkerHistoryEntry{}}); err != nil {
					t.Fatal(err)
				}
			}
			id := strings.Repeat("1", 24)
			if _, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, id); err == nil {
				t.Fatal("unsafe snapshot write accepted")
			}
			if _, err := m.Store.Stat(root + "/" + id + ".json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("guard failed after payload write", err)
			}
		})
	}
}
