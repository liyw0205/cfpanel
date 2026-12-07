package panelupdate

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestHistoryRetainsLegacyResultAcrossInstallAndRestart(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC().Add(-time.Hour)
	old := State{ID: "old-update", Phase: "rolled_back", Version: "v0.9.0", Error: "health check failed", StartedAt: now, ChangedAt: now, FinishedAt: &now, Bytes: 123, Total: 123}
	if err := s.WriteJSON(statePath, old); err != nil {
		t.Fatal(err)
	}
	m, err := Open(s, "v0.8.0")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	items, err := m.History()
	if err != nil || !reflect.DeepEqual(items, []State{old}) || !reflect.DeepEqual(m.State(), old) {
		t.Fatalf("legacy result missing or changed: %+v, %v", items, err)
	}
	m.target = "linux-arm64"
	m.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline fixture") })
	next, err := m.Install("v0.10.0", "direct")
	if err != nil {
		t.Fatal(err)
	}
	m.wg.Wait()
	items, err = m.History()
	if err != nil || len(items) != 2 || items[0].ID != next.ID || items[0].Phase != "failed" || !reflect.DeepEqual(items[1], old) {
		t.Fatalf("previous update lost after install: %+v, %v", items, err)
	}
	reopened, err := Open(s, "v0.8.0")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, err := reopened.History()
	if err != nil || !reflect.DeepEqual(items, after) {
		t.Fatalf("history lost across restart: %+v, %v", after, err)
	}
}

func TestHistoryIsBoundedAndCurrentResultWins(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s, "v0.9.0")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	items, err := m.History()
	if err != nil || items == nil || len(items) != 0 {
		t.Fatalf("new installation history: %+v, %v", items, err)
	}
	now := time.Now().UTC()
	archive := make([]State, 60)
	for i := range archive {
		archive[i] = State{ID: fmt.Sprintf("update-%d", i), Phase: "failed", StartedAt: now.Add(-time.Duration(i) * time.Hour)}
	}
	if err := s.WriteJSON(historyPath, archive); err != nil {
		t.Fatal(err)
	}
	m.state = archive[0]
	m.state.Phase = "rolled_back"
	items, err = m.History()
	if err != nil || len(items) != 50 || items[0].Phase != "rolled_back" || items[49].ID != "update-49" {
		t.Fatalf("bounded current history: %+v, %v", items, err)
	}
	m.state.Phase, m.recovering = "interrupted", true
	items, err = m.History()
	if err != nil || !items[0].RecoveryPending || !m.State().RecoveryPending || !m.Busy() {
		t.Fatalf("pending recovery must remain distinguishable: %+v, %v", items, err)
	}
}

func TestHistoryFailureDoesNotOverwritePreviousUpdate(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := Open(s, "v0.9.0")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.target = "linux-arm64"
	m.state = State{ID: "old-update", Phase: "failed", Error: "original failure"}
	if err := m.persistLocked(); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON(historyPath, "invalid history"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install("v0.10.0", "direct"); err == nil {
		t.Fatal("started update after history could not be preserved")
	}
	var persisted State
	if err := s.ReadJSON(statePath, &persisted); err != nil || !reflect.DeepEqual(persisted, m.State()) || persisted.Error != "original failure" {
		t.Fatalf("previous result changed: %+v, %v", persisted, err)
	}
}
