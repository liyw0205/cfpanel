package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestTunnelMaintenanceAPISecurityArchiveAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: "http://localhost:8080", ConfigMode: "simple", Protocol: "auto", Ownership: "managed", Revision: 1, RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	cert, _ := json.Marshal(cloudflared.OriginCert{AccountID: strings.Repeat("a", 32), ZoneID: strings.Repeat("b", 32), APIToken: "fixture-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})); err != nil {
		t.Fatal(err)
	}
	credentials, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err := a.Store.Write("tunnels/"+tunnelID+"/credentials.json", credentials); err != nil {
		t.Fatal(err)
	}
	path := "/api/tunnels/" + tunnelID
	if w := call(s, "GET", path+"/archive?revision=1", "", nil, "", ""); w.Code != 401 {
		t.Fatal("anonymous archive exposed", w.Code)
	}
	if w := call(s, "POST", path+"/history", `{"revision":1}`, cookie, "", ""); w.Code != 403 {
		t.Fatal("missing CSRF accepted", w.Code)
	}
	w := call(s, "PATCH", path, `{"revision":1,"originUrl":"http://localhost:9090"}`, cookie, csrf, "")
	var task tasks.Task
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 202 || waitTask(t, a.Tasks, task.ID).State != "succeeded" {
		t.Fatal(w.Code, w.Body)
	}
	w = call(s, "GET", path+"/history", "", cookie, "", "")
	var history struct {
		Items []tunnel.ConfigurationSnapshot `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history.Items) != 1 {
		t.Fatal(w.Code, w.Body)
	}
	w = call(s, "GET", path+"/history/"+history.Items[0].ID+"?revision=1", "", cookie, "", "")
	if w.Code != 409 {
		t.Fatal("stale history preview accepted", w.Code)
	}
	w = call(s, "POST", path+"/history/"+history.Items[0].ID+"/rollback", `{"revision":2,"confirm":false}`, cookie, csrf, "")
	if w.Code != 400 {
		t.Fatal("unconfirmed rollback accepted", w.Code)
	}
	w = call(s, "GET", path+"/archive?revision=2&includeCredentials=true", "", cookie, "", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatal(w.Code, w.Body)
	}
	archive := append([]byte{}, w.Body.Bytes()...)
	upload := func(endpoint string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		file, _ := writer.CreateFormFile("file", "fixture.zip")
		_, _ = file.Write(archive)
		_ = writer.Close()
		req := httptest.NewRequest(http.MethodPost, "http://panel.test"+endpoint, &body)
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("X-CSRF-Token", csrf)
		res := httptest.NewRecorder()
		s.ServeHTTP(res, req)
		return res
	}
	w = upload(path + "/archive/preview?revision=2")
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	task = waitTask(t, a.Tasks, task.ID)
	if task.State != "succeeded" || task.Result["hasCredentials"] != true {
		t.Fatal(task)
	}
	encoded, _ := json.Marshal(task.Result)
	if bytes.Contains(encoded, []byte("TunnelSecret")) {
		t.Fatal("credential leaked through preview")
	}
	w = upload(path + "/archive/restore?revision=2&confirm=true&configuration=false&credentials=true&archiveHash=" + task.Result["archiveHash"].(string))
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 202 || waitTask(t, a.Tasks, task.ID).State != "succeeded" {
		t.Fatal(w.Code, w.Body)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	if files["tunnels/"+tunnelID+"/history.json"] == nil || a.Config().SchemaVersion != 55 {
		t.Fatal("history missing from protected backup")
	}
	packed, err := backup.Pack(files, "v0.78.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("backup cannot restore own history", err)
	}
	var cfg map[string]any
	_ = json.Unmarshal(files["config.json"], &cfg)
	cfg["schemaVersion"] = 54
	files["config.json"], _ = json.Marshal(cfg)
	packed, _ = backup.Pack(files, "v0.77.0")
	if _, err := a.ValidateBackup(packed); err == nil {
		t.Fatal("unprotected history backup accepted")
	}
	unknown, err := a.Tasks.Start("tunnel.remote.configure", tunnelID, "", nil, func(_ context.Context, _ *tasks.Run) (map[string]any, error) {
		return nil, a.Store.WriteJSON("tunnels/"+tunnelID+"/remote-operation.json", map[string]any{"schema": 1, "id": tunnelID})
	})
	if err != nil || waitTask(t, a.Tasks, unknown.ID).State != "succeeded" {
		t.Fatal(err)
	}
	if err := a.Tunnels.WithConfigurationRestore(context.Background(), func() error { t.Fatal("restored over pending remote operation"); return nil }); err == nil {
		t.Fatal("pending remote operation ignored")
	}
}

func TestRemoteTunnelAPITokenSecurityAndConfiguration(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	identity := strings.Repeat("a", 32)
	if err := a.Accounts.SetIdentity("legacy", identity); err != nil {
		t.Fatal(err)
	}
	cert, _ := json.Marshal(cloudflared.OriginCert{AccountID: identity, ZoneID: strings.Repeat("b", 32), APIToken: "fixture-secret"})
	if err := a.Store.Write("cloudflare/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})); err != nil {
		t.Fatal(err)
	}
	state := tunnel.State{ID: tunnelID, AccountID: "legacy", Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", Ownership: "managed", Revision: 1, RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	version := 1
	current := json.RawMessage(`{"ingress":[{"hostname":"app.example.com","service":"http://localhost:80"},{"service":"http_status:404"}]}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("wrong upstream authorization")
		}
		if r.Method == http.MethodPut {
			var body struct {
				Config json.RawMessage `json:"config"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid upstream config")
			}
			current = body.Config
			version++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"account_id": identity, "tunnel_id": tunnelID, "source": "cloudflare", "version": version, "config": current}})
	}))
	defer upstream.Close()
	a.Cloudflare.DNSAPIBase = upstream.URL
	path := "/api/tunnels/" + tunnelID
	for _, endpoint := range []string{"/token/import", "/remote/configuration", "/remote/configuration/verify"} {
		if w := call(s, "POST", path+endpoint, `{}`, nil, csrf, ""); w.Code != 401 {
			t.Fatal("anonymous endpoint accepted", endpoint, w.Code)
		}
		if w := call(s, "POST", path+endpoint, `{}`, cookie, "", ""); w.Code != 403 {
			t.Fatal("missing CSRF accepted", endpoint, w.Code)
		}
	}
	tokenData, _ := json.Marshal(map[string]string{"a": identity, "s": base64.StdEncoding.EncodeToString(make([]byte, 32)), "t": tunnelID})
	token := base64.StdEncoding.EncodeToString(tokenData)
	body, _ := json.Marshal(map[string]any{"revision": 1, "token": token, "protocol": "auto", "confirmAdopt": true})
	mutate := func(method, endpoint, body string) tasks.Task {
		t.Helper()
		w := call(s, method, path+endpoint, body, cookie, csrf, "")
		var task tasks.Task
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &task) != nil {
			t.Fatal(w.Code, w.Body)
		}
		task = waitTask(t, a.Tasks, task.ID)
		if task.State != "succeeded" {
			t.Fatal(task)
		}
		return task
	}
	importTask := mutate("POST", "/token/import", string(body))
	stored, err := a.Store.Read("tunnels/"+tunnelID+"/credentials.json", cloudflared.CredentialLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cloudflared.ParseTunnelCredentials(stored, tunnelID); err != nil {
		t.Fatal(err)
	}
	task := mutate("POST", "/remote/configuration", `{}`)
	routing := task.Result["routing"].(map[string]any)
	routing["ingress"].(map[string]any)["rules"].([]any)[0].(map[string]any)["service"] = "http://localhost:9090"
	body, _ = json.Marshal(map[string]any{"revision": 2, "version": task.Result["version"], "digest": task.Result["digest"], "routing": routing})
	result := mutate("PATCH", "/remote/configuration", string(body))
	if result.Result["remoteVerified"] != true || version != 2 {
		t.Fatal(result)
	}
	entries, err := a.Store.Read("tasks/"+importTask.ID+".json", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(entries, []byte(token)) || bytes.Contains(entries, []byte("TunnelSecret")) {
		t.Fatal("run token leaked to persisted task")
	}
	w := call(s, "GET", "/api/tasks", "", cookie, "", "")
	if bytes.Contains(w.Body.Bytes(), []byte(token)) || bytes.Contains(w.Body.Bytes(), []byte("TunnelSecret")) {
		t.Fatal("run token leaked to task API")
	}
}
