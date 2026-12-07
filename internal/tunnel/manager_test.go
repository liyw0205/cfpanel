package tunnel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const testID = "11111111-2222-4333-8444-555555555555"

type fixture struct {
	manager           *Manager
	tasks             *tasks.Manager
	store             *store.Store
	mu                sync.Mutex
	created           bool
	connections       int
	dnsFail           bool
	listFail          bool
	dnsCalls          int
	invalidCredential bool
	creates           int
	deletes           int
	draining          bool
	listReads         int
}

func TestAdoptionRechecksRemoteExistence(t *testing.T) {
	f := newFixture(t)
	f.created = true
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.created = false
	task := workTask(t, f, "tunnel.credentials", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportCredentials(ctx, run, testID, 1, credentialFixture(), true, "http://localhost:80", "auto")
	})
	if task.State != "failed" {
		t.Fatalf("adopted missing remote: %+v", task)
	}
	if _, err := f.store.Read(filepath.Join("tunnels", testID, "state.json"), 64<<10); !os.IsNotExist(err) {
		t.Fatalf("unexpected local state: %v", err)
	}
}

func TestDuplicateRemoteUUIDStaysConflictedAcrossThreeAccounts(t *testing.T) {
	f := newFixture(t)
	registry, err := cloudflared.NewAccountRegistry(f.store, f.manager.binary)
	if err != nil {
		t.Fatal(err)
	}
	profiles := []string{cloudflared.LegacyAccountID}
	for _, name := range []string{"Second", "Third"} {
		profile, err := registry.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, profile.ID)
	}
	identities := []string{strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)}
	for i, id := range profiles {
		if i > 0 {
			if err := registry.SetIdentity(id, identities[i]); err != nil {
				t.Fatal(err)
			}
		}
		root := "cloudflare"
		if i > 0 {
			root += "/accounts/" + id
		}
		if err := f.store.WriteJSON(filepath.Join(root, "remote.json"), cloudflared.RemoteSnapshot{Items: []cloudflared.RemoteTunnel{{ID: testID, Name: "same-uuid", RemoteState: "connected"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := registry.Reload(); err != nil {
		t.Fatal(err)
	}
	f.manager.SetAccountRegistry(registry)
	if items := f.manager.List(); len(items) != 0 {
		t.Fatalf("a third account resurrected a conflicted tunnel UUID: %+v", items)
	}
}

func TestAccountCredentialIdentityAndPersistentBinding(t *testing.T) {
	f := newFixture(t)
	registry, err := cloudflared.NewAccountRegistry(f.store, f.manager.binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := registry.Create("Bound account")
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.SetIdentity(profile.ID, strings.Repeat("d", 32)); err != nil {
		t.Fatal(err)
	}
	f.manager.SetAccountRegistry(registry)
	matchingCredentials, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("d", 32), TunnelID: testID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if !f.manager.credentialsMatchAccount(profile.ID, testID, matchingCredentials) {
		t.Fatal("matching account credentials were rejected")
	}
	wrongAccountCredentials := func() []byte {
		b, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("b", 32), TunnelID: testID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
		return b
	}()
	if f.manager.credentialsMatchAccount(profile.ID, testID, wrongAccountCredentials) {
		t.Fatal("credentials from another account were accepted")
	}
	state := State{ID: testID, AccountID: profile.ID, Name: "fixture", Revision: 1, Ownership: "remote_only"}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	if bound, err := f.manager.HasPersistentAccountBinding(profile.ID); err != nil || !bound {
		t.Fatalf("persisted account binding was missed: bound=%v err=%v", bound, err)
	}
	if bound, err := f.manager.HasPersistentAccountBinding("another-profile"); err != nil || bound {
		t.Fatalf("unrelated profile was bound: bound=%v err=%v", bound, err)
	}
}

func TestDNSBindingPersistsWithLegacyRouteProjection(t *testing.T) {
	f := newFixture(t)
	state := State{ID: testID, AccountID: cloudflared.LegacyAccountID, Name: "fixture", Revision: 1, Ownership: "remote_only", RuntimeMode: "none", DNSRoutes: []string{"old.example.com"}}
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	binding := DNSBinding{
		AccountID: cloudflared.LegacyAccountID, ZoneID: strings.Repeat("b", 32), RecordID: strings.Repeat("c", 32),
		Name: "new.example.com", Type: "CNAME", Target: testID + ".cfargotunnel.com",
		Source: "discovered", VerificationState: "verified", CheckedAt: time.Now().UTC(),
	}
	if err := f.manager.saveDNSBinding(state, binding); err != nil {
		t.Fatal(err)
	}
	saved, err := readState(f.store, testID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 2 || len(saved.DNSBindings) != 1 || saved.DNSBindings[0] != binding || !slicesContainsFold(saved.DNSRoutes, binding.Name) || !slicesContainsFold(saved.DNSRoutes, "old.example.com") {
		t.Fatalf("structured binding or compatibility projection was lost: %+v", saved)
	}
}

func TestNormalizeBackupValidatesAndPreservesDNSBindings(t *testing.T) {
	f := newFixture(t)
	state := State{
		ID: testID, AccountID: cloudflared.LegacyAccountID, Name: "fixture", OriginURL: "http://localhost:80",
		Protocol: "http2", Revision: 1, Ownership: "managed", RuntimeMode: "process",
		DNSRoutes: []string{"old.example.com"}, DNSBindings: []DNSBinding{{
			AccountID: cloudflared.LegacyAccountID, ZoneID: strings.Repeat("b", 32), RecordID: strings.Repeat("c", 32),
			Name: "new.example.com", Type: "CNAME", Target: testID + ".cfargotunnel.com", Source: "panel",
			VerificationState: "verified", CheckedAt: time.Now().UTC(),
		}},
	}
	data, _ := json.Marshal(state)
	archive := map[string][]byte{"tunnels/" + testID + "/state.json": data}
	if _, err := f.manager.NormalizeBackup(archive, "process"); err != nil {
		t.Fatalf("valid DNS binding was rejected from backup: %v", err)
	}
	state.DNSBindings[0].Target = "other-tunnel.cfargotunnel.com"
	data, _ = json.Marshal(state)
	archive["tunnels/"+testID+"/state.json"] = data
	if _, err := f.manager.NormalizeBackup(archive, "process"); err == nil {
		t.Fatal("backup accepted a DNS binding to a different tunnel")
	}
}

func TestNormalizeBackupPreservesDNSBindingsForRemoteOnlyTunnel(t *testing.T) {
	f := newFixture(t)
	state := State{
		ID: testID, AccountID: cloudflared.LegacyAccountID, Name: "remote-fixture", Revision: 2,
		Ownership: "remote_only", RuntimeMode: "none", DNSRoutes: []string{"old.example.com"},
		DNSBindings: []DNSBinding{{
			AccountID: cloudflared.LegacyAccountID, ZoneID: strings.Repeat("b", 32), RecordID: strings.Repeat("c", 32),
			Name: "old.example.com", Type: "CNAME", Target: testID + ".cfargotunnel.com", Source: "discovered",
			VerificationState: "verified", CheckedAt: time.Now().UTC(),
		}},
	}
	data, _ := json.Marshal(state)
	archive := map[string][]byte{"tunnels/" + testID + "/state.json": data}
	normalized, err := f.manager.NormalizeBackup(archive, "process")
	if err != nil {
		t.Fatalf("remote-only tunnel DNS metadata was rejected: %v", err)
	}
	var restored State
	if json.Unmarshal(normalized["tunnels/"+testID+"/state.json"], &restored) != nil || restored.Ownership != "remote_only" || len(restored.DNSBindings) != 1 || normalized["tunnels/"+testID+"/config.yml"] != nil {
		t.Fatalf("remote-only DNS state was not safely normalized: %+v", restored)
	}
}

func TestNormalizeBackupAddsEmptyRegistryForLegacyArchive(t *testing.T) {
	f := newFixture(t)
	normalized, err := f.manager.NormalizeBackup(map[string][]byte{"config.json": []byte(`{}`)}, "process")
	if err != nil {
		t.Fatal(err)
	}
	profiles, legacyID, err := cloudflared.ParseAccountRegistry(normalized["cloudflare/accounts/registry.json"])
	if err != nil || len(profiles) != 0 || legacyID != "" {
		t.Fatalf("legacy archive did not normalize to an empty account registry: profiles=%+v legacy=%q err=%v", profiles, legacyID, err)
	}
}

func credentialFixture() []byte {
	b, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: testID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	return b
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tm, err := tasks.Open(s)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := cloudflared.New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write("bin/cloudflared", []byte("#!"+sh+"\nexec sleep 60\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.Path("bin/cloudflared"), 0700); err != nil {
		t.Fatal(err)
	}
	binary.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.11.2", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	account, err := cloudflared.NewAccount(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	certJSON, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "fixture-secret"})
	if err := s.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: certJSON})); err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: s, tasks: tm}
	account.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case slices.Contains(args, "create"):
			f.created = true
			f.creates++
			index := slices.Index(args, "--credentials-file")
			if index < 0 || index+2 >= len(args) || args[len(args)-1] != "fixture" {
				t.Error("create flags are not before NAME")
				return nil, cloudflared.ErrCommand
			}
			b := credentialFixture()
			if f.invalidCredential {
				b = []byte(`{"TunnelID":"` + testID + `","TunnelSecret":"bad"}`)
			}
			return nil, os.WriteFile(args[index+1], b, 0600)
		case slices.Contains(args, "list"):
			f.listReads++
			if f.created && f.listFail {
				return nil, cloudflared.ErrCommand
			}
			if f.draining && f.connections > 0 {
				f.connections--
			}
			if !f.created {
				return []byte("[]"), nil
			}
			connections := make([]map[string]bool, f.connections)
			for i := range connections {
				connections[i] = map[string]bool{"is_pending_reconnect": false}
			}
			b, _ := json.Marshal([]map[string]any{{"id": testID, "name": "fixture", "created_at": "2026-11-23T13:10:20Z", "connections": connections}})
			return b, nil
		case slices.Contains(args, "dns"):
			f.dnsCalls++
			if f.dnsFail {
				return nil, cloudflared.ErrCommand
			}
			return nil, nil
		case slices.Contains(args, "delete"):
			f.deletes++
			f.created = false
			return nil, nil
		}
		return nil, cloudflared.ErrCommand
	}
	f.manager, err = New(s, account, binary, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tm.Close(); _ = f.manager.Close(); _ = s.Close() })
	return f
}

func workTask(t *testing.T, f *fixture, kind string, work tasks.Work) tasks.Task {
	t.Helper()
	task, err := f.tasks.Start(kind, testID, "", nil, work)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := f.tasks.Get(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains([]string{"succeeded", "failed", "partial", "cancelled"}, current.State) {
			return current
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("task did not finish")
	return tasks.Task{}
}

func createFixture(t *testing.T, f *fixture, input Input) tasks.Task {
	return workTask(t, f, "tunnel.create", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Create(ctx, run, input)
	})
}

func defaultInput() Input {
	return Input{Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "auto"}
}

func requireSuccess(t *testing.T, task tasks.Task) {
	t.Helper()
	if task.State != "succeeded" {
		t.Fatalf("task failed: %+v", task)
	}
}

func TestCreateDefaultAndPartialFailures(t *testing.T) {
	for _, mode := range []string{"success", "local-failure", "dns-failure", "invalid-credential"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			input := defaultInput()
			switch mode {
			case "local-failure":
				if _, err := f.store.Mkdir(filepath.Join("tunnels", testID, "config.yml")); err != nil {
					t.Fatal(err)
				}
			case "dns-failure":
				f.dnsFail = true
				input.Domain = "fixture.example.com"
			case "invalid-credential":
				f.invalidCredential = true
			}
			task := createFixture(t, f, input)
			if mode == "success" {
				requireSuccess(t, task)
				item, err := f.manager.Get(testID)
				if err != nil || item.ConfigState != "valid" || !item.CredentialsPresent || item.RuntimeState != "stopped" || item.AutoStart {
					t.Fatalf("bad default state: %+v %v", item, err)
				}
				entries, err := os.ReadDir(f.store.Path("tmp"))
				if err != nil || len(entries) != 0 {
					t.Fatalf("staging retained: %v", err)
				}
			} else {
				if task.State != "partial" || task.Result["id"] != testID {
					t.Fatalf("lost partial result: %+v", task)
				}
				stage := filepath.Join("tmp", "tunnel-create-"+task.ID, ".cloudflared", "credentials.json")
				if _, err := f.store.Read(stage, 64<<10); err != nil {
					t.Fatalf("recovery credentials discarded: %v", err)
				}
			}
			if f.creates != 1 {
				t.Fatal("create was replayed")
			}
		})
	}
}

func TestProcessActionsDoNotChangeAutostartAndRestartRequired(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	requireSuccess(t, workTask(t, f, "tunnel.start", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Start(ctx, r, testID, 1)
	}))
	requireSuccess(t, workTask(t, f, "tunnel.autostart", func(_ context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.SetAutoStart(r, testID, 1, true)
	}))
	requireSuccess(t, workTask(t, f, "tunnel.stop", func(_ context.Context, r *tasks.Run) (map[string]any, error) { return f.manager.Stop(r, testID, 2) }))
	item, _ := f.manager.Get(testID)
	if !item.AutoStart || item.RuntimeState != "stopped" {
		t.Fatalf("stop changed policy: %+v", item)
	}
	requireSuccess(t, workTask(t, f, "tunnel.start", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Start(ctx, r, testID, 2)
	}))
	p := Patch{Revision: 2, OriginURL: "http://[::1]:9090/path?q=hello", Protocol: "http2", DisplayName: "display"}
	requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Patch(ctx, r, testID, p)
	}))
	item, _ = f.manager.Get(testID)
	if !item.RestartRequired {
		t.Fatal("running configuration change did not require restart")
	}
	requireSuccess(t, workTask(t, f, "tunnel.start", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Start(ctx, r, testID, 3)
	}))
	item, _ = f.manager.Get(testID)
	if !item.RestartRequired {
		t.Fatal("idempotent start cleared required restart")
	}
	requireSuccess(t, workTask(t, f, "tunnel.restart", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Restart(ctx, r, testID, 3)
	}))
	item, _ = f.manager.Get(testID)
	if item.RestartRequired || !item.AutoStart {
		t.Fatalf("restart state wrong: %+v", item)
	}
	stale := workTask(t, f, "tunnel.autostart", func(_ context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.SetAutoStart(r, testID, 2, false)
	})
	if stale.State != "failed" || stale.Error != config.ErrRevision.Error() {
		t.Fatalf("stale worker revision accepted: %+v", stale)
	}
}

func TestDeleteRejectsRemoteConnectionsAndPreservesDNS(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	f.connections = 1
	task := workTask(t, f, "tunnel.delete", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Delete(ctx, r, testID, 1, "fixture")
	})
	if task.State != "failed" || f.deletes != 0 {
		t.Fatalf("active remote tunnel deleted: %+v", task)
	}
	if _, err := f.manager.Get(testID); err != nil {
		t.Fatal("local config removed on failed deletion")
	}
	f.connections = 0
	task = workTask(t, f, "tunnel.delete", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.Delete(ctx, r, testID, 1, "fixture")
	})
	requireSuccess(t, task)
	if task.Result["dnsPreserved"] != true || task.Result["remoteDeleted"] != true || task.Result["localCleaned"] != true || len(f.manager.List()) != 0 {
		t.Fatalf("delete result wrong: %+v", task)
	}
}

func TestDeleteWaitsForLocalDisconnectButNeverForcesRemote(t *testing.T) {
	for _, draining := range []bool{true, false} {
		t.Run(map[bool]string{true: "drained", false: "other-connector-active"}[draining], func(t *testing.T) {
			f := newFixture(t)
			requireSuccess(t, createFixture(t, f, defaultInput()))
			if err := f.manager.start(context.Background(), testID); err != nil {
				t.Fatal(err)
			}
			f.connections, f.draining, f.listReads = 3, draining, 0
			f.manager.drainInterval = time.Millisecond
			task := workTask(t, f, "tunnel.delete", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.Delete(ctx, run, testID, 1, "fixture")
			})
			if draining {
				requireSuccess(t, task)
				if f.deletes != 1 {
					t.Fatal("drained remote not deleted")
				}
				return
			}
			if task.State != "partial" || task.Result["localStopped"] != true || f.deletes != 0 || f.listReads != 7 {
				t.Fatalf("unbounded/forced drain: %+v reads=%d", task, f.listReads)
			}
			if item, err := f.manager.Get(testID); err != nil || item.RuntimeState != "stopped" {
				t.Fatalf("failed delete discarded local state: %+v %v", item, err)
			}
		})
	}
}

func TestRemoteOnlyAdoptionRequiresMatchingCredentialsAndConfirmation(t *testing.T) {
	f := newFixture(t)
	f.created = true
	if _, err := f.manager.account.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	task := workTask(t, f, "tunnel.credentials", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.ImportCredentials(ctx, r, testID, 1, credentialFixture(), false, "http://localhost:80", "auto")
	})
	if task.State != "failed" {
		t.Fatal("implicit adoption accepted")
	}
	task = workTask(t, f, "tunnel.credentials", func(ctx context.Context, r *tasks.Run) (map[string]any, error) {
		return f.manager.ImportCredentials(ctx, r, testID, 1, credentialFixture(), true, "http://localhost:80", "auto")
	})
	requireSuccess(t, task)
	item, err := f.manager.Get(testID)
	if err != nil || item.Ownership != "managed" || item.ConfigState != "valid" || item.RuntimeState != "stopped" {
		t.Fatalf("adoption not ready: %+v %v", item, err)
	}
}
