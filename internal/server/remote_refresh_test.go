package server

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestAutomaticRemoteRefreshIsReadOnlySingleFlightAndBacksOff(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	const path = "/api/tunnels/refresh/automatic"
	for _, request := range []struct{ authenticated, csrf bool }{{false, false}, {true, false}} {
		c := cookie
		if !request.authenticated {
			c = nil
		}
		if w := call(s, "POST", path, "", c, "", ""); w.Code != 401 && w.Code != 403 {
			t.Fatalf("automatic refresh bypassed authentication/CSRF: %d", w.Code)
		}
	}
	if w := call(s, "POST", path, "", cookie, csrf, ""); w.Code != 200 || len(a.Tasks.List()) != 0 {
		t.Fatalf("missing certificate started work: %d %s", w.Code, w.Body)
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"fixture-zone","accountID":"fixture-account","apiToken":"fixture-token"}`)})
	if err := a.Store.Write("cloudflare/cert.pem", cert); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	a.Cloudflared.Invalidate()
	var calls atomic.Int32
	var fail atomic.Bool
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		calls.Add(1)
		if args[len(args)-3] != "list" {
			return nil, errors.New("unexpected non-list command")
		}
		if fail.Load() {
			return nil, cloudflared.ErrCommand
		}
		return []byte(`[{"id":"` + tunnelID + `","name":"fixture","connections":[]}]`), nil
	}
	await := func(id string) tasks.Task {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			task, err := a.Tasks.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if task.State == "succeeded" || task.State == "failed" {
				return task
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("refresh did not complete")
		return tasks.Task{}
	}
	var wg sync.WaitGroup
	results := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Go(func() { results <- call(s, "POST", path, "", cookie, csrf, "").Code })
	}
	wg.Wait()
	close(results)
	accepted := 0
	for code := range results {
		if code == 202 {
			accepted++
		} else if code != 200 {
			t.Fatalf("refresh request: HTTP %d", code)
		}
	}
	if accepted != 1 || len(a.Tasks.List()) != 1 {
		t.Fatal("concurrent tabs started duplicate refreshes")
	}
	first := await(a.Tasks.List()[0].ID)
	if first.State != "succeeded" || !first.Automatic || first.Result["readOnly"] != true || calls.Load() != 1 {
		t.Fatalf("invalid automatic task: %+v, calls %d", first, calls.Load())
	}
	var persisted tasks.Task
	if err := a.Store.ReadJSON("tasks/"+first.ID+".json", &persisted); err != nil || !persisted.Automatic {
		t.Fatal("automatic marker not persisted", err)
	}
	s.remoteRefreshMu.Lock()
	s.remoteRefreshStates = map[string]remoteRefreshState{}
	s.remoteRefreshMu.Unlock()
	if w := call(s, "POST", path, "", cookie, csrf, ""); w.Code != 200 || calls.Load() != 1 {
		t.Fatal("fresh cache refreshed again")
	}

	fail.Store(true)
	old := cloudflared.RemoteSnapshot{Items: []cloudflared.RemoteTunnel{{ID: tunnelID, Name: "fixture", RemoteState: "connected", Connections: 2}}, CheckedAt: time.Now().Add(-time.Hour)}
	if err := a.Store.WriteJSON("cloudflare/remote.json", old); err != nil {
		t.Fatal(err)
	}
	if err := a.Cloudflare.ReloadSnapshot(); err != nil {
		t.Fatal(err)
	}
	for _, delay := range []time.Duration{2 * time.Minute, 4 * time.Minute, 5 * time.Minute} {
		s.remoteRefreshMu.Lock()
		state := s.remoteRefreshStates[cloudflared.LegacyAccountID]
		state.after = time.Time{}
		s.remoteRefreshStates[cloudflared.LegacyAccountID] = state
		s.remoteRefreshMu.Unlock()
		w := call(s, "POST", path, "", cookie, csrf, "")
		var result struct {
			Task tasks.Task `json:"task"`
		}
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("retry: %d %s", w.Code, w.Body)
		}
		if task := await(result.Task.ID); task.State != "failed" {
			t.Fatalf("failure reported success: %+v", task)
		}
		s.remoteRefreshMu.Lock()
		got := s.remoteRefreshStates[cloudflared.LegacyAccountID].retryDelay
		s.remoteRefreshMu.Unlock()
		if got != delay {
			t.Fatalf("retry delay %s, want %s", got, delay)
		}
		before := calls.Load()
		if w := call(s, "POST", path, "", cookie, csrf, ""); w.Code != 200 || calls.Load() != before {
			t.Fatal("failure cooldown bypassed")
		}
	}
	if got := a.Cloudflare.Snapshot(); len(got.Items) != 1 || got.Items[0].Connections != 2 || got.Error == "" {
		t.Fatal("refresh failure discarded old statistics")
	}
	current, err := a.Store.Read("cloudflare/cert.pem", cloudflared.CredentialLimit)
	if err != nil || !bytes.Equal(current, cert) {
		t.Fatal("refresh changed certificate", err)
	}

	s.remoteRefreshMu.Lock()
	s.remoteRefreshStates = map[string]remoteRefreshState{}
	s.remoteRefreshMu.Unlock()
	started := make(chan struct{})
	blocker, err := a.Tasks.Start("cloudflared.install", "cloudflared", "", nil, func(ctx context.Context, _ *tasks.Run) (map[string]any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if w := call(s, "POST", path, "", cookie, csrf, ""); w.Code != 200 {
		t.Fatalf("conflict not skipped: %d %s", w.Code, w.Body)
	}
	if err := a.Tasks.Cancel(blocker.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticRemoteRefreshDoesNotStarveOtherAccounts(t *testing.T) {
	a, s, cookie, csrf := testServerMode(t, false)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	a.Cloudflared.Invalidate()
	oldest := time.Now().Add(-2 * time.Hour)
	var profileIDs []string
	var calls [2]atomic.Int32
	for i, name := range []string{"Failing account", "Healthy account"} {
		profile, err := a.Accounts.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		identity := strings.Repeat(string(rune('a'+i)), 32)
		if err := a.Accounts.SetIdentity(profile.ID, identity); err != nil {
			t.Fatal(err)
		}
		cert, err := cloudflared.NewTokenOriginCert(identity, strings.Repeat("c", 32), "fixture-token")
		if err != nil {
			t.Fatal(err)
		}
		root := "cloudflare/accounts/" + profile.ID
		if err := a.Store.Write(root+"/cert.pem", cert); err != nil {
			t.Fatal(err)
		}
		if err := a.Store.WriteJSON(root+"/remote.json", cloudflared.RemoteSnapshot{Items: []cloudflared.RemoteTunnel{{ID: tunnelID, Name: "cached", Connections: 2, RemoteState: "connected"}}, CheckedAt: oldest.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
		account := a.Accounts.Account(profile.ID)
		if err := account.ReloadSnapshot(); err != nil {
			t.Fatal(err)
		}
		account.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
			calls[i].Add(1)
			if args[len(args)-3] != "list" {
				t.Error("automatic refresh issued a mutation")
			}
			if i == 0 {
				return nil, &cloudflared.CommandError{Reason: "permission", Diagnostic: "API error [10000]: Authentication error"}
			}
			return []byte("[]"), nil
		}
		profileIDs = append(profileIDs, profile.ID)
	}
	start := func() tasks.Task {
		t.Helper()
		w := call(s, http.MethodPost, "/api/tunnels/refresh/automatic", "", cookie, csrf, "")
		var body struct {
			Task tasks.Task `json:"task"`
		}
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("automatic refresh: %d %s", w.Code, w.Body)
		}
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			task, err := a.Tasks.Get(body.Task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if task.State == "succeeded" || task.State == "failed" {
				return task
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("automatic refresh did not finish")
		return tasks.Task{}
	}
	failed := start()
	if failed.TargetID != "account:"+profileIDs[0] || failed.State != "failed" {
		t.Fatalf("did not select the oldest snapshot: %+v", failed)
	}
	// A terminal task ID releases single-flight for the next account.
	s.remoteRefreshMu.Lock()
	s.remoteRefreshTaskID = failed.ID
	s.remoteRefreshMu.Unlock()
	healthy := start()
	if healthy.TargetID != "account:"+profileIDs[1] || healthy.State != "succeeded" || calls[0].Load() != 1 || calls[1].Load() != 1 {
		t.Fatalf("one failed account blocked a healthy account: %+v", healthy)
	}
	w := call(s, "POST", "/api/tunnels/refresh/automatic", "", cookie, csrf, "")
	if w.Code != 200 || calls[0].Load() != 1 || calls[1].Load() != 1 {
		t.Fatal("cooldown or fresh-cache protection was bypassed")
	}
	var persisted tasks.Task
	if err := a.Store.ReadJSON("tasks/"+failed.ID+".json", &persisted); err != nil || !strings.Contains(persisted.Error, "[10000]") {
		t.Fatalf("failed diagnostic missing from task log: %+v %v", persisted, err)
	}
	if got := a.Accounts.Account(profileIDs[0]).Snapshot(); len(got.Items) != 1 || got.Items[0].Connections != 2 {
		t.Fatal("failure discarded the previous snapshot")
	}
	// A newly verified credential/cache must not inherit an old failed cooldown.
	account := a.Accounts.Account(profileIDs[0])
	if _, err := account.Refresh(context.Background()); err == nil {
		t.Fatal("fixture unexpectedly stopped failing")
	}
	s.remoteRefreshMu.Lock()
	state := s.remoteRefreshStates[profileIDs[0]]
	state.after = time.Now().Add(5 * time.Minute)
	state.checkedAt = oldest.Add(-time.Minute)
	s.remoteRefreshStates[profileIDs[0]] = state
	selected, id, _ := s.nextRemoteRefresh(time.Now())
	s.remoteRefreshMu.Unlock()
	if selected != account || id != profileIDs[0] {
		t.Fatal("newer authorization/cache was blocked by a stale cooldown")
	}
}

func TestAutomaticRemoteRefreshReleasesCancelledTaskID(t *testing.T) {
	a, s, cookie, csrf := testServerMode(t, false)
	task, err := a.Tasks.StartAutomatic("cloudflare.refresh", "cloudflare", func(context.Context, *tasks.Run) (map[string]any, error) {
		return nil, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		current, err := a.Tasks.Get(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	s.remoteRefreshTaskID = task.ID
	w := call(s, "POST", "/api/tunnels/refresh/automatic", "", cookie, csrf, "")
	if w.Code != 200 || s.remoteRefreshTaskID != "" || len(a.Tasks.List()) != 1 {
		t.Fatal("finished task without scheduler callback retained single-flight")
	}
}

func TestCommandDiagnosticsStayInTaskLogsNotHTTPResponses(t *testing.T) {
	w := httptest.NewRecorder()
	errorResponse(w, &cloudflared.CommandError{Reason: "permission", Diagnostic: "API error [10000]: Authentication error"})
	if w.Code != 502 || strings.Contains(w.Body.String(), "10000") || !strings.Contains(w.Body.String(), "upstream_failed") {
		t.Fatalf("HTTP response exposed CLI diagnostics: %d %s", w.Code, w.Body)
	}
}
