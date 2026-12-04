package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

const tunnelID = "11111111-2222-4333-8444-555555555555"

func TestTunnelAPIIntegrationAndInputGuards(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.11.2", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	cert, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "fixture-cert-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})); err != nil {
		t.Fatal(err)
	}
	created := false
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		if slices.Contains(args, "create") {
			created = true
			i := slices.Index(args, "--credentials-file")
			data, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
			return nil, os.WriteFile(args[i+1], data, 0600)
		}
		if created {
			return []byte(`[{"id":"` + tunnelID + `","name":"fixture","connections":[],"token":"never-export"}]`), nil
		}
		return []byte("[]"), nil
	}
	w := call(s, "POST", "/api/tunnels", `{"name":"fixture","originUrl":"http://localhost:8080","protocol":"auto"}`, cookie, csrf, "")
	if w.Code != 202 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var started tasks.Task
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		task, err := a.Tasks.Get(started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if task.State == "succeeded" {
			break
		}
		if task.State == "failed" || task.State == "partial" {
			t.Fatalf("create task: %+v", task)
		}
		time.Sleep(time.Millisecond)
	}
	task, _ := a.Tasks.Get(started.ID)
	if task.State != "succeeded" {
		t.Fatal("create did not complete")
	}
	w = call(s, "GET", "/api/tunnels", "", cookie, "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ownership":"managed"`) || strings.Contains(w.Body.String(), "never-export") || strings.Contains(w.Body.String(), "TunnelSecret") {
		t.Fatalf("unsafe or incomplete list: %s", w.Body)
	}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/tunnels/" + tunnelID + "/start", `{"revision":9}`, 409},
		{"POST", "/api/tunnels/" + tunnelID + "/stop", `{"revision":9}`, 409},
		{"PUT", "/api/tunnels/" + tunnelID + "/autostart", `{"revision":9,"enabled":true}`, 409},
		{"DELETE", "/api/tunnels/" + tunnelID, `{"revision":1,"confirmName":"wrong"}`, 400},
		{"POST", "/api/tunnels/" + tunnelID + "/dns", `{"revision":1,"domain":"fixture.example.com","overwrite":true}`, 400},
		{"POST", "/api/tunnels/" + tunnelID + "/dns", `{"revision":1,"domain":"invalid"}`, 400},
		{"GET", "/api/tunnels/" + tunnelID + "/logs?limit=1001", "", 400},
		{"GET", "/api/tunnels/" + tunnelID + "/logs/events?limit=0", "", 400},
	} {
		w = call(s, test.method, test.path, test.body, cookie, csrf, "")
		if w.Code != test.status {
			t.Errorf("%s %s: %d %s", test.method, test.path, w.Code, w.Body)
		}
	}
	if len(a.Tasks.List()) != 1 {
		t.Fatal("invalid mutation created tasks")
	}
}
