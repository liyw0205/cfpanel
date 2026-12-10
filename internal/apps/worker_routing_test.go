package apps

import (
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestWorkerRoutingCacheAgeAndCredentialIsolation(t *testing.T) {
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
	credential := Credential{Schema: 1, AccountID: account, Token: "routing-fixture-token", Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := s.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	m := New(s, registry)
	m.routing = map[string]WorkerRoutingSnapshot{"legacy:fixture": {
		State:      &cloudflareapi.WorkerRoutingState{Name: "fixture", Fingerprint: strings.Repeat("b", 64)},
		CheckedAt:  time.Now().Add(-2 * time.Minute),
		credential: account + ":" + tokenFingerprint(credential),
	}}
	snapshot, err := m.CachedWorkerRouting("legacy", "fixture")
	if err != nil || snapshot.CacheMiss || !snapshot.Stale || snapshot.State == nil {
		t.Fatal("aged cache lost usable prior state", snapshot, err)
	}
	credential.Revision++
	credential.Token = "routing-fixture-replaced"
	if err := s.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	snapshot, err = m.CachedWorkerRouting("legacy", "fixture")
	if err != nil || !snapshot.CacheMiss || !snapshot.Stale || snapshot.State != nil || !snapshot.CheckedAt.IsZero() {
		t.Fatal("effective credential mismatch exposed stale state", snapshot, err)
	}
}

func TestWorkerRoutingCacheCleanup(t *testing.T) {
	for _, mode := range []string{"account", "all", "deleted-worker"} {
		t.Run(mode, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			m := New(s, nil)
			m.routing = map[string]WorkerRoutingSnapshot{"legacy:fixture": {}, "legacy:other": {}, "other:fixture": {}}
			switch mode {
			case "account":
				m.mu.Lock()
				m.clearWorkersLocked("legacy")
				m.mu.Unlock()
			case "all":
				m.Invalidate()
			case "deleted-worker":
				m.mu.Lock()
				err = m.removeDeletedWorkerLocked("legacy", "fixture")
				m.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, found := m.routing["legacy:fixture"]; found {
				t.Fatal("target routing cache not cleared")
			}
			if _, found := m.routing["legacy:other"]; found != (mode == "deleted-worker") {
				t.Fatal("same-account cache clearing scope changed")
			}
			if _, found := m.routing["other:fixture"]; found != (mode != "all") {
				t.Fatal("unrelated-account cache clearing scope changed")
			}
		})
	}
}
