package server

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

type overviewFixture struct {
	Status struct {
		Version         string `json:"version"`
		InstanceID      string `json:"instanceId"`
		Port            int    `json:"port"`
		ConfiguredPort  int    `json:"configuredPort"`
		RestartRequired bool   `json:"restartRequired"`
	} `json:"status"`
	Cloudflare cloudflared.AuthorizationStatus `json:"cloudflare"`
	Tunnels    struct {
		Total             int       `json:"total"`
		Managed           int       `json:"managed"`
		LocalRunning      int       `json:"localRunning"`
		RemoteKnown       bool      `json:"remoteKnown"`
		RemoteTotal       *int      `json:"remoteTotal"`
		RemoteConnections *int      `json:"remoteConnections"`
		CheckedAt         time.Time `json:"checkedAt"`
		Stale             bool      `json:"stale"`
		Error             string    `json:"error"`
	} `json:"tunnels"`
	Tasks struct {
		Total  int              `json:"total"`
		Active int              `json:"active"`
		Recent []map[string]any `json:"recent"`
	} `json:"tasks"`
}

func TestOverviewAPIPrivacyAndInstanceState(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if w := call(s, "GET", "/api/overview", "", nil, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous overview: %d", w.Code)
	}
	if w := call(s, "POST", "/api/overview", "{}", cookie, "", ""); w.Code != http.StatusForbidden {
		t.Fatalf("overview write bypasses CSRF: %d", w.Code)
	}
	if w := call(s, "POST", "/api/overview", "{}", cookie, csrf, ""); w.Code != http.StatusNotFound {
		t.Fatalf("overview unexpectedly supports writes: %d", w.Code)
	}
	c := a.Config()
	c.Server.Port = 19123
	if _, _, err := a.Patch(c, false); err != nil {
		t.Fatal(err)
	}
	a.Cloudflare.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		t.Error("overview executed an account command")
		return nil, errors.New("unexpected account command")
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		t.Error("overview inspected the binary")
		return "", cloudflared.Capabilities{}, errors.New("unexpected binary inspection")
	}
	const secret = "fixture-overview-authorization-secret"
	ready := make(chan struct{})
	task, err := a.Tasks.Start("cloudflare.login", "account", "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		run.AuthorizationURL("https://dash.cloudflare.com/argotunnel?token=" + secret)
		close(ready)
		<-ctx.Done()
		return map[string]any{"credential": secret}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-ready
	w := call(s, "GET", "/api/overview", "", cookie, "", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	var got overviewFixture
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Version != a.Version || got.Status.InstanceID != a.InstanceID || got.Status.Port != 19119 || got.Status.ConfiguredPort != 19123 || !got.Status.RestartRequired {
		t.Fatalf("incorrect instance state: %+v", got.Status)
	}
	var overview map[string]any
	var status map[string]any
	statusResponse := call(s, "GET", "/api/status", "", cookie, "", "")
	if json.Unmarshal(w.Body.Bytes(), &overview) != nil || json.Unmarshal(statusResponse.Body.Bytes(), &status) != nil || !reflect.DeepEqual(overview["status"], status) {
		t.Fatal("overview instance contract differs from /api/status")
	}
	if got.Tasks.Total != 1 || got.Tasks.Active != 1 || len(got.Tasks.Recent) != 1 || got.Tasks.Recent[0]["taskId"] != task.ID {
		t.Fatalf("incorrect task summary: %+v", got.Tasks)
	}
	for _, field := range []string{"url", "result", "error", "requestHash", "keyHash"} {
		if _, exists := got.Tasks.Recent[0][field]; exists {
			t.Errorf("task summary exposes %s", field)
		}
	}
	if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), csrf) || strings.Contains(w.Body.String(), cookie.Value) {
		t.Fatal("overview exposed a secret")
	}
}

func TestOverviewRemoteObservation(t *testing.T) {
	for _, tc := range []struct {
		name, error string
		known, old  bool
		items       []cloudflared.RemoteTunnel
	}{
		{name: "unknown"},
		{name: "failed-before-observation", error: "fixture remote unavailable"},
		{name: "observed-empty", known: true},
		{name: "connected", known: true, items: []cloudflared.RemoteTunnel{{ID: tunnelID, Name: "remote", Connections: 3, RemoteState: "connected"}}},
		{name: "stale", known: true, old: true, items: []cloudflared.RemoteTunnel{{ID: tunnelID, Name: "remote", Connections: 2, RemoteState: "connected"}}},
		{name: "failed", known: true, error: "fixture remote unavailable", items: []cloudflared.RemoteTunnel{{ID: tunnelID, Name: "remote", Connections: 2, RemoteState: "connected"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, cookie, _ := testServer(t)
			observed := time.Time{}
			if tc.known {
				observed = time.Now().UTC()
			}
			if tc.old {
				observed = observed.Add(-2 * time.Minute)
			}
			remote := cloudflared.RemoteSnapshot{Items: tc.items, CheckedAt: observed, Error: tc.error}
			if err := a.Store.WriteJSON("cloudflare/remote.json", remote); err != nil {
				t.Fatal(err)
			}
			if err := a.Cloudflare.ReloadSnapshot(); err != nil {
				t.Fatal(err)
			}
			cert := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"fixture-zone","accountID":"fixture-account","apiToken":"fixture-cert-secret"}`)})
			if err := a.Store.Write("cloudflare/cert.pem", cert); err != nil {
				t.Fatal(err)
			}
			const localID = "22222222-2222-4333-8444-555555555555"
			state := tunnel.State{ID: localID, Name: "local-only", Revision: 1, Ownership: "managed", RuntimeMode: "process", RuntimeState: "running"}
			if err := a.Store.WriteJSON("tunnels/"+localID+"/state.json", state); err != nil {
				t.Fatal(err)
			}
			w := call(s, "GET", "/api/overview", "", cookie, "", "")
			if w.Code != http.StatusOK {
				t.Fatalf("overview: %d %s", w.Code, w.Body)
			}
			var got overviewFixture
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Tunnels.Total != len(tc.items)+1 || got.Tunnels.Managed != 1 || got.Tunnels.LocalRunning != 0 {
				t.Fatalf("local records confused with remote or actual process: %+v", got.Tunnels)
			}
			if got.Tunnels.RemoteKnown != tc.known || !got.Tunnels.CheckedAt.Equal(observed) || got.Tunnels.Stale != (!tc.known || tc.old || tc.error != "") || got.Tunnels.Error != tc.error {
				t.Fatalf("incorrect observation metadata: %+v", got.Tunnels)
			}
			if !tc.known {
				if got.Tunnels.RemoteTotal != nil || got.Tunnels.RemoteConnections != nil {
					t.Fatal("unobserved remote counts must be null, not zero")
				}
			} else {
				connections := 0
				for _, item := range tc.items {
					connections += item.Connections
				}
				if got.Tunnels.RemoteTotal == nil || *got.Tunnels.RemoteTotal != len(tc.items) || got.Tunnels.RemoteConnections == nil || *got.Tunnels.RemoteConnections != connections {
					t.Fatalf("incorrect remote counts: %+v", got.Tunnels)
				}
			}
			if got.Tasks.Recent == nil || strings.Contains(w.Body.String(), "fixture-cert-secret") {
				t.Fatal("empty tasks must be an array and credentials must remain private")
			}
		})
	}
}
