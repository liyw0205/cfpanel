package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestIdempotencyConflictCancelAndPrivateURL(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ready := make(chan struct{})
	work := func(ctx context.Context, r *Run) (map[string]any, error) {
		r.AuthorizationURL("https://dash.cloudflare.com/argotunnel?secret=fixture")
		close(ready)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	task, err := m.Start("login", "account", "same", "params", work)
	if err != nil {
		t.Fatal(err)
	}
	<-ready
	if again, err := m.Start("login", "account", "same", "params", work); err != nil || again.ID != task.ID {
		t.Fatal("not idempotent", err)
	}
	if _, err := m.Start("login", "account", "same", "other", work); !errors.Is(err, ErrIdempotency) {
		t.Fatal(err)
	}
	if _, err := m.Start("login", "account", "different", "params", work); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path("tasks/" + task.ID + ".json"))
	if err != nil || strings.Contains(string(b), "secret=fixture") {
		t.Fatal("URL persisted", err)
	}
	if err := m.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		v, _ := m.Get(task.ID)
		if v.State == "cancelled" {
			if v.URL != "" {
				t.Fatal("URL retained")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("cancel did not finish")
}

func TestInterruptedRecovery(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := "0123456789abcdef01234567"
	if err := s.WriteJSON("tasks/"+id+".json", Task{ID: id, State: "running", CanCancel: true}); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	v, err := m.Get(id)
	if err != nil || v.State != "interrupted" || v.CanCancel {
		t.Fatal(v, err)
	}
}

func TestAfterSuccessCleanupRunsAfterDurableSuccessOnly(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, failCleanup := range []bool{false, true} {
		called := make(chan struct{})
		task, err := m.Start("tunnel.create", "fixture", "", map[string]bool{"fail": failCleanup}, func(_ context.Context, run *Run) (map[string]any, error) {
			run.AfterSuccess(func() error {
				data, err := os.ReadFile(s.Path("tasks/" + run.ID() + ".json"))
				if err != nil || !strings.Contains(string(data), `"state": "succeeded"`) {
					t.Error("cleanup ran before durable task success", err)
				}
				close(called)
				if failCleanup {
					return errors.New("fixture cleanup failure")
				}
				return nil
			})
			return map[string]any{"ok": true}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-called:
		case <-time.After(time.Second):
			t.Fatal("success cleanup did not run")
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			current, _ := m.Get(task.ID)
			want := "succeeded"
			if failCleanup {
				want = "partial"
			}
			if current.State == want {
				if failCleanup && current.Result["cleanupPending"] != true {
					t.Fatal("cleanup failure not surfaced")
				}
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	failedCallback := false
	task, err := m.Start("tunnel.create", "fixture", "", "partial", func(_ context.Context, run *Run) (map[string]any, error) {
		run.AfterSuccess(func() error { failedCallback = true; return nil })
		return nil, Partial(errors.New("fixture partial"), map[string]any{"partial": true})
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, _ := m.Get(task.ID)
		if current.State == "partial" {
			if failedCallback {
				t.Fatal("cleanup ran for partial task")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("partial task did not finish")
}

func TestAfterTerminalCleanupWaitsForDurableFailure(t *testing.T) {
	for _, tc := range []struct {
		name, want             string
		failWrite, failCleanup bool
	}{
		{name: "durable failure", want: "failed"},
		{name: "cleanup failure", failCleanup: true, want: "partial"},
		{name: "task write failure", failWrite: true, want: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m, err := Open(s)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			workDone := make(chan struct{})
			task, err := m.Start("tunnel.migrate", "fixture", "", nil, func(_ context.Context, run *Run) (map[string]any, error) {
				defer close(workDone)
				run.AfterTerminal(func() error {
					var disk Task
					if err := s.ReadJSON("tasks/"+run.ID()+".json", &disk); err != nil || disk.State != "failed" {
						t.Errorf("cleanup preceded durable failure: %+v %v", disk, err)
					}
					called = true
					if tc.failCleanup {
						return errors.New("fixture cleanup failure")
					}
					return nil
				})
				if tc.failWrite {
					if err := os.Rename(s.Path("tasks"), s.Path("tasks.saved")); err != nil {
						return nil, err
					}
					if err := os.Symlink(s.Path("tasks.saved"), s.Path("tasks")); err != nil {
						return nil, err
					}
				}
				return map[string]any{"rolledBack": true}, errors.New("fixture migration failure")
			})
			if err != nil {
				t.Fatal(err)
			}
			<-workDone
			m.Close()
			result, err := m.Get(task.ID)
			if err != nil || result.State != tc.want || called == tc.failWrite {
				t.Fatalf("terminal cleanup result=%+v called=%v err=%v", result, called, err)
			}
			if tc.failCleanup && result.Result["cleanupPending"] != true {
				t.Fatal("cleanup failure was not visible")
			}
		})
	}
}

func TestBinaryDownloadResourceBoundaries(t *testing.T) {
	for _, kind := range []string{"tunnel.create", "tunnel.create.recover", "tunnel.delete", "tunnel.dns", "tunnel.credentials", "cloudflare.login", "cloudflare.clear", "cloudflare.refresh"} {
		if !resourceConflict("cloudflared.install", kind) || !resourceConflict(kind, "cloudflared.install") {
			t.Fatalf("binary update did not protect CLI operation %s", kind)
		}
	}
	for _, kind := range []string{"tunnel.start", "tunnel.stop", "tunnel.restart", "tunnel.configure", "tunnel.autostart"} {
		if resourceConflict("cloudflared.install", kind) || resourceConflict(kind, "cloudflared.install") {
			t.Fatalf("download unnecessarily blocked runtime operation %s", kind)
		}
	}
}

func TestCreationRecoveryResourceBoundaries(t *testing.T) {
	for _, kind := range []string{"cloudflared.install", "cloudflare.login", "cloudflare.refresh", "tunnel.create", "tunnel.delete", "tunnel.dns", "tunnel.start", "tunnel.stop", "tunnel.restart", "tunnel.configure", "tunnel.autostart", "tunnel.create.recover"} {
		if !resourceConflict("tunnel.create.recover", kind) || !resourceConflict(kind, "tunnel.create.recover") {
			t.Fatalf("creation recovery did not protect operation %s", kind)
		}
	}
}

func TestReplayAcceptedRecoveryBeforeMutableStateChecks(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	params := map[string]string{"taskId": "original"}
	work := func(ctx context.Context, _ *Run) (map[string]any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	original, err := m.Start("tunnel.create.recover", "target", "stable", params, work)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := m.Replay(original.Kind, original.TargetID, "", params); found || err != nil {
		t.Fatal("empty key replayed a request", err)
	}
	if repeated, found, err := m.Replay(original.Kind, original.TargetID, "stable", params); err != nil || !found || repeated.ID != original.ID || repeated.KeyHash != "" || repeated.RequestHash != "" {
		t.Fatal("accepted recovery was not replayed safely", repeated, found, err)
	}
	if _, _, err := m.Replay(original.Kind, "other-target", "stable", params); !errors.Is(err, ErrIdempotency) {
		t.Fatal("reused recovery key accepted a different target", err)
	}
	if _, _, err := m.Replay(original.Kind, original.TargetID, strings.Repeat("a", 129), params); !errors.Is(err, ErrIdempotency) {
		t.Fatal("oversized recovery key accepted", err)
	}
	if err := m.Cancel(original.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		task, _ := m.Get(original.ID)
		if !active(task.State) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("accepted recovery did not finish cancellation")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Start("cloudflare.refresh", "cloudflare", "", nil, work); err != nil {
		t.Fatal(err)
	}
	for range 32 {
		if task, err := m.Start(original.Kind, original.TargetID, "stable", params, work); err != nil || task.ID != original.ID {
			t.Fatal("accepted key was not replayed before conflicting activity", task, err)
		}
	}
}

func TestTaskRetentionPreservesRecoveryReferences(t *testing.T) {
	for _, tc := range []struct {
		name string
		task Task
	}{
		{name: "interrupted-create", task: Task{Kind: "tunnel.create", State: "interrupted"}},
		{name: "partial-create", task: Task{Kind: "tunnel.create", State: "partial"}},
		{name: "interrupted-install", task: Task{Kind: "cloudflared.install", State: "interrupted"}},
		{name: "failed-install-needs-recovery", task: Task{Kind: "cloudflared.install", State: "failed", Result: map[string]any{"recoveryRequired": true}}},
		{name: "pending-cleanup", task: Task{Kind: "tunnel.create", State: "partial", Result: map[string]any{"cleanupPending": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m, err := Open(s)
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			old := time.Now().UTC().Add(-8 * 24 * time.Hour)
			for i := 0; i < 255; i++ {
				id := fmt.Sprintf("%024x", i+1)
				m.items[id] = Task{ID: id, Kind: "tunnel.start", State: "succeeded", StartedAt: old}
			}
			tc.task.ID, tc.task.StartedAt = "abcdef0123456789abcdef01", old
			m.items[tc.task.ID] = tc.task
			if err := m.save(tc.task); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Start("fixture", "fixture", "", nil, func(_ context.Context, _ *Run) (map[string]any, error) { return nil, nil }); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Get(tc.task.ID); err != nil {
				t.Fatal("task recovery reference pruned from memory", err)
			}
			if _, err := os.Stat(s.Path("tasks/" + tc.task.ID + ".json")); err != nil {
				t.Fatal("task recovery reference pruned from disk", err)
			}
		})
	}
}
