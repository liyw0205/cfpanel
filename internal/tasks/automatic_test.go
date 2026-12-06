package tasks

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestAutomaticHistoryIsBoundedWithoutRemovingManualRecovery(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	for i := 1; i <= 25; i++ {
		id := fmt.Sprintf("%024x", i)
		if err := s.WriteJSON("tasks/"+id+".json", Task{ID: id, Kind: "cloudflare.refresh", Automatic: true, State: "succeeded", StartedAt: now.Add(-time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	manualID := fmt.Sprintf("%024x", 100)
	if err := s.WriteJSON("tasks/"+manualID+".json", Task{ID: manualID, Kind: "tunnel.create", State: "partial", StartedAt: now.Add(-48 * time.Hour), Result: map[string]any{"manualReview": true}}); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	task, err := m.StartAutomatic("cloudflare.refresh", "cloudflare", func(context.Context, *Run) (map[string]any, error) { return map[string]any{"readOnly": true}, nil })
	if err != nil || !task.Automatic {
		t.Fatal("automatic start", err)
	}
	if got := m.List(); len(got) != 21 {
		t.Fatalf("history length %d, want 20 automatic + manual", len(got))
	}
	if _, err := m.Get(manualID); err != nil {
		t.Fatal("manual recovery removed", err)
	}
	for i := 1; i <= 25; i++ {
		_, err := s.Read("tasks/"+fmt.Sprintf("%024x", i)+".json", 1<<20)
		if i <= 19 && err != nil || i > 19 && !os.IsNotExist(err) {
			t.Fatalf("history item %d: %v", i, err)
		}
	}
}
