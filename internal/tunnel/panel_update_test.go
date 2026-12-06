package tunnel

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPanelUpdateSnapshotsAndRestoresProcessTunnelRegardlessOfAutoStart(t *testing.T) {
	f := newFixture(t)
	created := createFixture(t, f, defaultInput())
	requireSuccess(t, created)
	started := workTask(t, f, "tunnel.start", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Start(ctx, run, testID, 1)
	})
	requireSuccess(t, started)
	requireSuccess(t, workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.Patch(ctx, run, testID, Patch{Revision: 1, OriginURL: "http://localhost:9090/pending", Protocol: "http2", DisplayName: "pending alias"})
	}))

	snapshots, err := f.manager.PanelUpdateSnapshot()
	if err != nil || len(snapshots) != 1 || snapshots[0].ID != testID {
		t.Fatalf("panel update runtime snapshot: %+v %v", snapshots, err)
	}
	state, err := readState(f.store, testID)
	if err != nil || state.AutoStart {
		t.Fatalf("fixture should exercise a manually started tunnel: %+v %v", state, err)
	}
	name := filepath.Join("tunnels", testID, "state.json")
	before, err := f.store.Read(name, 1<<20)
	if err != nil || !state.RestartRequired || state.DisplayName != "pending alias" {
		t.Fatalf("pending state fixture: %+v %v", state, err)
	}
	if err := f.manager.Close(); err != nil {
		t.Fatal(err)
	}
	if after, err := f.store.Read(name, 1<<20); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("normal close changed persistent tunnel settings: %v", err)
	}
	manager, err := New(f.store, f.manager.account, f.manager.binary, f.manager.config)
	if err != nil {
		t.Fatal(err)
	}
	f.manager = manager
	updateID := "0123456789abcdef01234567"
	if err := manager.RestorePanelUpdate(context.Background(), updateID, snapshots); err != nil {
		t.Fatal(err)
	}
	item, err := manager.Get(testID)
	if err != nil || item.RuntimeState != "running" || item.AutoStart || !item.RestartRequired {
		t.Fatalf("panel update failed to restore explicit run intent: %+v %v", item, err)
	}
	if err := manager.CompletePanelUpdateRestore(updateID); err != nil {
		t.Fatal(err)
	}
	if after, err := f.store.Read(name, 1<<20); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("snapshot restore changed persistent tunnel settings: %v", err)
	}
	if _, err := os.Stat(f.store.Path(panelRuntimeJournal)); !os.IsNotExist(err) {
		t.Fatalf("runtime journal was not cleared after verified restore: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if manager.runtime.Active(testID) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("restored process exited unexpectedly")
}
