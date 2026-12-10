package cloudflared

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const fixtureID = "11111111-2222-4333-8444-555555555555"

func certFixture(token string) []byte {
	b, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": "fixture-account", "apiToken": token})
	return pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: b})
}

func TestAuthorizationDoesNotExpireWithRemoteStatistics(t *testing.T) {
	a, _ := accountFixture(t)
	cert := certFixture("fixture-token")
	if err := a.Store.Write("cloudflare/cert.pem", cert); err != nil {
		t.Fatal(err)
	}
	checked := time.Now().Add(-24 * time.Hour).UTC()
	a.snapshot = RemoteSnapshot{Items: []RemoteTunnel{{ID: fixtureID}}, CheckedAt: checked, CertificateHash: certificateHash(cert)}
	if !a.Snapshot().Stale {
		t.Fatal("old remote statistics must remain stale")
	}
	if status := a.Status(); status.State != "authorized" || status.Stale || !status.CheckedAt.Equal(checked) {
		t.Fatalf("statistics TTL expired authorization: %+v", status)
	}
	a.snapshot.Error = "fixture remote failure"
	if status := a.Status(); status.State != "unknown" || !status.Stale || status.Error == "" {
		t.Fatalf("real verification error hidden: %+v", status)
	}
	a.snapshot.Error = ""
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("changed-token")); err != nil {
		t.Fatal(err)
	}
	if status := a.Status(); status.State != "unverified" || !status.Stale || !status.CheckedAt.IsZero() {
		t.Fatalf("changed certificate reused old verification: %+v", status)
	}
}

func accountFixture(t *testing.T) (*Account, *tasks.Manager) {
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
	t.Cleanup(func() { tm.Close(); s.Close() })
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	binary.Inspect = func(context.Context, string) (string, Capabilities, error) {
		return "2026.11.2", Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	a, err := NewAccount(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	return a, tm
}

func awaitTask(t *testing.T, tm *tasks.Manager, id string) tasks.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		item, err := tm.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if item.State == "succeeded" || item.State == "failed" || item.State == "cancelled" || item.State == "partial" {
			return item
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("task did not finish")
	return tasks.Task{}
}

func TestOriginCertAndAuthorizationURL(t *testing.T) {
	if _, err := ParseOriginCert(certFixture("fixture-secret")); err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{nil, []byte("not a cert"), pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"z"}`)}), append(certFixture("one"), certFixture("two")...)} {
		if _, err := ParseOriginCert(b); err == nil {
			t.Fatal("invalid cert accepted")
		}
	}
	good := "https://dash.cloudflare.com/argotunnel?callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Ffixture"
	if got := AuthorizationURL("Please visit: " + good); got != good {
		t.Fatalf("valid URL: %q", got)
	}
	for _, raw := range []string{"https://dash.cloudflare.com.evil.test/argotunnel", "https://dash.cloudflare.com/elsewhere", "https://dash.cloudflare.com/argotunnel?callback=https://evil.test/", "http://dash.cloudflare.com/argotunnel", "https://user@dash.cloudflare.com/argotunnel"} {
		if AuthorizationURL(raw) != "" {
			t.Fatalf("unsafe URL accepted: %s", raw)
		}
	}
}

func TestNewTokenOriginCertUsesCloudflaredOriginCertFormat(t *testing.T) {
	accountID, zoneID, token := strings.Repeat("a", 32), strings.Repeat("b", 32), "cfut-fixture-token-value"
	data, err := NewTokenOriginCert(accountID, zoneID, token)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ParseOriginCert(data)
	if err != nil || cert.AccountID != accountID || cert.ZoneID != zoneID || cert.APIToken != token || cert.AuthMethod != "api_token" {
		t.Fatalf("token origin cert was not preserved: %+v, %v", cert, err)
	}
	for _, input := range [][3]string{
		{"bad", zoneID, token}, {accountID, "bad", token}, {accountID, zoneID, " short "}, {accountID, zoneID, "token\nvalue"},
	} {
		if _, err := NewTokenOriginCert(input[0], input[1], input[2]); err == nil {
			t.Fatalf("invalid token authorization input accepted: %#v", input)
		}
	}
}

func TestLoginIsolatedAndPreservesOldCert(t *testing.T) {
	for _, mode := range []string{"success", "no-cert", "bad-cert", "probe-failed", "save-failed"} {
		t.Run(mode, func(t *testing.T) {
			a, tm := accountFixture(t)
			old := certFixture("old-secret")
			if err := a.Store.Write("cloudflare/cert.pem", old); err != nil {
				t.Fatal(err)
			}
			if mode == "save-failed" {
				if _, err := a.Store.Mkdir("cloudflare/remote.json"); err != nil {
					t.Fatal(err)
				}
			}
			a.Execute = func(ctx context.Context, binary, home string, args []string, line func(string)) ([]byte, error) {
				if slices.Contains(args, "login") {
					want := []string{"--no-autoupdate", "tunnel", "--config", filepath.Join(home, "empty.yml"), "login", "--loginURL", "https://dash.cloudflare.com/argotunnel", "--callbackURL", "https://login.cloudflareaccess.org/"}
					if !slices.Equal(args, want) {
						t.Errorf("login arguments: %q, want %q", args, want)
					}
					if home == os.Getenv("HOME") || !strings.HasPrefix(home, a.Store.Path("tmp")) {
						t.Error("login HOME not isolated")
					}
					if _, err := os.Stat(filepath.Join(home, ".cloudflared", "cert.pem")); !errors.Is(err, os.ErrNotExist) {
						t.Error("old cert leaked into login HOME")
					}
					line("https://dash.cloudflare.com/argotunnel?callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Ffixture")
					if mode != "no-cert" {
						b := certFixture("new-secret")
						if mode == "bad-cert" {
							b = []byte("invalid")
						}
						if err := os.MkdirAll(filepath.Join(home, ".cloudflared"), 0700); err != nil {
							return nil, err
						}
						return nil, os.WriteFile(filepath.Join(home, ".cloudflared", "cert.pem"), b, 0600)
					}
					return nil, nil
				}
				if mode == "probe-failed" {
					return nil, ErrCommand
				}
				return []byte(`[]`), nil
			}
			item, err := tm.Start("cloudflare.login", "cloudflare", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return a.Login(ctx, run, true)
			})
			if err != nil {
				t.Fatal(err)
			}
			result := awaitTask(t, tm, item.ID)
			current, err := a.Store.Read("cloudflare/cert.pem", 64<<10)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if result.State != "succeeded" || string(current) == string(old) {
					t.Fatalf("login failed: %+v", result)
				}
			} else if result.State != "failed" || string(current) != string(old) {
				t.Fatalf("old cert lost: %+v", result)
			}
			if result.URL != "" {
				t.Fatal("completed URL retained")
			}
			entries, _ := os.ReadDir(a.Store.Path("tmp"))
			if len(entries) != 0 {
				t.Fatal("temporary login HOME retained")
			}
		})
	}
}

func TestLoginRefusesExistingCertificateWithoutExplicitConfirmation(t *testing.T) {
	a, _ := accountFixture(t)
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("old-secret")); err != nil {
		t.Fatal(err)
	}
	called := false
	a.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		called = true
		return nil, nil
	}
	if _, err := a.Login(context.Background(), nil, false); !errors.Is(err, ErrAuthorizationExists) {
		t.Fatalf("login without explicit confirmation: %v", err)
	}
	if called {
		t.Fatal("existing certificate started another Cloudflare login")
	}
}

func TestAccountCLIArgumentContracts(t *testing.T) {
	for _, operation := range []string{"list", "create", "delete", "dns", "dns-overwrite"} {
		t.Run(operation, func(t *testing.T) {
			a, _ := accountFixture(t)
			certData, _ := json.Marshal(OriginCert{ZoneID: "fixture-zone", AccountID: strings.Repeat("a", 32), APIToken: "fixture-token"})
			certFileData := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: certData})
			if err := a.Store.Write("cloudflare/cert.pem", certFileData); err != nil {
				t.Fatal(err)
			}
			credentialPath := a.Store.Path("tmp/create/credentials.json")
			cert := a.Store.Path("cloudflare/cert.pem")
			prefix := []string{"--no-autoupdate", "tunnel", "--config", a.Store.Path("cloudflare/home/empty.yml"), "--origincert", cert}
			list := append(slices.Clone(prefix), "list", "--output", "json")
			want := [][]string{list}
			switch operation {
			case "create":
				want = [][]string{append(slices.Clone(prefix), "create", "--output", "json", "--credentials-file", credentialPath, "test-tunnel"), list}
			case "delete":
				want = append(want, append(slices.Clone(prefix), "delete", fixtureID))
			case "dns":
				want = append(want, append(slices.Clone(prefix), "route", "dns", fixtureID, "tunnel.example.test"))
			case "dns-overwrite":
				want = append(want, append(slices.Clone(prefix), "route", "dns", "-f", fixtureID, "tunnel.example.test"))
			}
			var calls [][]string
			a.Execute = func(ctx context.Context, binary, home string, args []string, line func(string)) ([]byte, error) {
				if binary != a.Binary.Binary() || home != a.Store.Path("cloudflare/home") || line != nil {
					t.Fatal("management command did not use the isolated binary, HOME and output policy")
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
					t.Fatal("management command is not bounded by its deadline")
				}
				if empty, err := os.ReadFile(filepath.Join(home, "empty.yml")); err != nil || string(empty) != "{}\n" {
					t.Fatalf("isolated configuration: %q, %v", empty, err)
				}
				calls = append(calls, slices.Clone(args))
				if slices.Contains(args, "create") {
					return nil, a.Store.Write("tmp/create/credentials.json", credentialsFixture())
				}
				return []byte(`[{"id":"` + fixtureID + `","name":"test-tunnel","connections":[]}]`), nil
			}
			ctx := context.Background()
			var err error
			switch operation {
			case "list":
				_, err = a.readRemote(ctx, cert)
			case "create":
				_, _, err = a.CreateRemote(ctx, "test-tunnel", credentialPath)
			case "delete":
				err = a.DeleteRemote(ctx, fixtureID)
			case "dns", "dns-overwrite":
				err = a.RouteDNS(ctx, fixtureID, "tunnel.example.test", operation == "dns-overwrite")
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.EqualFunc(calls, want, slices.Equal[[]string]) {
				t.Fatalf("command arguments: %q, want %q", calls, want)
			}
		})
	}
}

func TestRemoteSnapshotFailureDoesNotBecomeEmpty(t *testing.T) {
	a, _ := accountFixture(t)
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		return []byte(`[{"id":"` + fixtureID + `","name":"test","connections":[{"id":"connector"}],"secret":"never-export"}]`), nil
	}
	if _, err := a.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) { return nil, ErrCommand }
	if _, err := a.Refresh(context.Background()); err == nil {
		t.Fatal("upstream failure hidden")
	}
	snapshot := a.Snapshot()
	if len(snapshot.Items) != 1 || !snapshot.Stale || snapshot.Error == "" || snapshot.Items[0].RemoteState != "connected" {
		t.Fatalf("cache lost: %+v", snapshot)
	}
	b, _ := json.Marshal(snapshot)
	if strings.Contains(string(b), "never-export") {
		t.Fatal("raw CLI field exported")
	}
}

func TestRemoteRefreshStorageErrorsDoNotExposePaths(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block func(*testing.T, *Account)
	}{
		{
			name: "command home",
			block: func(t *testing.T, a *Account) {
				if err := a.Store.Write("cloudflare/home", []byte("not a directory")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "remote snapshot",
			block: func(t *testing.T, a *Account) {
				if _, err := a.Store.Mkdir("cloudflare/remote.json"); err != nil {
					t.Fatal(err)
				}
				a.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
					return []byte(`[]`), nil
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := accountFixture(t)
			if err := a.Store.Write("cloudflare/cert.pem", certFixture("fixture")); err != nil {
				t.Fatal(err)
			}
			tc.block(t, a)
			_, err := a.Refresh(context.Background())
			if err == nil || err.Error() != errLocalState.Error() || strings.Contains(err.Error(), a.Store.Dir) {
				t.Fatalf("local storage failure was not redacted: %v", err)
			}
			if got := a.Status().Error; got != errLocalState.Error() || strings.Contains(got, a.Store.Dir) {
				t.Fatalf("snapshot error was not redacted: %q", got)
			}
		})
	}
}

func TestCertificateChangeInvalidatesRemoteCache(t *testing.T) {
	a, _ := accountFixture(t)
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("first")); err != nil {
		t.Fatal(err)
	}
	a.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		return []byte(`[{"id":"` + fixtureID + `","name":"test"}]`), nil
	}
	if _, err := a.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Write("cloudflare/cert.pem", certFixture("second")); err != nil {
		t.Fatal(err)
	}
	if status := a.Status(); status.State != "unverified" {
		t.Fatalf("changed cert falsely verified: %+v", status)
	}
	if snapshot := a.Snapshot(); len(snapshot.Items) != 0 || !snapshot.Stale {
		t.Fatalf("other account cache exposed: %+v", snapshot)
	}
}
