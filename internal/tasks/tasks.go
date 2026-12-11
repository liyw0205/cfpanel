package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

var (
	ErrBusy         = errors.New("a conflicting task is already running")
	ErrNotFound     = errors.New("task not found")
	ErrCannotCancel = errors.New("task is past its cancellable stage")
	ErrCannotResume = errors.New("task has no verified safe recovery path")
	ErrIdempotency  = errors.New("idempotency key was reused with different parameters")
)

type PartialError struct {
	Cause  error
	Result map[string]any
}

func (e *PartialError) Error() string { return e.Cause.Error() }
func (e *PartialError) Unwrap() error { return e.Cause }
func Partial(err error, result map[string]any) error {
	return &PartialError{Cause: err, Result: result}
}

type Task struct {
	ID          string         `json:"taskId"`
	Kind        string         `json:"kind"`
	Automatic   bool           `json:"automatic,omitempty"`
	TargetID    string         `json:"targetId"`
	State       string         `json:"state"`
	Phase       string         `json:"phase"`
	Error       string         `json:"error,omitempty"`
	CanCancel   bool           `json:"canCancel"`
	CanResume   bool           `json:"canResume,omitempty"`
	StartedAt   time.Time      `json:"startedAt"`
	ChangedAt   time.Time      `json:"changedAt"`
	FinishedAt  *time.Time     `json:"finishedAt,omitempty"`
	DeadlineAt  *time.Time     `json:"deadlineAt,omitempty"`
	Bytes       int64          `json:"bytes"`
	Total       int64          `json:"total"`
	Result      map[string]any `json:"result,omitempty"`
	URL         string         `json:"url,omitempty"`
	RequestHash string         `json:"requestHash,omitempty"`
	KeyHash     string         `json:"keyHash,omitempty"`
}

func active(state string) bool {
	return state == "queued" || state == "running" || state == "waiting_user" || state == "cancelling"
}

func holdsRecovery(t Task) bool {
	if t.Result["recoveryRequired"] == true || t.Result["cleanupPending"] == true {
		return true
	}
	if t.Kind == "tunnel.create" {
		return t.State == "interrupted" || t.State == "partial"
	}
	if t.Kind == "tunnel.migrate" {
		return t.State == "interrupted" || t.State == "partial"
	}
	return t.Kind == "cloudflared.install" && t.State == "interrupted"
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type Manager struct {
	mu      sync.Mutex
	s       *store.Store
	items   map[string]Task
	cancel  map[string]context.CancelFunc
	urls    map[string]string
	wg      sync.WaitGroup
	closing bool
}
type Run struct {
	m             *Manager
	id            string
	afterSuccess  []func() error
	afterTerminal []func() error
}

func (r *Run) ID() string { return r.id }

// AfterSuccess runs short local cleanup only after the successful task result
// has reached disk. Failed or interrupted work keeps its recovery artifacts.
func (r *Run) AfterSuccess(cleanup func() error) {
	if cleanup != nil {
		r.afterSuccess = append(r.afterSuccess, cleanup)
	}
}

// AfterTerminal runs local journal cleanup only after a terminal task result is durable.
func (r *Run) AfterTerminal(cleanup func() error) {
	if cleanup != nil {
		r.afterTerminal = append(r.afterTerminal, cleanup)
	}
}

func (r *Run) Deadline(deadline time.Time) error {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	t := r.m.items[r.id]
	t.DeadlineAt = &deadline
	if err := r.m.save(t); err != nil {
		return err
	}
	r.m.items[r.id] = t
	return nil
}

type Work func(context.Context, *Run) (map[string]any, error)

func Open(s *store.Store) (*Manager, error) {
	m := &Manager{s: s, items: map[string]Task{}, cancel: map[string]context.CancelFunc{}, urls: map[string]string{}}
	dir, err := s.Mkdir("tasks")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		var t Task
		if err := s.ReadJSON("tasks/"+entry.Name(), &t); err != nil {
			return nil, err
		}
		decoded, idErr := hex.DecodeString(t.ID)
		if idErr != nil || len(decoded) != 12 || entry.Name() != t.ID+".json" {
			return nil, errors.New("invalid persisted task identity")
		}
		t.URL = ""
		if active(t.State) {
			now := time.Now().UTC()
			t.State = "interrupted"
			t.Error = "service stopped during task; inspect state before retrying"
			t.CanCancel = false
			t.FinishedAt = &now
			t.ChangedAt = now
			if err := m.save(t); err != nil {
				return nil, err
			}
		}
		m.items[t.ID] = t
	}
	return m, nil
}

func (m *Manager) save(t Task) error {
	t.URL, t.CanResume = "", false
	return m.s.WriteJSON("tasks/"+t.ID+".json", t)
}

func requestHashes(kind, target, key string, params any) (string, string, error) {
	b, err := json.Marshal(params)
	if err != nil {
		return "", "", err
	}
	requestHash := digest(append([]byte(kind+"\x00"+target+"\x00"), b...))
	keyHash := ""
	if key != "" {
		if len(key) > 128 {
			return "", "", ErrIdempotency
		}
		keyHash = digest([]byte(kind + "\x00" + key))
	}
	return requestHash, keyHash, nil
}

func (m *Manager) replayLocked(requestHash, keyHash string) (Task, bool, error) {
	if keyHash == "" {
		return Task{}, false, nil
	}
	for _, t := range m.items {
		if t.KeyHash == keyHash && time.Since(t.StartedAt) < 24*time.Hour {
			if t.RequestHash != requestHash {
				return Task{}, false, ErrIdempotency
			}
			return m.public(t), true, nil
		}
	}
	return Task{}, false, nil
}

// Replay lets APIs return an accepted request before revalidating mutable state.
func (m *Manager) Replay(kind, target, key string, params any) (Task, bool, error) {
	requestHash, keyHash, err := requestHashes(kind, target, key, params)
	if err != nil {
		return Task{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.replayLocked(requestHash, keyHash)
}

func (m *Manager) Start(kind, target, key string, params any, work Work) (Task, error) {
	return m.start(kind, target, key, params, work, false)
}

func (m *Manager) StartAutomatic(kind, target string, work Work) (Task, error) {
	return m.start(kind, target, "", nil, work, true)
}

func (m *Manager) start(kind, target, key string, params any, work Work, automatic bool) (Task, error) {
	requestHash, keyHash, err := requestHashes(kind, target, key, params)
	if err != nil {
		return Task{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return Task{}, ErrBusy
	}
	if task, found, err := m.replayLocked(requestHash, keyHash); found || err != nil {
		return task, err
	}
	count := 0
	for _, t := range m.items {
		if active(t.State) {
			count++
			if t.TargetID == target || resourceConflict(t.Kind, kind) {
				return Task{}, ErrBusy
			}
		}
	}
	if count >= 4 {
		return Task{}, ErrBusy
	}
	if automatic {
		var history []Task
		for _, t := range m.items {
			if t.Automatic && !active(t.State) && !holdsRecovery(t) {
				history = append(history, t)
			}
		}
		sort.Slice(history, func(i, j int) bool { return history[i].StartedAt.After(history[j].StartedAt) })
		// Keep room for the new refresh without evicting manual operations or recovery evidence.
		for i := 19; i < len(history); i++ {
			if err := m.s.Remove("tasks/" + history[i].ID + ".json"); err != nil {
				return Task{}, err
			}
			delete(m.items, history[i].ID)
		}
	}
	if len(m.items) >= 256 {
		for id, t := range m.items {
			if !active(t.State) && !holdsRecovery(t) && time.Since(t.StartedAt) > 24*time.Hour {
				if err := m.s.Remove("tasks/" + id + ".json"); err != nil {
					return Task{}, err
				}
				delete(m.items, id)
			}
		}
		if len(m.items) >= 256 {
			return Task{}, ErrBusy
		}
	}
	now := time.Now().UTC()
	t := Task{ID: store.Secret()[:24], Kind: kind, Automatic: automatic, TargetID: target, State: "queued", Phase: "queued", CanCancel: true, StartedAt: now, ChangedAt: now, RequestHash: requestHash, KeyHash: keyHash}
	if err := m.save(t); err != nil {
		return Task{}, err
	}
	m.items[t.ID] = t
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel[t.ID] = cancel
	m.wg.Go(func() {
		defer cancel()
		run := &Run{m: m, id: t.ID}
		err := run.Phase("preparing", true)
		var result map[string]any
		if err == nil {
			result, err = work(ctx, run)
		}
		m.mu.Lock()
		current := m.items[t.ID]
		finished := time.Now().UTC()
		current.ChangedAt = finished
		current.FinishedAt = &finished
		current.CanCancel = false
		current.Result = result
		current.State = "succeeded"
		if err != nil {
			current.State = "failed"
			current.Error = err.Error()
			var partial *PartialError
			if errors.As(err, &partial) {
				current.State = "partial"
				current.Result = partial.Result
			}
			if errors.Is(err, context.Canceled) {
				current.State = "cancelled"
			}
		}
		saved := true
		if err := m.save(current); err != nil {
			saved = false
			current.State = "failed"
			current.Error = "cannot persist task result; inspect local storage"
		}
		if saved && current.State == "succeeded" {
			for _, cleanup := range run.afterSuccess {
				if cleanupErr := cleanup(); cleanupErr != nil {
					current.State, current.Phase = "partial", "cleanup_pending"
					current.Error = "operation succeeded but local cleanup is pending"
					if current.Result == nil {
						current.Result = map[string]any{}
					}
					current.Result["cleanupPending"] = true
					_ = m.save(current)
					break
				}
			}
		}
		if saved {
			for _, cleanup := range run.afterTerminal {
				if cleanupErr := cleanup(); cleanupErr != nil {
					current.State, current.Phase = "partial", "cleanup_pending"
					current.Error = "operation reached a terminal state but local recovery cleanup is pending"
					if current.Result == nil {
						current.Result = map[string]any{}
					}
					current.Result["cleanupPending"] = true
					_ = m.save(current)
					break
				}
			}
		}
		m.items[t.ID] = current
		delete(m.cancel, t.ID)
		delete(m.urls, t.ID)
		m.mu.Unlock()
	})
	return t, nil
}

func resourceConflict(a, b string) bool {
	if strings.HasPrefix(a, "apps.resources.") && strings.HasPrefix(b, "apps.") || strings.HasPrefix(b, "apps.resources.") && strings.HasPrefix(a, "apps.") {
		return true
	}
	if strings.HasPrefix(a, "cloudflare.api-token.") || strings.HasPrefix(b, "cloudflare.api-token.") {
		return true
	}
	if strings.HasPrefix(a, "backup.") || strings.HasPrefix(b, "backup.") {
		return true
	}
	if a == "tunnel.create.recover" && strings.HasPrefix(b, "tunnel.") || b == "tunnel.create.recover" && strings.HasPrefix(a, "tunnel.") {
		return true
	}
	if a == "cloudflared.install" && b == "tunnel.configure" || b == "cloudflared.install" && a == "tunnel.configure" {
		return false
	}
	usesTunnelCLI := func(kind string) bool {
		switch kind {
		case "tunnel.create", "tunnel.create.recover", "tunnel.configure", "tunnel.history.rollback", "tunnel.archive.restore", "tunnel.token.import", "tunnel.ingress.validate", "tunnel.ingress.import.preview", "tunnel.delete", "tunnel.cleanup", "tunnel.dns", "tunnel.credentials", "tunnel.migrate", "cloudflare.login", "cloudflare.import", "cloudflare.clear", "cloudflare.refresh", "cloudflare.dns":
			return true
		}
		return false
	}
	return a == "cloudflared.install" && usesTunnelCLI(b) || b == "cloudflared.install" && usesTunnelCLI(a) || usesTunnelCLI(a) && usesTunnelCLI(b)
}

func (r *Run) Phase(phase string, cancellable bool) error {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	t := r.m.items[r.id]
	if t.State == "cancelling" {
		return context.Canceled
	}
	t.Phase = phase
	t.State = "running"
	t.CanCancel = cancellable
	t.ChangedAt = time.Now().UTC()
	if err := r.m.save(t); err != nil {
		return err
	}
	r.m.items[r.id] = t
	return nil
}
func (r *Run) Progress(n, total int64) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	t := r.m.items[r.id]
	t.Bytes = n
	t.Total = total
	r.m.items[r.id] = t
}

// SnapshotResult exposes bounded structured progress and preserves it after interruption.
func (r *Run) SnapshotResult(result map[string]any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var snapshot map[string]any
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	t := r.m.items[r.id]
	t.Result, t.ChangedAt = snapshot, time.Now().UTC()
	if err := r.m.save(t); err != nil {
		return err
	}
	r.m.items[r.id] = t
	return nil
}
func (r *Run) AuthorizationURL(raw string) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.m.urls[r.id] = raw
}
func (r *Run) WaitingUser(raw string) error {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	t := r.m.items[r.id]
	if t.State == "cancelling" {
		return context.Canceled
	}
	t.State = "waiting_user"
	t.Phase = "waiting_user"
	t.CanCancel = true
	t.ChangedAt = time.Now().UTC()
	if err := r.m.save(t); err != nil {
		return err
	}
	r.m.items[r.id] = t
	r.m.urls[r.id] = raw
	return nil
}
func (m *Manager) public(t Task) Task {
	t.RequestHash = ""
	t.KeyHash = ""
	t.URL = m.urls[t.ID]
	if t.Result != nil {
		b, _ := json.Marshal(t.Result)
		t.Result = nil
		_ = json.Unmarshal(b, &t.Result)
	}
	return t
}
func (m *Manager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.items))
	for _, t := range m.items {
		out = append(out, m.public(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}
func (m *Manager) Get(id string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return t, ErrNotFound
	}
	return m.public(t), nil
}
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return ErrNotFound
	}
	if !active(t.State) || !t.CanCancel {
		return ErrCannotCancel
	}
	t.State = "cancelling"
	t.ChangedAt = time.Now().UTC()
	if err := m.save(t); err != nil {
		return err
	}
	m.items[id] = t
	m.cancel[id]()
	return nil
}
func (m *Manager) Busy(target string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.items {
		if t.TargetID == target && active(t.State) {
			return true
		}
	}
	return false
}
func (m *Manager) UsingCLI() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.items {
		if active(t.State) && (strings.HasPrefix(t.Kind, "cloudflare.") || strings.HasPrefix(t.Kind, "tunnel.") || strings.HasPrefix(t.Kind, "backup.")) {
			return true
		}
	}
	return false
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	for _, cancel := range m.cancel {
		cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
