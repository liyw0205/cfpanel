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

func accountFixture(t *testing.T) (*Account, *tasks.Manager) {
	t.Helper()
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
			item, err := tm.Start("cloudflare.login", "cloudflare", "", nil, a.Login)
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
