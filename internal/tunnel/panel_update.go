package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

const panelRuntimeJournal = "updates/cfpanel/runtime.json"

type PanelRuntimeSnapshot struct {
	ID            string `json:"id"`
	Binary        string `json:"binary"`
	Configuration []byte `json:"configuration"`
}

type panelRuntimeRecord struct {
	Schema  int                    `json:"schema"`
	DataDir string                 `json:"dataDir"`
	Update  string                 `json:"updateId"`
	Running []PanelRuntimeSnapshot `json:"running"`
}

func (m *Manager) PanelUpdateSnapshot() ([]PanelRuntimeSnapshot, error) {
	if m.config().Runtime.Mode == "systemd" {
		if len(m.runtime.running(m.binary.Binary())) != 0 {
			return nil, errors.New("process tunnel is active while systemd mode is configured")
		}
		for _, item := range m.List() {
			if item.Ownership == "managed" && item.RuntimeMode != "systemd" {
				return nil, errors.New("managed tunnel runtime does not match the configured systemd mode")
			}
		}
		return []PanelRuntimeSnapshot{}, nil
	}
	if m.config().Runtime.Mode != "process" {
		return nil, errors.New("unsupported tunnel runtime mode")
	}
	running := m.runtime.running(m.binary.Binary())
	result := make([]PanelRuntimeSnapshot, 0, len(running))
	for _, item := range running {
		state, err := readState(m.store, item.ID)
		if err != nil || state.Ownership != "managed" || state.RuntimeMode != "process" || !credentialMatchesFile(m.store, item.ID) || m.localConfigState(state) != "valid" {
			return nil, fmt.Errorf("cannot snapshot process tunnel %s", item.ID)
		}
		var saved struct {
			Tunnel      string `json:"tunnel"`
			Credentials string `json:"credentials-file"`
			URL         string `json:"url"`
			Protocol    string `json:"protocol"`
		}
		if len(item.Configuration) == 0 || len(item.Configuration) > 64<<10 || json.Unmarshal(item.Configuration, &saved) != nil || saved.Tunnel != item.ID || saved.Credentials != m.store.Path(filepath.Join("tunnels", item.ID, "credentials.json")) || !config.ValidOrigin(saved.URL) || !validProtocol(saved.Protocol) || string(item.Configuration) != string(m.configYAML(item.ID, saved.URL, saved.Protocol)) {
			return nil, fmt.Errorf("invalid process tunnel snapshot %s", item.ID)
		}
		result = append(result, PanelRuntimeSnapshot{ID: item.ID, Binary: item.Binary, Configuration: slices.Clone(item.Configuration)})
	}
	return result, nil
}

func (m *Manager) RestorePanelUpdate(ctx context.Context, updateID string, snapshots []PanelRuntimeSnapshot) error {
	if len(updateID) != 24 || len(snapshots) > 256 {
		return errors.New("invalid panel update runtime identity")
	}
	record := panelRuntimeRecord{Schema: 1, DataDir: m.store.Dir, Update: updateID, Running: append([]PanelRuntimeSnapshot{}, snapshots...)}
	if err := m.store.WriteJSON(panelRuntimeJournal, record); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, item := range record.Running {
		if !validID(item.ID) || seen[item.ID] || item.Binary != m.binary.Binary() || len(item.Configuration) == 0 || len(item.Configuration) > 64<<10 {
			return errors.New("invalid panel update tunnel snapshot")
		}
		seen[item.ID] = true
		state, err := readState(m.store, item.ID)
		if err != nil || state.Ownership != "managed" || state.RuntimeMode != "process" || !credentialMatchesFile(m.store, item.ID) || m.localConfigState(state) != "valid" {
			return ErrNotReady
		}
		var saved struct {
			Tunnel      string `json:"tunnel"`
			Credentials string `json:"credentials-file"`
			URL         string `json:"url"`
			Protocol    string `json:"protocol"`
		}
		if err := json.Unmarshal(item.Configuration, &saved); err != nil || saved.Tunnel != item.ID || saved.Credentials != m.store.Path(filepath.Join("tunnels", item.ID, "credentials.json")) || !config.ValidOrigin(saved.URL) || !validProtocol(saved.Protocol) || string(item.Configuration) != string(m.configYAML(item.ID, saved.URL, saved.Protocol)) {
			return errors.New("unsafe panel update runtime configuration")
		}
	}
	for _, item := range record.Running {
		if err := m.startSnapshot(ctx, runningTunnel{Mode: "process", ID: item.ID, Binary: item.Binary, Configuration: item.Configuration}); err != nil {
			for _, started := range record.Running {
				if m.runtime.Active(started.ID) {
					_ = m.runtime.Stop(started.ID)
				}
			}
			return fmt.Errorf("restore process tunnel %s after panel update: %w", item.ID, err)
		}
	}
	return nil
}

func (m *Manager) CompletePanelUpdateRestore(updateID string) error {
	var record panelRuntimeRecord
	if err := m.store.ReadJSON(panelRuntimeJournal, &record); err != nil {
		return err
	}
	if record.Schema != 1 || record.DataDir != m.store.Dir || record.Update != updateID {
		return errors.New("panel update runtime journal identity mismatch")
	}
	if err := m.store.Remove(panelRuntimeJournal); err != nil {
		return err
	}
	return store.SyncDirectory(m.store.Path("updates/cfpanel"))
}

func (m *Manager) PendingPanelUpdate(id string) ([]PanelRuntimeSnapshot, bool, error) {
	var record panelRuntimeRecord
	if err := m.store.ReadJSON(panelRuntimeJournal, &record); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if record.Schema != 1 || record.DataDir != m.store.Dir || id != "" && record.Update != id {
		return nil, false, errors.New("panel update runtime journal identity mismatch")
	}
	return append([]PanelRuntimeSnapshot{}, record.Running...), true, nil
}
