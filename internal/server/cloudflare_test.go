package server

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestAuthorizationTaskPrivacyAndCancellation(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.11.2", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	a.Cloudflared.Invalidate()
	old := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"test-zone","accountID":"test-account","apiToken":"fixture-secret"}`)})
	if err := a.Store.Write("cloudflare/cert.pem", old); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	a.Cloudflare.Execute = func(ctx context.Context, _ string, _ string, _ []string, line func(string)) ([]byte, error) {
		line("https://evil.test/login?secret=not-a-link")
		line("https://dash.cloudflare.com/argotunnel?callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Ffixture")
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	w := call(s, "POST", "/api/cloudflare/login", `{"force":true}`, cookie, csrf, "")
	if w.Code != 202 {
		t.Fatalf("login task: %d %s", w.Code, w.Body)
	}
	var task tasks.Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("login not started")
	}
	if w := call(s, "GET", "/api/cloudflare/login/"+task.ID, "", nil, "", ""); w.Code != 401 {
		t.Fatal("anonymous auth URL readable")
	}
	w = call(s, "GET", "/api/cloudflare/login/"+task.ID, "", cookie, "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "dash.cloudflare.com") || strings.Contains(w.Body.String(), "evil.test") {
		t.Fatal("invalid authorization URL handling")
	}
	b, err := a.Store.Read("tasks/"+task.ID+".json", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "callback") || strings.Contains(string(b), "fixture-secret") {
		t.Fatal("secret persisted in task")
	}
	if w := call(s, "POST", "/api/tasks/"+task.ID+"/cancel", "", cookie, csrf, ""); w.Code != 200 {
		t.Fatal("cancel failed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		item, _ := a.Tasks.Get(task.ID)
		if item.State == "cancelled" {
			if item.URL != "" {
				t.Fatal("completed URL retained")
			}
			current, _ := a.Store.Read("cloudflare/cert.pem", cloudflared.CredentialLimit)
			if !bytes.Equal(current, old) {
				t.Fatal("cancel removed old cert")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("cancel did not finish")
}

func TestLoginRequiresExplicitReauthorizationWithExistingCertificate(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	cert := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"test-zone","accountID":"test-account","apiToken":"fixture-secret"}`)})
	if err := a.Store.Write("cloudflare/cert.pem", cert); err != nil {
		t.Fatal(err)
	}
	called := false
	a.Cloudflare.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		called = true
		return nil, nil
	}
	for _, path := range []string{"/api/cloudflare/login", "/api/cloudflare/accounts/legacy/login"} {
		t.Run(path, func(t *testing.T) {
			w := call(s, "POST", path, `{}`, cookie, csrf, "http://panel.test")
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"authorization_exists"`) {
				t.Fatalf("login without explicit reauthorization: %d %s", w.Code, w.Body)
			}
		})
	}
	if called {
		t.Fatal("existing certificate started another Cloudflare login")
	}
}

func TestTokenAuthorizationCreatesLocalCloudflaredCredentialWithoutLoggingToken(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.11.2", cloudflared.Capabilities{JSON: true, NoAutoUpdate: true}, nil
	}
	a.Cloudflared.Invalidate()
	accountID, zoneID, token := strings.Repeat("a", 32), strings.Repeat("b", 32), "cfut-secret-fixture-not-for-logs"
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		if slices.Contains(args, token) {
			t.Errorf("API Token was passed directly as a cloudflared argument")
		}
		return []byte("[]"), nil
	}
	body, err := json.Marshal(map[string]string{"accountId": accountID, "zoneId": zoneID, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	w := call(s, "POST", "/api/cloudflare/accounts/legacy/token", string(body), cookie, csrf, "http://panel.test")
	if w.Code != http.StatusAccepted {
		t.Fatalf("token authorization was not accepted: %d %s", w.Code, w.Body)
	}
	var created tasks.Task
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		created, err = a.Tasks.Get(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if created.State == "succeeded" || created.State == "failed" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if created.State != "succeeded" {
		t.Fatalf("token authorization failed: %+v", created)
	}
	data, err := a.Store.Read("cloudflare/cert.pem", cloudflared.CredentialLimit)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := cloudflared.ParseOriginCert(data)
	if err != nil || cert.APIToken != token || cert.AuthMethod != "api_token" {
		t.Fatalf("token credential was not saved: %+v, %v", cert, err)
	}
	status := a.Accounts.Status(cloudflared.LegacyAccountID)
	if status.State != "authorized" || status.AuthMethod != "api_token" || status.AccountID != accountID || status.ZoneID != zoneID {
		t.Fatalf("token authorization status not reflected: %+v", status)
	}
	taskData, err := a.Store.Read("tasks/"+created.ID+".json", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(taskData), token) {
		t.Fatal("API Token was persisted in task logs")
	}
}

func TestCredentialUploadLimits(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	for _, mode := range []string{"invalid", "large", "multiple"} {
		t.Run(mode, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", "../../cert.pem")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "large" {
				part.Write(make([]byte, cloudflared.CredentialLimit+1))
			} else {
				part.Write([]byte("invalid certificate"))
			}
			if mode == "multiple" {
				part, _ = writer.CreateFormFile("file", "another.pem")
				part.Write([]byte("invalid"))
			}
			writer.Close()
			r := httptest.NewRequest("POST", "http://panel.test/api/cloudflare/cert/import", &body)
			r.AddCookie(cookie)
			r.Header.Set("X-CSRF-Token", csrf)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			want := http.StatusBadRequest
			if mode == "large" {
				want = http.StatusRequestEntityTooLarge
			}
			if w.Code != want {
				t.Fatalf("upload %s: %d %s", mode, w.Code, w.Body)
			}
		})
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("invalid upload created a task")
	}
}

func TestAccountDeleteRequiresConfirmationAndOnlyBlocksPersistentBindings(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	profile, err := a.Accounts.Create("Remote only")
	if err != nil {
		t.Fatal(err)
	}
	remoteID := "11111111-2222-4333-8444-555555555555"
	if err := a.Store.WriteJSON("cloudflare/accounts/"+profile.ID+"/remote.json", cloudflared.RemoteSnapshot{Items: []cloudflared.RemoteTunnel{{ID: remoteID, Name: "remote-only"}}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Accounts.Reload(); err != nil {
		t.Fatal(err)
	}
	path := "/api/cloudflare/accounts/" + profile.ID
	if w := call(s, "DELETE", path, `{}`, cookie, csrf, "http://panel.test"); w.Code != 400 {
		t.Fatalf("account removal did not require confirmation: %d %s", w.Code, w.Body)
	}
	body, _ := json.Marshal(map[string]any{"confirm": true, "revision": profile.Revision + 1})
	if w := call(s, "DELETE", path, string(body), cookie, csrf, "http://panel.test"); w.Code != 409 {
		t.Fatalf("stale account revision accepted: %d %s", w.Code, w.Body)
	}
	body, _ = json.Marshal(map[string]any{"confirm": true, "revision": profile.Revision})
	if w := call(s, "DELETE", path, string(body), cookie, csrf, "http://panel.test"); w.Code != 200 {
		t.Fatalf("unbound remote tunnel incorrectly blocked local profile removal: %d %s", w.Code, w.Body)
	}

	bound, err := a.Accounts.Create("Locally bound")
	if err != nil {
		t.Fatal(err)
	}
	state := tunnel.State{ID: remoteID, AccountID: bound.ID, Name: "managed", Revision: 1, Ownership: "managed"}
	if err := a.Store.WriteJSON("tunnels/"+remoteID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(map[string]any{"confirm": true, "revision": bound.Revision})
	if w := call(s, "DELETE", "/api/cloudflare/accounts/"+bound.ID, string(body), cookie, csrf, "http://panel.test"); w.Code != 409 || !strings.Contains(w.Body.String(), "account_in_use") {
		t.Fatalf("persistent tunnel binding did not block removal: %d %s", w.Code, w.Body)
	}
}

func TestDNSAccountAPIKeepsTokensAndRecordValuesOutOfTaskLogs(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID := strings.Repeat("a", 32)
	zoneID := strings.Repeat("b", 32)
	recordID := strings.Repeat("c", 32)
	if err := a.Accounts.SetIdentity(cloudflared.LegacyAccountID, accountID); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/client/v4/user/tokens/verify":
			_, _ = w.Write([]byte(`{"success":true,"result":{"status":"active"}}`))
		case "/client/v4/zones":
			if r.URL.Query().Get("account.id") != accountID {
				http.Error(w, "zone query was not scoped", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + zoneID + `","name":"example.com","status":"active","account":{"id":"` + accountID + `"}}],"result_info":{"page":1,"per_page":20,"total_pages":1,"total_count":1}}`))
		case "/client/v4/zones/" + zoneID + "/dns_records":
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"` + recordID + `","type":"TXT","name":"secret.example.com","content":"fixture-record-secret","ttl":1,"proxied":false}],"result_info":{"page":1,"per_page":50,"total_pages":1,"total_count":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	a.Cloudflare.DNSAPIBase = upstream.URL + "/client/v4"

	response := call(s, "PUT", "/api/cloudflare/accounts/legacy/dns-token", `{"token":"fixture-dns-token","revision":0}`, cookie, csrf, "http://panel.test")
	if response.Code != http.StatusAccepted {
		t.Fatalf("configure DNS token: %d %s", response.Code, response.Body)
	}
	var tokenTask tasks.Task
	if err := json.Unmarshal(response.Body.Bytes(), &tokenTask); err != nil {
		t.Fatal(err)
	}
	if task := waitForTask(t, a.Tasks, tokenTask.ID); task.State != "succeeded" {
		t.Fatalf("token verification task: %+v", task)
	}
	status := call(s, "GET", "/api/cloudflare/accounts/legacy/dns-token", "", cookie, "", "")
	if status.Code != http.StatusOK || strings.Contains(status.Body.String(), "fixture-dns-token") {
		t.Fatalf("public DNS token status leaked the token: %d %s", status.Code, status.Body)
	}
	zones := call(s, "GET", "/api/cloudflare/accounts/legacy/zones", "", cookie, "", "")
	if zones.Code != http.StatusOK || !strings.Contains(zones.Body.String(), zoneID) {
		t.Fatalf("cached zones unavailable: %d %s", zones.Code, zones.Body)
	}
	response = call(s, "POST", "/api/cloudflare/accounts/legacy/zones/"+zoneID+"/records/refresh", `{"page":1,"type":"TXT"}`, cookie, csrf, "http://panel.test")
	if response.Code != http.StatusAccepted {
		t.Fatalf("refresh DNS records: %d %s", response.Code, response.Body)
	}
	var recordTask tasks.Task
	if err := json.Unmarshal(response.Body.Bytes(), &recordTask); err != nil {
		t.Fatal(err)
	}
	if task := waitForTask(t, a.Tasks, recordTask.ID); task.State != "succeeded" {
		t.Fatalf("record refresh task: %+v", task)
	}
	if recordTask.Automatic {
		t.Fatal("manual refresh was marked automatic")
	}
	for _, endpoint := range []string{"/api/cloudflare/accounts/legacy/zones/refresh", "/api/cloudflare/accounts/legacy/zones/" + zoneID + "/records/refresh"} {
		response := call(s, "POST", endpoint, `{"page":1,"automatic":true}`, cookie, csrf, "http://panel.test")
		if response.Code != http.StatusAccepted {
			t.Fatalf("automatic refresh: %d %s", response.Code, response.Body)
		}
		var automatic tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &automatic); err != nil {
			t.Fatal(err)
		}
		if task := waitForTask(t, a.Tasks, automatic.ID); task.State != "succeeded" || !task.Automatic {
			t.Fatalf("automatic DNS refresh task: %+v", task)
		}
	}
	for _, task := range a.Tasks.List() {
		data, err := json.Marshal(task)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "fixture-dns-token") || strings.Contains(string(data), "fixture-record-secret") {
			t.Fatalf("secret data escaped into task %s", task.ID)
		}
	}
	records := call(s, "GET", "/api/cloudflare/accounts/legacy/zones/"+zoneID+"/records?type=TXT", "", cookie, "", "")
	if records.Code != http.StatusOK || !strings.Contains(records.Body.String(), "fixture-record-secret") {
		t.Fatalf("cached DNS records unavailable: %d %s", records.Code, records.Body)
	}
}

func waitForTask(t *testing.T, manager *tasks.Manager, id string) tasks.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		item, err := manager.Get(id)
		if err == nil && !slices.Contains([]string{"queued", "running", "waiting_user", "cancelling"}, item.State) {
			return item
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("task %s did not finish", id)
	return tasks.Task{}
}
