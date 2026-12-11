package tunnel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

type process struct {
	cmd      *exec.Cmd
	done     chan struct{}
	stopping bool
	snapshot runningTunnel
	identity processIdentity
	intent   *runIntent
}

type runIntent struct {
	snapshot  runningTunnel
	cancel    chan struct{}
	armed     bool
	retries   int
	startedAt time.Time
}

type runningTunnel struct {
	Mode          string `json:"mode,omitempty"`
	ID            string `json:"id"`
	Binary        string `json:"binary"`
	Configuration []byte `json:"configuration"`
}

type Runtime struct {
	store      *store.Store
	mu         sync.Mutex
	processes  map[string]*process
	states     map[string]string
	errors     map[string]string
	closing    bool
	intents    map[string]*runIntent
	paused     bool
	workers    sync.WaitGroup
	retryBase  time.Duration
	retryLimit int
}

func NewRuntime(s *store.Store) (*Runtime, error) {
	if _, err := s.Mkdir("tunnels"); err != nil {
		return nil, err
	}
	return &Runtime{store: s, processes: map[string]*process{}, states: map[string]string{}, errors: map[string]string{}, intents: map[string]*runIntent{}, retryBase: time.Second, retryLimit: 5}, nil
}

func (r *Runtime) State(id string) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.states[id]
	if state == "" {
		state = "stopped"
	}
	return state, r.errors[id]
}

func (r *Runtime) Active(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.processes[id] != nil || r.intents[id] != nil
}

func (r *Runtime) HasActive() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.processes) > 0 || len(r.intents) > 0
}

func (r *Runtime) Start(ctx context.Context, id, binary string) error {
	return r.start(ctx, runningTunnel{Mode: "process", ID: id, Binary: binary})
}

func (r *Runtime) start(ctx context.Context, snapshot runningTunnel) error {
	id, binary := snapshot.ID, snapshot.Binary
	if !validID(id) || !filepath.IsAbs(binary) || strings.ContainsAny(binary, "\r\n\x00") {
		return errors.New("invalid tunnel UUID or binary path")
	}
	if err := ensureRuntimePlatform(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return errors.New("runtime is shutting down")
	}
	if current := r.processes[id]; current != nil {
		stopping := current.stopping
		r.mu.Unlock()
		if stopping {
			return errors.New("tunnel is stopping")
		}
		return nil
	}
	if err := r.reclaim(ctx, id); err != nil {
		r.mu.Unlock()
		return err
	}
	if previous := r.intents[id]; previous != nil {
		close(previous.cancel)
		delete(r.intents, id)
	}
	r.states[id], r.errors[id] = "starting", ""
	p, err := r.launch(ctx, snapshot)
	if err != nil {
		r.states[id], r.errors[id] = "failed", "local tunnel startup failed"
		r.mu.Unlock()
		return err
	}
	r.processes[id], r.states[id] = p, "running"
	intent := &runIntent{snapshot: p.snapshot, cancel: make(chan struct{}), startedAt: time.Now()}
	p.intent, r.intents[id] = intent, intent
	r.workers.Add(1)
	r.mu.Unlock()
	go r.wait(id, p)
	// The task context only governs launch, not the lifetime of its connector.
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.done:
		return errors.New("cloudflared exited during startup; inspect the tunnel log")
	case <-timer.C:
		r.mu.Lock()
		alive := r.processes[id] == p && !p.stopping
		if alive {
			intent.armed = true
		}
		r.mu.Unlock()
		if !alive {
			return errors.New("cloudflared exited during startup")
		}
		return nil
	}
}

func (r *Runtime) launch(ctx context.Context, snapshot runningTunnel) (*process, error) {
	id, binary := snapshot.ID, snapshot.Binary
	state, err := readState(r.store, id)
	if err == nil {
		routing, err := stateRouting(state)
		if err != nil {
			return nil, err
		}
		if err := prepareCA(r.store, id, routing); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if snapshot.Configuration == nil {
		data, err := r.store.Read(filepath.Join("tunnels", id, "config.yml"), 64<<10)
		if err != nil {
			return nil, err
		}
		snapshot.Configuration = data
	}
	if len(snapshot.Configuration) == 0 || len(snapshot.Configuration) > 64<<10 {
		return nil, errors.New("invalid runtime configuration size")
	}
	// Keep pending config edits separate from the config actually used by a connector.
	runtimeData, err := prepareRuntimeMetrics(r.store, id, snapshot.Configuration, false)
	if err != nil {
		return nil, err
	}
	if err := r.store.Write(filepath.Join("tunnels", id, "runtime.yml"), runtimeData); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(binary); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errors.New("cloudflared binary must be a regular file")
	}
	log, err := newTunnelLog(r.store, id)
	if err != nil {
		return nil, err
	}
	home, err := r.store.Mkdir("cloudflare/home")
	if err != nil {
		log.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		log.Close()
		return nil, err
	}
	config := r.store.Path(filepath.Join("tunnels", id, "runtime.yml"))
	cmd := exec.Command(binary, "--no-autoupdate", "tunnel", "--config", config, "run", id)
	cmd.Dir, cmd.Env = home, cloudflared.CommandEnvironment(home)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.WaitDelay = 2 * time.Second
	configureProcess(cmd)
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, err
	}
	identity, _, err := captureIdentity(cmd.Process.Pid)
	if err == nil {
		err = r.store.WriteJSON(runtimeRecordPath(id), processRecord{Schema: 1, DataDir: r.store.Dir, Identity: identity, Arguments: cmd.Args, Snapshot: snapshot})
	}
	if err != nil {
		if identity.PID > 1 {
			_ = terminateProcess(cmd.Process, identity, true)
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		_ = log.Close()
		return nil, err
	}
	return &process{cmd: cmd, done: make(chan struct{}), snapshot: snapshot, identity: identity}, nil
}

func (r *Runtime) running(binary string) []runningTunnel {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := []runningTunnel{}
	for _, intent := range r.intents {
		if intent.snapshot.Binary == binary {
			item := intent.snapshot
			item.Configuration = slices.Clone(item.Configuration)
			items = append(items, item)
		}
	}
	slices.SortFunc(items, func(a, b runningTunnel) int { return strings.Compare(a.ID, b.ID) })
	return items
}

func (r *Runtime) wait(id string, p *process) {
	defer r.workers.Done()
	waitErr := waitForProcessExit(p.cmd.Process)
	r.mu.Lock()
	// WNOWAIT keeps the group leader's PID reserved until group cleanup completes.
	_ = terminateProcess(p.cmd.Process, p.identity, true)
	_ = p.cmd.Wait()
	_ = p.cmd.Stdout.(*tunnelLog).Close()
	if r.processes[id] == p {
		delete(r.processes, id)
		if p.stopping || r.closing {
			r.states[id], r.errors[id] = "stopped", ""
		} else {
			r.states[id], r.errors[id] = "failed", "cloudflared exited; inspect the tunnel log"
		}
		if waitErr != nil {
			r.states[id], r.errors[id] = "failed", "process exit observation failed"
		}
		if err := r.store.Remove(runtimeRecordPath(id)); err != nil {
			r.errors[id] = "cannot remove process identity record"
		}
		intent := r.intents[id]
		if intent != nil && intent == p.intent && !p.stopping && !r.closing && intent.armed && waitErr == nil {
			if time.Since(intent.startedAt) >= time.Minute {
				intent.retries = 0
			}
			if intent.retries < r.retryLimit {
				r.states[id], r.errors[id] = "backoff", "connector exited; bounded recovery pending"
				r.workers.Add(1)
				go r.retry(id, intent)
			} else {
				r.states[id], r.errors[id] = "failed", "connector recovery limit reached"
				close(intent.cancel)
				delete(r.intents, id)
			}
		} else if intent != nil && intent == p.intent {
			close(intent.cancel)
			delete(r.intents, id)
		}
	}
	close(p.done)
	r.mu.Unlock()
}

func (r *Runtime) Stop(id string) error {
	if !validID(id) {
		return errors.New("invalid tunnel UUID")
	}
	r.mu.Lock()
	if intent := r.intents[id]; intent != nil {
		close(intent.cancel)
		delete(r.intents, id)
	}
	p := r.processes[id]
	if p == nil {
		r.states[id], r.errors[id] = "stopped", ""
		r.mu.Unlock()
		return nil
	}
	p.stopping, r.states[id] = true, "stopping"
	err := terminateProcess(p.cmd.Process, p.identity, false)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-timer.C:
	}
	r.mu.Lock()
	if r.processes[id] == p {
		err = terminateProcess(p.cmd.Process, p.identity, true)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	timer.Reset(3 * time.Second)
	select {
	case <-p.done:
		return nil
	case <-timer.C:
		return errors.New("cloudflared did not stop")
	}
}

func (r *Runtime) Close() error {
	r.mu.Lock()
	r.closing = true
	ids := make([]string, 0, len(r.processes)+len(r.intents))
	for id := range r.processes {
		ids = append(ids, id)
	}
	for id := range r.intents {
		if r.processes[id] == nil {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	var errs []error
	for _, id := range ids {
		if err := r.Stop(id); err != nil {
			errs = append(errs, fmt.Errorf("stop %s: %w", id, err))
		}
	}
	r.workers.Wait()
	return errors.Join(errs...)
}

func validID(id string) bool { return cloudflared.ValidUUID(id) }

func writeState(s *store.Store, state State) error {
	state.UpdatedAt = time.Now().UTC()
	return s.WriteJSON(filepath.Join("tunnels", state.ID, "state.json"), state)
}

func readState(s *store.Store, id string) (State, error) {
	var state State
	if !validID(id) {
		return state, errors.New("invalid tunnel UUID")
	}
	if err := s.ReadJSON(filepath.Join("tunnels", id, "state.json"), &state); err != nil {
		return state, err
	}
	if state.ID != id || state.Revision < 1 || !safeDisplayName(state.Name) || !safeDisplayName(state.DisplayName) {
		return State{}, errors.New("invalid tunnel state")
	}
	return state, nil
}

func safeDisplayName(v string) bool { return len(v) <= 256 && !strings.ContainsAny(v, "\r\n\x00") }
