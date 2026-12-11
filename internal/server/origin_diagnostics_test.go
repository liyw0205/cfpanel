package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestTunnelDiagnosticAPIAuthenticationIdempotencyAndConcurrency(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
			w.WriteHeader(204)
		case <-r.Context().Done():
		}
	}))
	defer origin.Close()
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: origin.URL, Protocol: "auto", ConfigMode: "simple", Ownership: "managed", Revision: 3, RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	path, body := "/api/tunnels/"+tunnelID+"/diagnose", `{"revision":3}`
	send := func(key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://panel.test"+path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := call(s, "POST", path, body, nil, csrf, ""); w.Code != 401 {
		t.Fatal("anonymous diagnosis allowed", w.Code)
	}
	if w := call(s, "POST", path, body, cookie, "", ""); w.Code != 403 {
		t.Fatal("diagnosis missing CSRF allowed", w.Code)
	}
	if w := call(s, "POST", path, `{"revision":0}`, cookie, csrf, ""); w.Code != 400 {
		t.Fatal("invalid revision accepted")
	}
	if w := call(s, "POST", path, `{"revision":3,"originUrl":"http://unrelated.invalid"}`, cookie, csrf, ""); w.Code != 400 {
		t.Fatal("arbitrary diagnostic target accepted")
	}
	w := send("diagnostic-key")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	var task tasks.Task
	json.Unmarshal(w.Body.Bytes(), &task)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("diagnosis did not reach local HTTP origin")
	}
	w = send("diagnostic-key")
	var duplicate tasks.Task
	json.Unmarshal(w.Body.Bytes(), &duplicate)
	if w.Code != 202 || task.ID != duplicate.ID {
		t.Fatal("same request was replayed", w.Code, w.Body)
	}
	if w := send("another-key"); w.Code != 409 {
		t.Fatal("concurrent diagnosis allowed", w.Code)
	}
	if w := call(s, "PATCH", "/api/tunnels/"+tunnelID, `{"revision":3,"originUrl":"http://localhost:80"}`, cookie, csrf, ""); w.Code != 409 {
		t.Fatal("configuration changed during diagnosis", w.Code)
	}
	close(release)
	final := waitTask(t, a.Tasks, task.ID)
	if final.State != "succeeded" || final.Result["readOnly"] != true || calls.Load() != 1 {
		t.Fatal(final, calls.Load())
	}
	w = call(s, "POST", path, `{"revision":2}`, cookie, csrf, "")
	json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 202 || waitTask(t, a.Tasks, task.ID).State != "failed" || calls.Load() != 1 {
		t.Fatal("stale revision probed origin")
	}
}

func TestOriginSchemaWriteAndBackupProtection(t *testing.T) {
	a, _, _, _ := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: "https://localhost:8080", ConfigMode: "simple", Protocol: "auto", Ownership: "managed", Revision: 1, RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	verify := false
	task, err := a.Tasks.Start("tunnel.configure", tunnelID, "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return a.Tunnels.Patch(ctx, run, tunnelID, tunnel.Patch{Revision: 1, OriginRequest: &tunnel.OriginRequest{NoTLSVerify: &verify, ConnectTimeout: "5s"}})
	})
	if err != nil || waitTask(t, a.Tasks, task.ID).State != "succeeded" {
		t.Fatal("advanced write failed", err)
	}
	if a.Config().SchemaVersion != 54 {
		t.Fatal("old panel could silently drop advanced settings")
	}
	stateData, _ := a.Store.Read("tunnels/"+tunnelID+"/state.json", tunnel.RoutingLimit)
	cfg := a.Config()
	for _, schema := range []int{53, 54} {
		cfg.SchemaVersion = schema
		configData, _ := json.Marshal(cfg)
		archive, err := backup.Pack(map[string][]byte{"config.json": configData, "tunnels/" + tunnelID + "/state.json": stateData}, "v0.77.0")
		if err != nil {
			t.Fatal(err)
		}
		files, err := a.ValidateBackup(archive)
		if schema == 53 {
			if err == nil {
				t.Fatal("unprotected advanced backup accepted")
			}
			continue
		}
		if err != nil || !bytes.Contains(files["tunnels/"+tunnelID+"/config.yml"], []byte(`"no-tls-verify": false`)) {
			t.Fatal("protected backup did not rebuild advanced config", err)
		}
	}
}
