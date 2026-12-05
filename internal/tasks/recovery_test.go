package tasks

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestInstallRecoveryPreservesIdempotencyAndRejectsLiveTasks(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, kind, key, params := "0123456789abcdef01234567", "cloudflared.install", "fixture-key", "fixture-params"
	b, _ := json.Marshal(params)
	task := Task{ID: id, Kind: kind, TargetID: "cloudflared", State: "running", StartedAt: time.Now().UTC(), RequestHash: digest(append([]byte(kind+"\x00cloudflared\x00"), b...)), KeyHash: digest([]byte(kind + "\x00" + key))}
	if err := s.WriteJSON("tasks/"+id+".json", task); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.RecordInstallRecovery(id, "succeeded", map[string]any{"recoveredAfterInterruption": true}, ""); err != nil {
		t.Fatal(err)
	}
	again, err := m.Start(kind, "cloudflared", key, params, func(context.Context, *Run) (map[string]any, error) {
		t.Error("idempotent recovery reran install")
		return nil, nil
	})
	if err != nil || again.ID != id || again.State != "succeeded" {
		t.Fatal(again, err)
	}
	if err := m.RecordInstallRecovery(id, "partial", nil, ""); err == nil {
		t.Fatal("rewrote succeeded task")
	}
	entered := make(chan struct{})
	live, err := m.Start(kind, "cloudflared", "other-key", nil, func(ctx context.Context, _ *Run) (map[string]any, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if err := m.RecordInstallRecovery(live.ID, "succeeded", nil, ""); err == nil {
		t.Fatal("rewrote live task")
	}
}

func TestInstallRecoveryPersistenceFailureAndKindBoundary(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := "0123456789abcdef01234567"
	path := "tasks/" + id + ".json"
	if err := s.WriteJSON(path, Task{ID: id, Kind: "tunnel.create", State: "running"}); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RecordInstallRecovery(id, "failed", nil, ""); err == nil {
		t.Fatal("accepted unrelated task")
	}
	m.Close()
	if err := s.WriteJSON(path, Task{ID: id, Kind: "cloudflared.install", State: "running"}); err != nil {
		t.Fatal(err)
	}
	m, err = Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := s.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mkdir(path); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordInstallRecovery(id, "failed", nil, ""); err == nil {
		t.Fatal("persistence failure hidden")
	}
	current, _ := m.Get(id)
	if current.State != "interrupted" {
		t.Fatal("failed persistence changed memory")
	}
}

func TestDeleteCleanupPreservesIdempotencyAndPendingResultOnSaveFailure(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, kind, key := "0123456789abcdef01234567", "tunnel.delete", "fixture-delete"
	path := "tasks/" + id + ".json"
	requestHash := digest([]byte(kind + "\x00fixture\x00null"))
	if err := s.WriteJSON(path, Task{ID: id, Kind: kind, TargetID: "fixture", State: "partial", StartedAt: time.Now().UTC(), RequestHash: requestHash, KeyHash: digest([]byte(kind + "\x00" + key)), Result: map[string]any{"remoteDeleted": true, "cleanupPending": true}}); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := s.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mkdir(path); err != nil {
		t.Fatal(err)
	}
	if err := m.CompleteDeleteCleanup(id); err == nil {
		t.Fatal("cleanup save failure hidden")
	}
	current, _ := m.Get(id)
	if current.State != "partial" || current.Result["cleanupPending"] != true || current.Result["localCleaned"] == true {
		t.Fatalf("failed save changed the pending result: %+v", current)
	}
	if err := s.RemoveTree(path); err != nil {
		t.Fatal(err)
	}
	if err := m.CompleteDeleteCleanup(id); err != nil {
		t.Fatal(err)
	}
	again, err := m.Start(kind, "fixture", key, nil, func(context.Context, *Run) (map[string]any, error) {
		t.Error("resolved cleanup replayed deletion")
		return nil, nil
	})
	if err != nil || again.ID != id || again.State != "succeeded" || again.Result["cleanupPending"] == true {
		t.Fatalf("idempotency was not preserved: %+v %v", again, err)
	}
}
