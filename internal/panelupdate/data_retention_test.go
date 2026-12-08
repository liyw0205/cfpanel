package panelupdate

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestUpdateAutomaticallyArchivesOldDataBackups(t *testing.T) {
	dir, id, _, _ := dataHelperFixture(t)
	s := &store.Store{Dir: dir}
	var history []State
	for i := 0; i < maxDataVersions; i++ {
		old := fmt.Sprintf("%024x", i+1)
		if err := s.Write(dataBackupPath(old, 0), []byte("private backup")); err != nil {
			t.Fatal(err)
		}
		history = append(history, State{ID: old, Phase: "succeeded", StartedAt: time.Unix(int64(i), 0)})
	}
	if err := s.WriteJSON(historyPath, history); err != nil {
		t.Fatal(err)
	}
	plan, err := readPlanForTarget(dir, id, "linux-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := captureData(s, plan); err != nil {
		t.Fatalf("eighth old backup blocked next update: %v", err)
	}
	if _, err := s.Stat(dataRoot(history[0].ID)); !os.IsNotExist(err) {
		t.Fatalf("old backup still counted: %v", err)
	}
	data, err := s.Read("updates/cfpanel/archive/"+history[0].ID+"/data/0000", 100)
	if err != nil || string(data) != "private backup" {
		t.Fatalf("archive lost data: %q %v", data, err)
	}
}

func TestArchiveProtectsLatestJournalRuntimeAndUnknownBackups(t *testing.T) {
	dir, _, _, _ := dataHelperFixture(t)
	s := &store.Store{Dir: dir}
	var history []State
	for i := 0; i < maxDataVersions; i++ {
		id := fmt.Sprintf("%024x", i+1)
		if err := s.Write(dataBackupPath(id, 0), []byte("backup")); err != nil {
			t.Fatal(err)
		}
		history = append(history, State{ID: id, Phase: "succeeded", StartedAt: time.Unix(int64(i), 0)})
	}
	if err := s.WriteJSON(historyPath, history); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON(statePath, history[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteJSON("updates/cfpanel/runtime.json", map[string]string{"updateId": history[1].ID}); err != nil {
		t.Fatal(err)
	}
	if count, err := ArchiveUpdateBackups(dir); err != nil || count != 1 {
		t.Fatalf("archive: %d %v", count, err)
	}
	for _, id := range []string{history[0].ID, history[1].ID} {
		if _, err := s.Stat(dataRoot(id)); err != nil {
			t.Fatalf("protected backup moved: %s %v", id, err)
		}
	}
	if _, err := s.Stat(dataRoot(history[2].ID)); !os.IsNotExist(err) {
		t.Fatalf("oldest eligible backup not archived: %v", err)
	}
	if count, err := ArchiveUpdateBackups(dir); err != nil || count != 0 {
		t.Fatalf("archive was not idempotent: %d %v", count, err)
	}
	if err := s.WriteJSON(statePath, State{ID: history[0].ID, Phase: "rollback"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveUpdateBackups(dir); err == nil {
		t.Fatal("pending rollback allowed maintenance")
	}
}
