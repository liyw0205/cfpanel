package tunnel

import (
	"context"
	"time"
)

func (r *Runtime) PauseRecovery() func() {
	r.mu.Lock()
	r.paused = true
	r.mu.Unlock()
	return func() { r.mu.Lock(); r.paused = false; r.mu.Unlock() }
}

func (r *Runtime) retry(id string, intent *runIntent) {
	defer r.workers.Done()
	for {
		r.mu.Lock()
		if r.closing || r.intents[id] != intent {
			r.mu.Unlock()
			return
		}
		delay := r.retryBase * time.Duration(1<<intent.retries)
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
		r.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-intent.cancel:
			timer.Stop()
			return
		case <-timer.C:
		}
		r.mu.Lock()
		if r.closing || r.intents[id] != intent {
			r.mu.Unlock()
			return
		}
		if r.paused {
			r.mu.Unlock()
			continue
		}
		intent.retries++
		p, err := r.launch(context.Background(), intent.snapshot)
		if err == nil {
			p.intent, intent.startedAt = intent, time.Now()
			r.processes[id], r.states[id], r.errors[id] = p, "running", ""
			r.workers.Add(1)
			r.mu.Unlock()
			go r.wait(id, p)
			return
		}
		if intent.retries >= r.retryLimit {
			r.states[id], r.errors[id] = "failed", "connector recovery limit reached"
			close(intent.cancel)
			delete(r.intents, id)
			r.mu.Unlock()
			return
		}
		r.states[id], r.errors[id] = "backoff", "connector recovery launch failed"
		r.mu.Unlock()
	}
}
