package cloudflared

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestAccountProfilesPersistWithoutCredentialsAndKeepStorageSeparate(t *testing.T) {
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.Create("主账号")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Create("备用账号")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || r.Account(first.ID).Root == r.Account(second.ID).Root || r.Account(first.ID).Root == r.Legacy().Root {
		t.Fatal("account profiles share identity or storage")
	}
	for id, account := range map[string]*Account{first.ID: r.Account(first.ID), second.ID: r.Account(second.ID)} {
		if err := s.Write(account.path("cert.pem"), []byte("isolated-"+id)); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteJSON(account.path("remote.json"), RemoteSnapshot{Items: []RemoteTunnel{{ID: "11111111-2222-4333-8444-555555555555", Name: id}}}); err != nil {
			t.Fatal(err)
		}
	}
	registryData, err := s.Read("cloudflare/accounts/registry.json", 64<<10)
	if err != nil || strings.Contains(string(registryData), "isolated-") || strings.Contains(string(registryData), "apiToken") {
		t.Fatalf("registry contains credential material: %s, %v", registryData, err)
	}
	reloaded, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	for id, expected := range map[string]string{first.ID: "isolated-" + first.ID, second.ID: "isolated-" + second.ID} {
		data, err := s.Read(reloaded.Account(id).path("cert.pem"), CredentialLimit)
		if err != nil || string(data) != expected {
			t.Fatalf("account %s loaded another profile's certificate: %q, %v", id, data, err)
		}
		snapshot := reloaded.Account(id).Snapshot()
		if len(snapshot.Items) != 1 || snapshot.Items[0].Name != id {
			t.Fatalf("account %s loaded another profile's remote state: %+v", id, snapshot)
		}
	}
	if _, err := json.Marshal(reloaded.Profiles()); err != nil {
		t.Fatal(err)
	}
}

func TestAccountRegistryRejectsDuplicateCloudflareIdentity(t *testing.T) {
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("a", 32)
	cert := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"zone","accountID":"` + identity + `","apiToken":"fixture-secret"}`)})
	if err := s.Write("cloudflare/cert.pem", cert); err != nil {
		t.Fatal(err)
	}
	r, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := r.Create("备用")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CanBind(profile.ID, identity); err == nil {
		t.Fatal("registered Cloudflare account identity was reused")
	}
}

func TestAccountRegistryRejectsUnsafeProfilePathAndPersistsRename(t *testing.T) {
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewAccountAt(s, binary, "../outside"); err == nil {
		t.Fatal("unsafe account path accepted")
	}
	r, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := r.Create("旧名")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Rename(profile.ID, "新名"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := reloaded.Profile(profile.ID); got.Name != "新名" {
		t.Fatalf("rename did not persist: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "cloudflare", "accounts", profile.ID)); err != nil {
		t.Fatal(err)
	}
}

func TestAccountRegistryKeepsLegacyIdentityAcrossLogoutAndRestart(t *testing.T) {
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	firstID, secondID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	encode := func(id string) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"zone","accountID":"` + id + `","apiToken":"fixture-token"}`)})
	}
	if err := s.Write("cloudflare/cert.pem", encode(firstID)); err != nil {
		t.Fatal(err)
	}
	registry, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := registry.Profile(LegacyAccountID)
	if profile.AccountID != firstID {
		t.Fatalf("legacy identity was not captured: %+v", profile)
	}
	if err := registry.ClearAt(LegacyAccountID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("cloudflare/cert.pem", encode(secondID)); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, _ = reloaded.Profile(LegacyAccountID)
	if profile.AccountID != firstID || reloaded.Status(LegacyAccountID).State != "invalid" {
		t.Fatalf("legacy account was rebound after restart: %+v %+v", profile, reloaded.Status(LegacyAccountID))
	}
	if err := reloaded.CanBind(LegacyAccountID, secondID); err == nil {
		t.Fatal("legacy profile accepted a different Cloudflare identity")
	}
}

func TestAccountRegistryProfileLimitAndRevisionCheckedDeletion(t *testing.T) {
	profiles := make([]AccountProfile, AccountProfileLimit)
	for i := range profiles {
		profiles[i] = AccountProfile{ID: fmt.Sprintf("%032x", i+1), Name: fmt.Sprintf("Account %d", i), Revision: 1, CreatedAt: time.Now().UTC()}
	}
	data, err := json.Marshal(accountRegistryFile{Schema: 1, Profiles: profiles})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseAccountProfiles(data); err != nil || len(got) != AccountProfileLimit {
		t.Fatalf("exact profile limit rejected: %d %v", len(got), err)
	}
	profiles = append(profiles, AccountProfile{ID: strings.Repeat("f", 32), Name: "Overflow", Revision: 1, CreatedAt: time.Now().UTC()})
	data, _ = json.Marshal(accountRegistryFile{Schema: 1, Profiles: profiles})
	if _, err := ParseAccountProfiles(data); err == nil {
		t.Fatal("profile count above the configured limit was accepted")
	}

	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := registry.Create("Temporary")
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.DeleteAt(profile.ID, profile.Revision+1); err != ErrAccountRevision {
		t.Fatalf("stale delete revision returned %v", err)
	}
	if err := registry.DeleteAt(profile.ID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "cloudflare", "accounts", profile.ID)); !os.IsNotExist(err) {
		t.Fatalf("deleted profile directory remains: %v", err)
	}
}

func TestAccountRegistryCleansDirectoriesAbsentFromRestoredRegistry(t *testing.T) {
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	binary, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := NewAccountRegistry(s, binary)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := registry.Create("Restored away")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mkdir(filepath.Join("cloudflare", "accounts", profile.ID, "home")); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON("cloudflare/accounts/registry.json", accountRegistryFile{Schema: 1, Profiles: []AccountProfile{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAccountRegistry(s, binary); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "cloudflare", "accounts", profile.ID)); !os.IsNotExist(err) {
		t.Fatalf("orphaned account data remains: %v", err)
	}
}
