package panelupdate

import (
	"errors"
	"os"
	"sort"
)

const historyPath = "updates/cfpanel/history.json"
const historyLimit = 50

// History includes the live state so helper-written results from older versions
// remain visible without changing the update recovery journal.
func (m *Manager) History() ([]State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.historyLocked()
}

func (m *Manager) historyLocked() ([]State, error) {
	var archived []State
	if err := m.store.ReadJSON(historyPath, &archived); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	items := make([]State, 0, len(archived)+1)
	seen := make(map[string]bool)
	current := m.state
	current.RecoveryPending = m.recovering
	for _, state := range append([]State{current}, archived...) {
		if state.ID == "" || state.Phase == "" || state.Phase == "idle" || seen[state.ID] {
			continue
		}
		seen[state.ID] = true
		items = append(items, state)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].StartedAt.After(items[j].StartedAt) })
	if len(items) > historyLimit {
		items = items[:historyLimit]
	}
	return items, nil
}

func (m *Manager) archiveStateLocked() error {
	if m.state.ID == "" || m.state.Phase == "" || m.state.Phase == "idle" {
		return nil
	}
	items, err := m.historyLocked()
	if err != nil {
		return err
	}
	return m.store.WriteJSON(historyPath, items)
}
