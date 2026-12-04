package auth

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestBootstrapExpiryAndSingleUse(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	code, err := m.SetupCode(false)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.SetupCode(false); err != nil || again != code {
		t.Fatal("code was not retained", err)
	}
	if _, _, err := m.SetupWithCode("fixture8", "fixture8", "wrong", "bad"); !errors.Is(err, ErrSetupCode) {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Hour)
	m.now = func() time.Time { return now }
	if _, _, err := m.SetupWithCode("fixture8", "fixture8", code, "expired"); !errors.Is(err, ErrSetupCode) {
		t.Fatal(err)
	}
	code, err = m.SetupCode(true)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	success := 0
	for range 2 {
		wg.Go(func() {
			_, _, e := m.SetupWithCode("fixture8", "fixture8", code, "peer")
			if e == nil {
				mu.Lock()
				success++
				mu.Unlock()
			} else if !errors.Is(e, ErrConfigured) {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if success != 1 {
		t.Fatal("multiple setups", success)
	}
	if _, err := os.Stat(s.Path("setup.code")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("code not consumed", err)
	}
	if _, err := m.SetupCode(true); !errors.Is(err, ErrConfigured) {
		t.Fatal("configured token could be bypassed")
	}
}
