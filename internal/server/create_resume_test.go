package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const resumeTunnelID = "11111111-2222-4333-8444-555555555555"
const resumeConfirmation = `{"confirm":true}`

func TestResumeUncertainTunnelCreation(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires POSIX shell fixture")
	}
	binaryPath := a.Cloudflared.Binary()
	if err := os.MkdirAll(filepath.Dir(binaryPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binaryPath, []byte("#!"+sh+"\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	certJSON, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "isolated-fixture-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: certJSON})); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	created, failList, createCalls := false, true, 0
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case slices.Contains(args, "create"):
			created, createCalls = true, createCalls+1
			index := slices.Index(args, "--credentials-file")
			if index < 0 || index+1 >= len(args) {
				return nil, cloudflared.ErrCommand
			}
			data, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: resumeTunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
			return nil, os.WriteFile(args[index+1], data, 0600)
		case slices.Contains(args, "list"):
			if created && failList {
				return nil, errors.New("fixture remote lookup unavailable")
			}
			if !created {
				return []byte("[]"), nil
			}
			return []byte(`[{"id":"` + resumeTunnelID + `","name":"resume-fixture","connections":[]}]`), nil
		default:
			return nil, cloudflared.ErrCommand
		}
	}
	start := call(s, http.MethodPost, "/api/tunnels", `{"name":"resume-fixture","originUrl":"http://localhost:8080","protocol":"auto"}`, cookie, csrf, "")
	if start.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", start.Code, start.Body)
	}
	var original tasks.Task
	if err := json.Unmarshal(start.Body.Bytes(), &original); err != nil {
		t.Fatal(err)
	}
	original = waitTask(t, a.Tasks, original.ID)
	if original.State != "partial" || original.Result["creationUncertain"] != true {
		t.Fatalf("expected uncertain create result: %+v", original)
	}
	var public tasks.Task
	if w := call(s, http.MethodGet, "/api/tasks/"+original.ID, "", cookie, "", ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &public) != nil || !public.CanResume {
		t.Fatalf("recoverable task was not marked: %d %s", w.Code, w.Body)
	}
	var listed struct {
		Items []tasks.Task `json:"items"`
	}
	if w := call(s, http.MethodGet, "/api/tasks", "", cookie, "", ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &listed) != nil || !slices.ContainsFunc(listed.Items, func(task tasks.Task) bool { return task.ID == original.ID && task.CanResume }) {
		t.Fatalf("task snapshot omitted recovery capability: %d %s", w.Code, w.Body)
	}
	var durable tasks.Task
	if err := a.Store.ReadJSON("tasks/"+original.ID+".json", &durable); err != nil || durable.CanResume || durable.RequestHash == "" {
		t.Fatalf("transient capability persisted or request identity lost: %+v %v", durable, err)
	}
	path := "/api/tasks/" + original.ID + "/resume"
	if w := call(s, http.MethodPost, path, resumeConfirmation, nil, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous recovery accepted: %d %s", w.Code, w.Body)
	}
	if w := call(s, http.MethodPost, path, resumeConfirmation, cookie, "", ""); w.Code != http.StatusForbidden {
		t.Fatalf("recovery without CSRF accepted: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{}`, `{"confirm":true,"name":"another-tunnel"}`} {
		if w := call(s, http.MethodPost, path, body, cookie, csrf, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("unconfirmed or client-directed recovery accepted: %d %s", w.Code, w.Body)
		}
	}
	blocked, err := a.Tasks.Start("cloudflare.refresh", "cloudflare", "", nil, func(ctx context.Context, _ *tasks.Run) (map[string]any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := callWithKey(s, http.MethodPost, path, resumeConfirmation, cookie, csrf, "busy-recovery"); w.Code != http.StatusConflict {
		t.Fatalf("concurrent CLI recovery accepted: %d %s", w.Code, w.Body)
	}
	if err := a.Tasks.Cancel(blocked.ID); err != nil {
		t.Fatal(err)
	}
	waitTask(t, a.Tasks, blocked.ID)
	migration := "tmp/tunnel-migration-aaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := a.Store.Mkdir(migration); err != nil {
		t.Fatal(err)
	}
	if w := callWithKey(s, http.MethodPost, path, resumeConfirmation, cookie, csrf, "migration-recovery"); w.Code != http.StatusConflict {
		t.Fatalf("pending migration did not block recovery: %d %s", w.Code, w.Body)
	}
	if err := a.Store.RemoveTree(migration); err != nil {
		t.Fatal(err)
	}
	failed := callWithKey(s, http.MethodPost, path, resumeConfirmation, cookie, csrf, "failed-recovery")
	var firstAttempt tasks.Task
	if failed.Code != http.StatusAccepted || json.Unmarshal(failed.Body.Bytes(), &firstAttempt) != nil {
		t.Fatalf("first recovery attempt: %d %s", failed.Code, failed.Body)
	}
	if result := waitTask(t, a.Tasks, firstAttempt.ID); result.State != "partial" {
		t.Fatalf("unavailable lookup pretended to recover: %+v", result)
	}
	stillPending, _ := a.Tasks.Get(original.ID)
	if !a.Tunnels.CanResumeCreation(stillPending) {
		t.Fatal("failed recovery removed the safe retry path")
	}
	mu.Lock()
	failList = false
	mu.Unlock()
	request := callWithKey(s, http.MethodPost, path, resumeConfirmation, cookie, csrf, "resume-fixture-key")
	if request.Code != http.StatusAccepted {
		t.Fatalf("resume: %d %s", request.Code, request.Body)
	}
	var recovery tasks.Task
	if err := json.Unmarshal(request.Body.Bytes(), &recovery); err != nil {
		t.Fatal(err)
	}
	if completed := waitTask(t, a.Tasks, recovery.ID); completed.State != "succeeded" {
		t.Fatalf("recovery task: %+v", completed)
	}
	replay := callWithKey(s, http.MethodPost, path, resumeConfirmation, cookie, csrf, "resume-fixture-key")
	var repeated tasks.Task
	if replay.Code != http.StatusAccepted || json.Unmarshal(replay.Body.Bytes(), &repeated) != nil || repeated.ID != recovery.ID {
		t.Fatalf("idempotent resume replay: %d %s", replay.Code, replay.Body)
	}
	original, _ = a.Tasks.Get(original.ID)
	item, getErr := a.Tunnels.Get(resumeTunnelID)
	mu.Lock()
	gotCreates := createCalls
	mu.Unlock()
	if original.State != "succeeded" || item.Ownership != "managed" || item.RuntimeState != "stopped" || !item.CredentialsPresent || getErr != nil || gotCreates != 1 {
		t.Fatalf("recovery facts: task=%+v tunnel=%+v error=%v createCalls=%d", original, item, getErr, gotCreates)
	}
	if a.Tunnels.CanResumeCreation(original) {
		t.Fatal("completed creation is still resumable")
	}
	if err := a.Store.ReadJSON("tasks/"+original.ID+".json", &durable); err != nil || durable.State != "succeeded" || durable.Result["configReady"] != true {
		t.Fatalf("original authoritative result was not durable: %+v %v", durable, err)
	}
	for _, test := range []struct {
		id   string
		want int
	}{{original.ID, http.StatusConflict}, {"aaaaaaaaaaaaaaaaaaaaaaaa", http.StatusNotFound}} {
		w := callWithKey(s, http.MethodPost, "/api/tasks/"+test.id+"/resume", resumeConfirmation, cookie, csrf, "new-resume-key")
		if w.Code != test.want {
			t.Errorf("unsafe resume %s: %d %s", test.id, w.Code, w.Body)
		}
	}
}

func callWithKey(s *Server, method, target, body string, cookie *http.Cookie, csrf, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://panel.test"+target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", key)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func waitTask(t *testing.T, manager *tasks.Manager, id string) tasks.Task {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		task, err := manager.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains([]string{"succeeded", "failed", "partial", "cancelled"}, task.State) {
			return task
		}
		time.Sleep(time.Millisecond)
	}
	task, _ := manager.Get(id)
	t.Fatalf("task did not finish: %+v", task)
	return tasks.Task{}
}
