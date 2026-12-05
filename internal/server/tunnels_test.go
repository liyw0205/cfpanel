package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

const tunnelID = "11111111-2222-4333-8444-555555555555"

func TestTunnelAPILifecycle(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("process fixture requires sh")
	}
	a, s, cookie, csrf := testServer(t)
	// Only the account commands are simulated; start/stop manage a real local process.
	if err := a.Store.Write("bin/cloudflared", []byte("#!"+sh+"\nexec sleep 60\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(a.Store.Path("bin/cloudflared"), 0700); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.11.2", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	cert, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "fixture-cert-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	created, dnsCalls := false, 0
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case slices.Contains(args, "create"):
			created = true
			i := slices.Index(args, "--credentials-file")
			if i < 0 || i+1 >= len(args) {
				return nil, cloudflared.ErrCommand
			}
			data, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
			return nil, os.WriteFile(args[i+1], data, 0600)
		case slices.Contains(args, "list"):
			if created {
				return []byte(`[{"id":"` + tunnelID + `","name":"fixture","connections":[]}]`), nil
			}
			return []byte("[]"), nil
		case slices.Contains(args, "dns"):
			dnsCalls++
			return nil, nil
		case slices.Contains(args, "delete"):
			created = false
			return nil, nil
		default:
			return nil, cloudflared.ErrCommand
		}
	}
	mutate := func(method, path, body string) tasks.Task {
		t.Helper()
		w := call(s, method, path, body, cookie, csrf, "")
		if w.Code != 202 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.ID == "" {
			t.Fatalf("invalid task response: %s (%v)", w.Body, err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w = call(s, "GET", "/api/tasks/"+task.ID, "", cookie, "", "")
			if w.Code != 200 {
				t.Fatalf("task poll: %d %s", w.Code, w.Body)
			}
			if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
				t.Fatal(err)
			}
			switch task.State {
			case "succeeded":
				return task
			case "failed", "partial", "cancelled", "interrupted":
				t.Fatalf("%s %s: task %+v", method, path, task)
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("task did not complete: %+v", task)
		return task
	}
	get := func() tunnel.View {
		t.Helper()
		w := call(s, "GET", "/api/tunnels/"+tunnelID, "", cookie, "", "")
		var item tunnel.View
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &item) != nil {
			t.Fatalf("tunnel details: %d %s", w.Code, w.Body)
		}
		return item
	}
	checkOverview := func(managed, running int) {
		t.Helper()
		w := call(s, "GET", "/api/overview", "", cookie, "", "")
		var got overviewFixture
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("overview: %d %s", w.Code, w.Body)
		}
		if got.Tunnels.Managed != managed || got.Tunnels.LocalRunning != running || got.Tunnels.RemoteConnections == nil || *got.Tunnels.RemoteConnections != 0 {
			t.Fatalf("overview mixed local process with remote connections: %+v", got.Tunnels)
		}
	}
	path := "/api/tunnels/" + tunnelID
	mutate("POST", "/api/tunnels", `{"name":"fixture","originUrl":"http://localhost:8080","protocol":"auto"}`)
	item := get()
	if item.Ownership != "managed" || item.RuntimeState != "stopped" || item.AutoStart || !item.CredentialsPresent || item.Revision != 1 {
		t.Fatalf("created tunnel: %+v", item)
	}
	checkOverview(1, 0)
	mutate("PATCH", path, `{"revision":1,"originUrl":"http://localhost:9090","protocol":"http2","displayName":"local fixture"}`)
	item = get()
	if item.OriginURL != "http://localhost:9090" || item.Protocol != "http2" || item.DisplayName != "local fixture" || item.Revision != 2 || item.RestartRequired {
		t.Fatalf("saved configuration: %+v", item)
	}
	mutate("POST", path+"/start", `{"revision":2}`)
	if item = get(); item.RuntimeState != "running" || item.AutoStart {
		t.Fatalf("started tunnel: %+v", item)
	}
	checkOverview(1, 1)
	mutate("PUT", path+"/autostart", `{"revision":2,"enabled":true}`)
	mutate("POST", path+"/stop", `{"revision":3}`)
	if item = get(); item.RuntimeState != "stopped" || !item.AutoStart || item.Revision != 3 {
		t.Fatalf("stop must preserve startup policy: %+v", item)
	}
	checkOverview(1, 0)
	mutate("POST", path+"/restart", `{"revision":3}`)
	if item = get(); item.RuntimeState != "running" || !item.AutoStart {
		t.Fatalf("restarted tunnel: %+v", item)
	}
	mutate("POST", path+"/stop", `{"revision":3}`)
	mutate("POST", path+"/dns", `{"revision":3,"domain":"fixture.example.com"}`)
	if item = get(); item.Revision != 4 || !slices.Contains(item.DNSRoutes, "fixture.example.com") {
		t.Fatalf("DNS route not saved: %+v", item)
	}
	deleted := mutate("DELETE", path, `{"revision":4,"confirmName":"fixture"}`)
	if deleted.Result["remoteDeleted"] != true || deleted.Result["localCleaned"] != true || deleted.Result["dnsPreserved"] != true {
		t.Fatalf("deletion result: %+v", deleted)
	}
	w := call(s, "GET", "/api/tunnels", "", cookie, "", "")
	var list struct {
		Items []tunnel.View `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 0 {
		t.Fatalf("deleted tunnel remains in list: %d %s", w.Code, w.Body)
	}
	checkOverview(0, 0)
	if _, err := os.Stat(a.Store.Path("tunnels/" + tunnelID)); !os.IsNotExist(err) {
		t.Fatalf("local tunnel directory remains: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if created || dnsCalls != 1 {
		t.Fatalf("remote fixture state: created=%v DNS calls=%d", created, dnsCalls)
	}
}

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
