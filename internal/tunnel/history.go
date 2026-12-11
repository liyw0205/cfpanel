package tunnel

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const HistoryLimit = 10
const HistoryFileLimit = 1 << 20

func (m *Manager) SetMaintenanceSchemaUpgrade(upgrade func() error) {
	m.maintenanceSchemaUpgrade = upgrade
}

type Configuration struct {
	Routing
	Protocol    string `json:"protocol"`
	DisplayName string `json:"displayName"`
}

type ConfigurationSnapshot struct {
	ID            string        `json:"id"`
	Revision      int64         `json:"revision"`
	CreatedAt     time.Time     `json:"createdAt"`
	Reason        string        `json:"reason"`
	Configuration Configuration `json:"configuration"`
}

type configurationHistory struct {
	Schema   int                     `json:"schema"`
	TunnelID string                  `json:"tunnelId"`
	Items    []ConfigurationSnapshot `json:"items"`
}

type ConfigurationChange struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

func stateConfiguration(state State) (Configuration, error) {
	routing, err := stateRouting(state)
	return Configuration{Routing: routing, Protocol: state.Protocol, DisplayName: state.DisplayName}, err
}

func validateConfiguration(c Configuration) error {
	if _, err := normalizeRouting(c.Routing); err != nil {
		return err
	}
	if !validProtocol(c.Protocol) || len(c.DisplayName) > 128 || !safeDisplayName(c.DisplayName) {
		return ErrInvalidInput
	}
	return nil
}

func ConfigurationDiff(before, after Configuration) []ConfigurationChange {
	left, right := map[string]any{}, map[string]any{}
	l, _ := json.Marshal(before)
	r, _ := json.Marshal(after)
	_ = json.Unmarshal(l, &left)
	_ = json.Unmarshal(r, &right)
	changes := []ConfigurationChange{}
	for _, field := range []string{"displayName", "protocol", "configMode", "originUrl", "originRequest", "ingress"} {
		if !reflect.DeepEqual(left[field], right[field]) {
			changes = append(changes, ConfigurationChange{field, left[field], right[field]})
		}
	}
	return changes
}

func ParseConfigurationHistory(data []byte, id string) ([]ConfigurationSnapshot, error) {
	var history configurationHistory
	if len(data) == 0 || len(data) > HistoryFileLimit || json.Unmarshal(data, &history) != nil || history.Schema != 1 || history.TunnelID != id || len(history.Items) > HistoryLimit {
		return nil, ErrInvalidInput
	}
	seen := map[string]bool{}
	for _, item := range history.Items {
		if len(item.ID) != 24 || !ruleIDPattern.MatchString(item.ID) || seen[item.ID] || item.Revision < 1 || item.CreatedAt.IsZero() || len(item.Reason) > 64 || validateConfiguration(item.Configuration) != nil {
			return nil, ErrInvalidInput
		}
		seen[item.ID] = true
	}
	return history.Items, nil
}

func (m *Manager) history(id string) ([]ConfigurationSnapshot, error) {
	data, err := m.store.Read(filepath.Join("tunnels", id, "history.json"), HistoryFileLimit)
	if errors.Is(err, os.ErrNotExist) {
		return []ConfigurationSnapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseConfigurationHistory(data, id)
}

func (m *Manager) ConfigurationHistory(id string) ([]ConfigurationSnapshot, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if _, err := m.Get(id); err != nil {
		return nil, err
	}
	return m.history(id)
}

func (m *Manager) PreviewConfigurationHistory(id, snapshotID string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != revision {
		return nil, config.ErrRevision
	}
	items, err := m.history(id)
	if err != nil {
		return nil, err
	}
	current, err := stateConfiguration(state)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID == snapshotID {
			return map[string]any{"snapshot": item, "revision": revision, "changes": ConfigurationDiff(current, item.Configuration)}, nil
		}
	}
	return nil, os.ErrNotExist
}

// All local files are restored if any write fails, including the pre-change history.
func (m *Manager) saveConfiguration(previous, next State, reason string, credentials []byte) error {
	if m.maintenanceSchemaUpgrade != nil {
		if err := m.maintenanceSchemaUpgrade(); err != nil {
			return err
		}
	}
	items, err := m.history(next.ID)
	if err != nil {
		return err
	}
	old, err := stateConfiguration(previous)
	if err != nil && previous.Ownership == "managed" {
		return err
	}
	if previous.Ownership == "managed" {
		items = append([]ConfigurationSnapshot{{ID: store.Secret()[:24], Revision: previous.Revision, CreatedAt: time.Now().UTC(), Reason: reason, Configuration: old}}, items...)
		if len(items) > HistoryLimit {
			items = items[:HistoryLimit]
		}
	}
	routing, err := stateRouting(next)
	if err != nil {
		return err
	}
	configData, err := m.configYAMLFor(next.ID, next.Protocol, routing)
	if err != nil {
		return err
	}
	next.UpdatedAt = time.Now().UTC()
	stateData, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if len(stateData)+1 > RoutingLimit {
		return ErrInvalidInput
	}
	historyData, err := json.Marshal(configurationHistory{1, next.ID, items})
	if err != nil || len(historyData) > HistoryFileLimit {
		return ErrInvalidInput
	}
	base := filepath.Join("tunnels", next.ID)
	paths := []string{filepath.Join(base, "history.json"), filepath.Join(base, "config.yml"), filepath.Join(base, "state.json")}
	values := [][]byte{historyData, configData, append(stateData, '\n')}
	if credentials != nil {
		paths = append(paths, filepath.Join(base, "credentials.json"))
		values = append(values, credentials)
	}
	return m.writeConfigurationFiles(paths, values)
}

func (m *Manager) writeConfigurationFiles(paths []string, values [][]byte) error {
	previous := make([][]byte, len(paths))
	existed := make([]bool, len(paths))
	for i, path := range paths {
		data, err := m.store.Read(path, HistoryFileLimit)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		previous[i], existed[i] = data, err == nil
	}
	for i, path := range paths {
		if err := m.store.Write(path, values[i]); err != nil {
			var restoreErrors []error
			for j := i; j >= 0; j-- {
				var restoreErr error
				if existed[j] {
					restoreErr = m.store.Write(paths[j], previous[j])
				} else {
					restoreErr = m.store.Remove(paths[j])
				}
				if restoreErr != nil {
					restoreErrors = append(restoreErrors, restoreErr)
				}
			}
			if len(restoreErrors) > 0 {
				return errors.New("configuration save and rollback failed; inspect local tunnel files")
			}
			return err
		}
	}
	return nil
}

func (m *Manager) SaveConfigurationSnapshot(run *tasks.Run, id string, revision int64) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != revision {
		return nil, config.ErrRevision
	}
	if state.Ownership != "managed" || state.ConfigSource == "cloudflare" {
		return nil, ErrNotManaged
	}
	if err := run.Phase("saving_configuration_snapshot", false); err != nil {
		return nil, err
	}
	if err := m.saveConfiguration(state, state, "manual", nil); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "revision": revision, "snapshotSaved": true}, nil
}
