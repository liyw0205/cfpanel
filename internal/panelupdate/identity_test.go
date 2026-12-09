package panelupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestPersistentIdentityProtectsApplicationRecords(t *testing.T) {
	for _, action := range []string{"add", "remove", "modify"} {
		t.Run(action, func(t *testing.T) {
			s := identityStore(t)
			name := apps.RecordPath(strings.Repeat("a", 32), "workers", "fixture")
			if action != "add" {
				if err := s.Write(name, []byte(`{"revision":1}`)); err != nil {
					t.Fatal(err)
				}
			}
			before, err := persistentIdentity(s)
			if err != nil {
				t.Fatal(err)
			}
			if action == "remove" {
				err = s.Remove(name)
			} else {
				err = s.Write(name, []byte(`{"revision":2}`))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := criticalMatches(before, s); err == nil {
				t.Fatal("updater accepted changed application records")
			}
		})
	}
}

func TestPersistentIdentityProtectsResourceCreateIntents(t *testing.T) {
	for _, id := range []string{"legacy", strings.Repeat("a", 32)} {
		for _, action := range []string{"add", "modify", "remove"} {
			t.Run(id+"/"+action, func(t *testing.T) {
				s := identityStore(t)
				name := apps.ResourceCreatePath(id)
				if action != "add" {
					if err := s.Write(name, []byte(`{"schema":1}`)); err != nil {
						t.Fatal(err)
					}
				}
				before, err := persistentIdentity(s)
				if err != nil {
					t.Fatal(err)
				}
				if action == "remove" {
					err = s.Remove(name)
				} else {
					err = s.Write(name, []byte(`{"schema":2}`))
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := criticalMatches(before, s); err == nil {
					t.Fatal("updater accepted changed resource intent")
				}
			})
		}
	}
}

func TestPersistentIdentityProtectsQueueOperations(t *testing.T) {
	for _, id := range []string{"legacy", strings.Repeat("a", 32)} {
		for _, action := range []string{"add", "modify", "remove"} {
			t.Run(id+"/"+action, func(t *testing.T) {
				s := identityStore(t)
				name := apps.QueueOperationPath(id)
				if action != "add" {
					if err := s.Write(name, []byte(`{"schema":1}`)); err != nil {
						t.Fatal(err)
					}
				}
				before, err := persistentIdentity(s)
				if err != nil {
					t.Fatal(err)
				}
				if action == "remove" {
					err = s.Remove(name)
				} else {
					err = s.Write(name, []byte(`{"schema":1,"items":[]}`))
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := criticalMatches(before, s); err == nil {
					t.Fatal("updater accepted changed queue operations")
				}
			})
		}
	}
}

const identityTunnelID = "01234567-89ab-cdef-0123-456789abcdef"

func identityStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestPersistentIdentityProtectsCompleteTunnelState(t *testing.T) {
	for _, field := range []string{"autoStart", "revision", "ownership", "displayName", "restartRequired"} {
		t.Run(field, func(t *testing.T) {
			s := identityStore(t)
			name := filepath.Join("tunnels", identityTunnelID, "state.json")
			state := tunnel.State{ID: identityTunnelID, Revision: 1, Ownership: "managed"}
			if err := s.WriteJSON(name, state); err != nil {
				t.Fatal(err)
			}
			before, err := persistentIdentity(s)
			if err != nil {
				t.Fatal(err)
			}
			switch field {
			case "autoStart":
				state.AutoStart = true
			case "revision":
				state.Revision++
			case "ownership":
				state.Ownership = "external"
			case "displayName":
				state.DisplayName = "changed alias"
			case "restartRequired":
				state.RestartRequired = true
			}
			if err := s.WriteJSON(name, state); err != nil {
				t.Fatal(err)
			}
			if err := criticalMatches(before, s); err == nil {
				t.Fatal("accepted a changed persistent tunnel policy")
			}
		})
	}
}

func TestPersistentIdentityRejectsMissingOrUnsafeTunnelState(t *testing.T) {
	for _, scenario := range []string{"missing", "state symlink", "tunnel symlink", "root symlink"} {
		t.Run(scenario, func(t *testing.T) {
			s := identityStore(t)
			root := s.Path("tunnels")
			dir := filepath.Join(root, identityTunnelID)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if scenario != "missing" {
				target := s.Path("outside")
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(dir, "state.json")
				switch scenario {
				case "tunnel symlink":
					link = dir
					if err := os.Remove(dir); err != nil {
						t.Fatal(err)
					}
				case "root symlink":
					link = root
					if err := os.RemoveAll(root); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(target, link); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			if _, err := persistentIdentity(s); err == nil {
				t.Fatal("accepted an incomplete or unsafe tunnel identity")
			}
		})
	}
}

func TestPersistentIdentityCapsProtectedFiles(t *testing.T) {
	s := identityStore(t)
	for _, name := range criticalFiles {
		if err := s.Write(name, []byte("fixture")); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 341; i++ {
		id := fmt.Sprintf("%08x-89ab-cdef-0123-456789abcdef", i)
		dir, err := s.Mkdir(filepath.Join("tunnels", id))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"credentials.json", "config.yml", "state.json"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if i == 338 {
			files, err := persistentIdentity(s)
			if err != nil || len(files) != 1022 {
				t.Fatalf("full identity capacity: %d %v", len(files), err)
			}
		}
	}
	if _, err := persistentIdentity(s); err == nil {
		t.Fatal("accepted more than 1024 protected file paths")
	}
}

func TestPersistentIdentityRejectsFileSetChanges(t *testing.T) {
	for _, action := range []string{"add", "remove"} {
		t.Run(action, func(t *testing.T) {
			s := identityStore(t)
			name := filepath.Join("tunnels", identityTunnelID, "state.json")
			if action == "remove" {
				if err := s.WriteJSON(name, tunnel.State{ID: identityTunnelID}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := persistentIdentity(s)
			if err != nil {
				t.Fatal(err)
			}
			if action == "add" {
				err = s.WriteJSON(name, tunnel.State{ID: identityTunnelID})
			} else {
				err = s.Remove(name)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := criticalMatches(before, s); err == nil {
				t.Fatal("accepted a changed persistent file set")
			}
		})
	}
}

func TestPersistentIdentityDoesNotReadUnrelatedDirectories(t *testing.T) {
	s := identityStore(t)
	if err := s.Write("tunnels/unrelated/state.json", make([]byte, (1<<20)+1)); err != nil {
		t.Fatal(err)
	}
	files, err := persistentIdentity(s)
	if err != nil || len(files) != 0 {
		t.Fatalf("unrelated files became part of tunnel identity: %v %v", files, err)
	}
}

func TestPersistentIdentityHonorsCancelledHealthContext(t *testing.T) {
	s := identityStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := persistentIdentityContext(ctx, s); !errors.Is(err, context.Canceled) {
		t.Fatalf("identity ignored cancelled health context: %v", err)
	}
	if err := criticalMatchesContext(ctx, nil, s); !errors.Is(err, context.Canceled) {
		t.Fatalf("identity comparison ignored cancelled health context: %v", err)
	}
}

func TestPersistentIdentityProtectsAllAccountCredentialsAndExcludesCaches(t *testing.T) {
	s := identityStore(t)
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	root := filepath.Join("cloudflare", "accounts", id)
	if _, err := s.Mkdir(filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"cloudflare/dns-write-intents.json":           []byte("legacy-intents"),
		"cloudflare/accounts/registry.json":           []byte(`{"schema":1,"profiles":[]}`),
		filepath.Join(root, "cert.pem"):               []byte("account-certificate"),
		filepath.Join(root, "dns-token.json"):         []byte("dns-token"),
		filepath.Join(root, "dns-write-intents.json"): []byte("account-intents"),
		filepath.Join(root, "remote.json"):            []byte("remote-cache"),
		filepath.Join(root, "home", "state.json"):     []byte("volatile-cli-state"),
	}
	for name, data := range files {
		if err := s.Write(name, data); err != nil {
			t.Fatal(err)
		}
	}
	before, err := persistentIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cloudflare/dns-write-intents.json", "cloudflare/accounts/registry.json", filepath.Join(root, "cert.pem"), filepath.Join(root, "dns-token.json"), filepath.Join(root, "dns-write-intents.json")} {
		if before[name] == "" {
			t.Fatalf("account identity file was not protected: %s", name)
		}
	}
	for _, name := range []string{filepath.Join(root, "remote.json"), filepath.Join(root, "home", "state.json")} {
		if _, ok := before[name]; ok {
			t.Fatalf("volatile account data entered the identity set: %s", name)
		}
	}
	if err := s.Write(filepath.Join(root, "dns-token.json"), []byte("changed-token")); err != nil {
		t.Fatal(err)
	}
	if err := criticalMatches(before, s); err == nil {
		t.Fatal("updater accepted a changed account DNS token")
	}
}
