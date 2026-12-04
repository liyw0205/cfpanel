package auth

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestPersistenceFailurePreservesInMemoryAuthentication(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := m.Setup("fixture-admin-token", "fixture-admin-token", "local")
	if err != nil {
		t.Fatal(err)
	}
	before := m.data.clone()
	// Replacing the file with a directory makes atomic persistence fail on all platforms.
	if err = os.Rename(s.Path("auth.json"), s.Path("auth.saved")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(s.Path("auth.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = m.Logout(key); err == nil {
		t.Fatal("storage failure ignored")
	}
	if _, ok := m.Check(key); !ok {
		t.Fatal("failed logout revoked memory-only session")
	}
	if _, _, err = m.Login("fixture-admin-token", "local"); err == nil {
		t.Fatal("storage failure ignored on login")
	}
	if !reflect.DeepEqual(m.data, before) {
		t.Fatal("failed login changed sessions")
	}
	if _, _, err = m.Login("invalid-token-fixture", "local"); err == nil {
		t.Fatal("storage failure ignored on attempt")
	}
	if !reflect.DeepEqual(m.data, before) {
		t.Fatal("failed attempt changed throttle state")
	}
}

func TestSetupRaceLoginRotationAndPersistence(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// An unconfigured rc.1 data directory held a digest of the initialization code.
	if err = s.WriteJSON("auth.json", map[string]string{"bootstrap": digest("legacy-code")}); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if !m.NeedsSetup() {
		t.Fatal("expected first-run setup")
	}
	for _, token := range []string{"1234567", "一二三四五六七", strings.Repeat("x", 129)} {
		if _, _, err = m.Setup(token, token, "local"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("invalid new token accepted: %v", err)
		}
	}
	if _, _, err = m.Setup("fixture8", "mismatch", "local"); !errors.Is(err, ErrInvalidToken) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := m.Setup("fixture8", "fixture8", "good")
			if err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			} else if !errors.Is(err, ErrConfigured) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successes != 1 {
		t.Fatalf("setup succeeded %d times", successes)
	}
	key, session, err := m.Login("fixture8", "login")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Check(key); !ok || session.CSRF == "" {
		t.Fatal("invalid session")
	}
	reopened, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.Check(key); !ok {
		t.Fatal("session not persistent")
	}
	if err = m.Change("fixture8", "1234567", "1234567"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("short replacement token: %v", err)
	}
	if err = m.Change("fixture8", "rotated8", "rotated8"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Check(key); ok {
		t.Fatal("old session survived rotation")
	}
	if _, _, err = m.Login("fixture8", "login"); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old token accepted")
	}
	key, _, err = m.Login("rotated8", "login")
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Reset(); err != nil || !m.NeedsSetup() {
		t.Fatal("reset failed")
	}
	if _, ok := m.Check(key); ok {
		t.Fatal("old session survived reset")
	}
	if _, _, err := m.Setup("新一二三四五六七", "新一二三四五六七", "local"); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeConfiguredLegacyToken(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const old = "一二三四五六" // 18 bytes, accepted by rc.1
	session := Session{Expires: time.Now().Add(time.Hour), CSRF: "legacy-csrf"}
	err = s.WriteJSON("auth.json", state{Salt: "fixture-salt", Hash: derive(old, "fixture-salt"), Sessions: map[string]Session{digest("existing-session"): session}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Check("existing-session"); !ok || m.NeedsSetup() {
		t.Fatal("upgrade lost configured administrator or session")
	}
	if _, _, err := m.Setup("fixture8", "fixture8", "peer"); !errors.Is(err, ErrConfigured) {
		t.Fatal("configured administrator could be replaced")
	}
	if _, _, err := m.Login(old, "peer"); err != nil {
		t.Fatal(err)
	}
	if err := m.Change(old, "rotated8", "rotated8"); err != nil {
		t.Fatal(err)
	}
}
func TestRateLimitAndExpiration(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m.now = func() time.Time { return now }
	for range 5 {
		_, _, _ = m.Login("invalid-token-attempt", "peer")
	}
	if _, _, err = m.Setup("test-admin-token-123", "test-admin-token-123", "peer"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit: %v", err)
	}
	now = now.Add(2 * time.Minute)
	key, _, err := m.Setup("test-admin-token-123", "test-admin-token-123", "peer")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(25 * time.Hour)
	if _, ok := m.Check(key); ok {
		t.Fatal("expired session accepted")
	}
}
