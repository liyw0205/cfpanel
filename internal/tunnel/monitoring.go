package tunnel

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

const monitorInterval = 30 * time.Second
const monitorHistoryLimit = 120
const monitorTunnelLimit = 256

type TunnelEvent struct {
	ID        string    `json:"id"`
	TunnelID  string    `json:"tunnelId"`
	AccountID string    `json:"accountId"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
}

type TunnelMonitoring struct {
	Connectors   []cloudflared.TunnelConnector `json:"connectors"`
	CheckedAt    time.Time                     `json:"checkedAt"`
	Stale        bool                          `json:"stale"`
	Error        string                        `json:"error,omitempty"`
	Samples      []TrafficSample               `json:"samples"`
	MetricsError string                        `json:"metricsError,omitempty"`
	MetricsAt    time.Time                     `json:"metricsAt"`
}

type monitorEntry struct {
	AccountID string
	Result    TunnelMonitoring
	AttemptAt time.Time
	Busy      bool
	Last      metricValues
}

type observedRemote struct {
	AccountID string
	CheckedAt time.Time
	Connected bool
	Alerted   bool
	Failures  int
}

type monitoring struct {
	mu       sync.Mutex
	sampling sync.Mutex
	entries  map[string]*monitorEntry
	observed map[string]observedRemote
	events   []TunnelEvent
}

func newMonitoring(s *store.Store) *monitoring {
	mon := &monitoring{entries: map[string]*monitorEntry{}, observed: map[string]observedRemote{}}
	var items []TunnelEvent
	if s.ReadJSON("tunnel-events.json", &items) == nil && len(items) <= 100 {
		for _, item := range items {
			if validID(item.TunnelID) && len(item.ID) == 24 && (item.Kind == "disconnected" || item.Kind == "reconnected") && len(item.Name) <= 128 && !item.At.IsZero() {
				mon.events = append(mon.events, item)
			}
		}
	}
	return mon
}

func cloneMonitoring(v TunnelMonitoring) TunnelMonitoring {
	v.Connectors = slices.Clone(v.Connectors)
	for i := range v.Connectors {
		v.Connectors[i].Connections = slices.Clone(v.Connectors[i].Connections)
	}
	v.Samples = slices.Clone(v.Samples)
	return v
}

func (m *Manager) Monitoring(ctx context.Context, id string) (TunnelMonitoring, error) {
	item, err := m.Get(id)
	if err != nil {
		return TunnelMonitoring{}, err
	}
	mon := m.monitor
	mon.mu.Lock()
	entry := mon.entries[id]
	if entry == nil || entry.AccountID != item.AccountID {
		if len(mon.entries) >= monitorTunnelLimit {
			mon.mu.Unlock()
			return TunnelMonitoring{}, errors.New("tunnel monitoring cache is full")
		}
		entry = &monitorEntry{AccountID: item.AccountID, Result: TunnelMonitoring{Connectors: []cloudflared.TunnelConnector{}, Samples: []TrafficSample{}, Stale: true}}
		mon.entries[id] = entry
	}
	if entry.Busy || time.Since(entry.AttemptAt) < monitorInterval {
		result := cloneMonitoring(entry.Result)
		mon.mu.Unlock()
		return result, nil
	}
	entry.Busy = true
	entry.AttemptAt = time.Now()
	mon.mu.Unlock()
	account := m.accountFor(item.AccountID)
	var connectors []cloudflared.TunnelConnector
	if account == nil {
		err = errors.New("tunnel account is unavailable")
	} else {
		connectors, err = account.ReadTunnelConnectors(ctx, id)
	}
	mon.mu.Lock()
	entry.Busy = false
	if err != nil {
		entry.Result.Stale = true
		entry.Result.Error = err.Error()
	} else {
		entry.Result.Connectors = connectors
		entry.Result.CheckedAt = time.Now().UTC()
		entry.Result.Stale = false
		entry.Result.Error = ""
	}
	result := cloneMonitoring(entry.Result)
	mon.mu.Unlock()
	return result, nil
}

func (m *Manager) TunnelEvents() []TunnelEvent {
	m.monitor.mu.Lock()
	defer m.monitor.mu.Unlock()
	return append([]TunnelEvent{}, m.monitor.events...)
}

func (m *Manager) ObserveRemoteSnapshot(accountID string, snapshot cloudflared.RemoteSnapshot) {
	if snapshot.Error != "" || snapshot.CheckedAt.IsZero() || time.Since(snapshot.CheckedAt) > 2*time.Minute {
		return
	}
	if !m.maintenance.TryRLock() {
		return
	}
	defer m.maintenance.RUnlock()
	mon := m.monitor
	mon.mu.Lock()
	defer mon.mu.Unlock()
	for _, remote := range snapshot.Items {
		if remote.RemoteState != "connected" && remote.RemoteState != "disconnected" {
			continue
		}
		state, err := readState(m.store, remote.ID)
		if err != nil || state.Ownership != "managed" || stateAccountID(state) != accountID {
			continue
		}
		previous, exists := mon.observed[remote.ID]
		if !exists && len(mon.observed) >= monitorTunnelLimit {
			continue
		}
		if previous.AccountID != accountID {
			previous = observedRemote{AccountID: accountID}
			exists = false
		}
		if !snapshot.CheckedAt.After(previous.CheckedAt) {
			continue
		}
		previous.CheckedAt = snapshot.CheckedAt
		connected := remote.RemoteState == "connected"
		local, _ := m.runtime.State(remote.ID)
		if state.RuntimeMode == "systemd" {
			local = m.runtimeState(remote.ID)
		}
		// Explicit stop/start and failed list reads are not disconnect incidents.
		if local != "running" && local != "backoff" && local != "failed" {
			previous.Connected = connected
			previous.Alerted = false
			previous.Failures = 0
			mon.observed[remote.ID] = previous
			continue
		}
		kind := ""
		if connected {
			if previous.Alerted {
				kind = "reconnected"
			}
			previous.Connected = true
			previous.Failures = 0
			previous.Alerted = false
		} else if exists && previous.Connected && !previous.Alerted {
			previous.Failures++
			if previous.Failures >= 2 {
				kind = "disconnected"
				previous.Alerted = true
			}
		}
		if kind != "" {
			name := state.DisplayName
			if name == "" {
				name = state.Name
			}
			event := TunnelEvent{store.Secret()[:24], remote.ID, accountID, name, kind, snapshot.CheckedAt}
			next := append([]TunnelEvent{event}, mon.events...)
			if len(next) > 100 {
				next = next[:100]
			}
			if m.store.WriteJSON("tunnel-events.json", next) == nil {
				mon.events = next
			} else {
				// Keep this transition eligible until its log reaches disk.
				previous.Alerted = kind == "reconnected"
			}
		}
		mon.observed[remote.ID] = previous
	}
}

func (m *Manager) SampleMonitoring(ctx context.Context) {
	if !m.maintenance.TryRLock() {
		return
	}
	defer m.maintenance.RUnlock()
	mon := m.monitor
	if !mon.sampling.TryLock() {
		return
	}
	defer mon.sampling.Unlock()
	entries, err := filepath.Glob(m.store.Path("tunnels/*/state.json"))
	if err != nil {
		return
	}
	seen := map[string]bool{}
	accounts := []cloudflared.AccountContext{{ID: cloudflared.LegacyAccountID, Account: m.account}}
	if m.accounts != nil {
		accounts = m.accounts.All()
	}
	for _, entry := range accounts {
		if entry.Account != nil {
			for _, item := range entry.Account.Snapshot().Items {
				seen[item.ID] = true
			}
		}
	}
	for _, path := range entries {
		if ctx.Err() != nil {
			return
		}
		id := filepath.Base(filepath.Dir(path))
		if !validID(id) {
			continue
		}
		state, err := readState(m.store, id)
		if err != nil || state.Ownership != "managed" {
			continue
		}
		seen[id] = true
		if m.runtimeState(id) != "running" {
			continue
		}
		values, readErr := m.readMetrics(ctx, id)
		mon.mu.Lock()
		entry := mon.entries[id]
		if entry == nil && len(mon.entries) < monitorTunnelLimit {
			entry = &monitorEntry{AccountID: stateAccountID(state), Result: TunnelMonitoring{Connectors: []cloudflared.TunnelConnector{}, Samples: []TrafficSample{}, Stale: true}}
			mon.entries[id] = entry
		}
		if entry != nil {
			if readErr != nil {
				entry.Result.MetricsError = readErr.Error()
			} else {
				entry.Result.MetricsError = ""
				entry.Result.MetricsAt = values.At
				entry.Result.Samples = append(entry.Result.Samples, trafficSample(entry.Last, values))
				entry.Last = values
				if len(entry.Result.Samples) > monitorHistoryLimit {
					entry.Result.Samples = entry.Result.Samples[len(entry.Result.Samples)-monitorHistoryLimit:]
				}
			}
		}
		mon.mu.Unlock()
	}
	mon.mu.Lock()
	for id := range mon.entries {
		if !seen[id] && !mon.entries[id].Busy {
			delete(mon.entries, id)
		}
	}
	for id := range mon.observed {
		if !seen[id] {
			delete(mon.observed, id)
		}
	}
	mon.mu.Unlock()
}

func (m *Manager) Monitor(ctx context.Context) {
	ticker := time.NewTicker(monitorInterval)
	defer ticker.Stop()
	for {
		m.SampleMonitoring(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
