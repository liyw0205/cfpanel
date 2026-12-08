package panelupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/liyw0205/cfpanel/internal/store"
)

// ArchiveUpdateBackups works without opening/migrating application configuration,
// so a current Release can unblock an older updater while retaining its binary.
func ArchiveUpdateBackups(dir string) (int, error) {
	s, err := store.Open(dir)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	var state State
	if err := s.ReadJSON(statePath, &state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if state.Phase != "" && state.Phase != "idle" && !terminalBackupState(state) {
		return 0, errors.New("finish pending CFPanel update recovery before archiving backups")
	}
	return archiveDataBackups(s, state.ID)
}

func terminalBackupState(state State) bool {
	return !state.RecoveryPending && (state.Phase == "succeeded" || state.Phase == "rolled_back" || state.Phase == "failed")
}

func archiveDataBackups(s *store.Store, protected string) (int, error) {
	entries, err := boundedEntries(s, "updates/cfpanel")
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var state State
	if err := s.ReadJSON(statePath, &state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	var history []State
	if err := s.ReadJSON(historyPath, &history); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	states := map[string]State{}
	for _, item := range history {
		states[item.ID] = item
	}
	states[state.ID] = state
	var runtime struct {
		UpdateID string `json:"updateId"`
	}
	if err := s.ReadJSON("updates/cfpanel/runtime.json", &runtime); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	count := 0
	var candidates []State
	for _, entry := range entries {
		id := entry.Name()
		if !updateIDPattern.MatchString(id) {
			continue
		}
		info, err := s.Stat(dataRoot(id))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return 0, errors.New("unsafe previous CFPanel data backup")
		}
		count++
		item, known := states[id]
		if known && terminalBackupState(item) && id != protected && id != state.ID && id != runtime.UpdateID {
			candidates = append(candidates, item)
		}
	}
	needed := count - (maxDataVersions - 1)
	if needed <= 0 {
		return 0, nil
	}
	if len(candidates) < needed {
		return 0, errors.New("CFPanel data backup storage is full; no safely completed old backups can be archived")
	}
	slices.SortFunc(candidates, func(a, b State) int { return a.StartedAt.Compare(b.StartedAt) })
	for i, item := range candidates[:needed] {
		destination := filepath.Join("updates", "cfpanel", "archive", item.ID)
		if _, err := s.Stat(filepath.Join(destination, "data")); !errors.Is(err, os.ErrNotExist) {
			return i, fmt.Errorf("existing or unsafe archived backup: %s", item.ID)
		}
		if _, err := s.Mkdir(destination); err != nil {
			return i, err
		}
		if err := os.Rename(s.Path(dataRoot(item.ID)), s.Path(filepath.Join(destination, "data"))); err != nil {
			return i, err
		}
		if err := store.SyncDirectory(s.Path(destination)); err != nil {
			return i + 1, err
		}
		if err := store.SyncDirectory(s.Path(filepath.Dir(dataRoot(item.ID)))); err != nil {
			return i + 1, err
		}
	}
	return needed, nil
}
