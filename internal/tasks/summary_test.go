package tasks

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSummaryCountsAllRetainedTasksAndBoundsRecent(t *testing.T) {
	m := &Manager{items: map[string]Task{}}
	if got := m.Summary(); got.Total != 0 || got.Active != 0 || got.Recent == nil || len(got.Recent) != 0 {
		t.Fatalf("empty summary: %+v", got)
	}
	base := time.Now().UTC()
	const secret = "fixture-summary-secret"
	states := []string{"queued", "running", "waiting_user", "cancelling", "interrupted", "partial", "failed", "cancelled"}
	for i := range 128 {
		started := base.Add(time.Duration(i) * time.Second)
		finished := started.Add(time.Second)
		id := fmt.Sprintf("%024x", i)
		state := "succeeded"
		if i < len(states) {
			state = states[i]
		}
		m.items[id] = Task{ID: id, Kind: "fixture", TargetID: "fixture-target", State: state, Phase: "complete", StartedAt: started, ChangedAt: finished, FinishedAt: &finished, DeadlineAt: &finished, Error: secret, Result: map[string]any{"credential": secret}, URL: secret, KeyHash: secret, RequestHash: secret}
	}
	got := m.Summary()
	if got.Total != 128 || got.Active != 4 || len(got.Recent) != 5 {
		t.Fatalf("summary counts truncated or incorrect: %+v", got)
	}
	for i, item := range got.Recent {
		id := fmt.Sprintf("%024x", 127-i)
		original := m.items[id]
		if item.ID != id || item.Kind != original.Kind || item.TargetID != original.TargetID || item.State != original.State || item.Phase != original.Phase || !item.StartedAt.Equal(original.StartedAt) || !item.ChangedAt.Equal(original.ChangedAt) || item.FinishedAt == nil || !item.FinishedAt.Equal(*original.FinishedAt) || item.DeadlineAt == nil || !item.DeadlineAt.Equal(*original.DeadlineAt) {
			t.Fatalf("incorrect recent task: %+v", item)
		}
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatal("summary leaked private task fields")
	}
	first := m.items[got.Recent[0].ID]
	*got.Recent[0].FinishedAt = time.Time{}
	*got.Recent[0].DeadlineAt = time.Time{}
	if first.FinishedAt.IsZero() || first.DeadlineAt.IsZero() {
		t.Fatal("summary exposes mutable manager timestamps")
	}
}

func TestSummaryRecentOrderIsStableForEqualTimes(t *testing.T) {
	m := &Manager{items: map[string]Task{}}
	started := time.Now().UTC()
	for i := range 10 {
		id := fmt.Sprintf("%024x", i)
		m.items[id] = Task{ID: id, State: "succeeded", StartedAt: started}
	}
	for range 10 {
		got := m.Summary()
		for i, task := range got.Recent {
			if task.ID != fmt.Sprintf("%024x", i) {
				t.Fatalf("unstable order for equal timestamps: %+v", got.Recent)
			}
		}
	}
}
