package tasks

import (
	"sort"
	"time"
)

type RecentTask struct {
	ID         string     `json:"taskId"`
	Kind       string     `json:"kind"`
	TargetID   string     `json:"targetId"`
	State      string     `json:"state"`
	Phase      string     `json:"phase"`
	StartedAt  time.Time  `json:"startedAt"`
	ChangedAt  time.Time  `json:"changedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	DeadlineAt *time.Time `json:"deadlineAt,omitempty"`
}

type Summary struct {
	Total  int          `json:"total"`
	Active int          `json:"active"`
	Recent []RecentTask `json:"recent"`
}

func (m *Manager) Summary() Summary {
	m.mu.Lock()
	defer m.mu.Unlock()
	const recentLimit = 5
	out := Summary{Total: len(m.items), Recent: make([]RecentTask, 0, recentLimit+1)}
	for _, task := range m.items {
		if active(task.State) {
			out.Active++
		}
		index := sort.Search(len(out.Recent), func(i int) bool {
			recent := out.Recent[i]
			return task.StartedAt.After(recent.StartedAt) || task.StartedAt.Equal(recent.StartedAt) && task.ID < recent.ID
		})
		if index >= recentLimit {
			continue
		}
		item := RecentTask{ID: task.ID, Kind: task.Kind, TargetID: task.TargetID, State: task.State, Phase: task.Phase, StartedAt: task.StartedAt, ChangedAt: task.ChangedAt}
		if task.FinishedAt != nil {
			finished := *task.FinishedAt
			item.FinishedAt = &finished
		}
		if task.DeadlineAt != nil {
			deadline := *task.DeadlineAt
			item.DeadlineAt = &deadline
		}
		out.Recent = append(out.Recent, RecentTask{})
		copy(out.Recent[index+1:], out.Recent[index:])
		out.Recent[index] = item
		if len(out.Recent) > recentLimit {
			out.Recent = out.Recent[:recentLimit]
		}
	}
	return out
}
