package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestBackupAPIExportUploadRestoreAndIdentity(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	state := tunnel.State{ID: tunnelID, Name: "fixture", OriginURL: "http://localhost:8080", Protocol: "http2", Revision: 3, Ownership: "managed", RuntimeMode: "process", RuntimeState: "stopped", DNSRoutes: []string{"old.example.com"}}
	cert, _ := json.Marshal(cloudflared.OriginCert{ZoneID: "zone", AccountID: strings.Repeat("a", 32), APIToken: "private-fixture"})
	cert = pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert})
	credential, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	for name, b := range map[string][]byte{"cloudflare/cert.pem": cert, "tunnels/" + tunnelID + "/credentials.json": credential} {
		if err := a.Store.Write(name, b); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	authBefore, _ := a.Store.Read("auth.json", backup.MaxFileSize)
	controlBefore, _ := a.Store.Read("control.key", 1024)
	mutate := func(method, path, body string) tasks.Task {
		t.Helper()
		w := call(s, method, path, body, cookie, csrf, "")
		if w.Code != 202 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(w.Body.Bytes(), &task)
		return waitTask(t, a.Tasks, task.ID)
	}
	task := mutate("POST", "/api/backups", "{}")
	if task.State != "succeeded" {
		t.Fatalf("create: %+v", task)
	}
	items, _ := a.Backups.List()
	if len(items) != 1 {
		t.Fatal("missing backup")
	}
	path := "/api/backups/" + items[0].ID
	if w := call(s, "GET", path+"/download", "", nil, "", ""); w.Code != 401 {
		t.Fatal("anonymous backup download")
	}
	if w := call(s, "POST", path+"/restore", `{"confirm":true}`, cookie, "", ""); w.Code != 403 {
		t.Fatal("restore missing CSRF")
	}
	if w := call(s, "POST", path+"/restore", `{"confirm":false}`, cookie, csrf, ""); w.Code != 400 {
		t.Fatal("restore missing confirmation")
	}
	w := call(s, "GET", path+"/download", "", cookie, "", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatal("download")
	}
	data := bytes.Clone(w.Body.Bytes())
	files, _, err := backup.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if files["auth.json"] != nil || files["control.key"] != nil || !bytes.Equal(files["cloudflare/cert.pem"], cert) {
		t.Fatal("archive scope")
	}
	state.OriginURL = "http://localhost:9999"
	state.AutoStart = true
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	task = mutate("POST", path+"/restore", `{"confirm":true}`)
	if task.State != "failed" || !strings.Contains(task.Error, "stop all managed tunnels") {
		t.Fatalf("active policy guard: %+v", task)
	}
	state.AutoStart = false
	state.Revision = 8
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	cfg := a.Config()
	cfg.Server.Port = 19200
	cfg.TunnelDefaults.Protocol = "quic"
	if _, _, err := a.Patch(cfg, true); err != nil {
		t.Fatal(err)
	}
	task = mutate("POST", path+"/restore", `{"confirm":true}`)
	if task.State != "succeeded" {
		t.Fatalf("restore: %+v", task)
	}
	item, err := a.Tunnels.Get(tunnelID)
	if err != nil || item.OriginURL != "http://localhost:8080" || item.AutoStart || item.RuntimeState != "stopped" || item.ConfigState != "valid" || item.Revision <= state.Revision {
		t.Fatalf("restored tunnel: %+v %v", item, err)
	}
	generated, _ := a.Store.Read("tunnels/"+tunnelID+"/config.yml", backup.MaxFileSize)
	if !bytes.Contains(generated, []byte(a.Store.Dir)) {
		t.Fatal("credentials path not rebuilt")
	}
	if a.Config().Server.Port != 19200 || a.Config().TunnelDefaults.Protocol != "auto" {
		t.Fatal("settings/host retention")
	}
	authAfter, _ := a.Store.Read("auth.json", backup.MaxFileSize)
	controlAfter, _ := a.Store.Read("control.key", 1024)
	if !bytes.Equal(authBefore, authAfter) || !bytes.Equal(controlBefore, controlAfter) {
		t.Fatal("restore changed identity")
	}
	upload := func(restore bool) tasks.Task {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "fixture.zip")
		_, _ = part.Write(data)
		_ = writer.Close()
		target := "http://panel.test/api/backups/upload"
		if restore {
			target += "?restore=true&confirm=true"
		}
		r := httptest.NewRequest("POST", target, &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 202 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
		var next tasks.Task
		_ = json.Unmarshal(w.Body.Bytes(), &next)
		return waitTask(t, a.Tasks, next.ID)
	}
	if task = upload(false); task.State != "succeeded" {
		t.Fatalf("upload save: %+v", task)
	}
	if task = upload(true); task.State != "succeeded" {
		t.Fatalf("upload restore: %+v", task)
	}
	localPath := filepath.Join(t.TempDir(), "local.zip")
	if err := os.WriteFile(localPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"path": localPath, "restore": false})
	if task = mutate("POST", "/api/backups/import", string(body)); task.State != "succeeded" {
		t.Fatalf("local import: %+v", task)
	}
	body, _ = json.Marshal(map[string]any{"path": localPath, "restore": true, "confirm": true})
	if task = mutate("POST", "/api/backups/import", string(body)); task.State != "succeeded" {
		t.Fatalf("local restore: %+v", task)
	}
	w = call(s, "GET", "/api/backups/browse?path="+filepath.Dir(localPath), "", cookie, "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "local.zip") {
		t.Fatalf("local chooser: %d %s", w.Code, w.Body)
	}
	w = call(s, "DELETE", path, "", cookie, csrf, "")
	if w.Code != 200 {
		t.Fatal("delete backup")
	}
	if w = call(s, "GET", path+"/download", "", cookie, "", ""); w.Code != 404 {
		t.Fatal("deleted backup download")
	}
	if err := a.Cloudflare.ReloadSnapshot(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Stat(backup.Journal); !os.IsNotExist(err) {
		t.Fatal("completed restore left journal")
	}
}

func TestBackupFiltersRemovedDNSIntentsAndPreservesExistingLocalState(t *testing.T) {
	a, _, _, _ := testServer(t)
	identity := strings.Repeat("a", 32)
	if err := a.Accounts.SetIdentity(cloudflared.LegacyAccountID, identity); err != nil {
		t.Fatal(err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	original, err := backup.Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	intent := []byte(`{"schema":1,"items":[
{"id":"111111111111111111111111","accountId":"` + identity + `","zoneId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","zoneName":"example.com","operation":"create","name":"www.example.com","type":"A","desired":{"type":"A","name":"www.example.com","content":"203.0.113.10","ttl":1,"proxied":false},"createdAt":"2026-01-01T00:00:00Z","state":"needs_review"},
{"id":"222222222222222222222222","accountId":"` + identity + `","zoneId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","zoneName":"example.com","recordId":"cccccccccccccccccccccccccccccccc","operation":"update","name":"_sip._tcp.example.com","type":"SRV","expectedFingerprint":"` + strings.Repeat("d", 64) + `","desired":{"type":"SRV","name":"_sip._tcp.example.com","data":{"target":".","port":0,"weight":0,"priority":0},"ttl":300,"proxied":false},"preserved":{"comment":"fixture owner","tags":["owner:fixture"],"settings":{}},"createdAt":"2026-01-01T00:00:00Z","state":"needs_review"},
{"id":"333333333333333333333333","accountId":"` + identity + `","zoneId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","zoneName":"example.com","operation":"create","name":"web.example.com","type":"HTTPS","desired":{"type":"HTTPS","name":"web.example.com","data":{"priority":1,"target":".","value":"alpn=\"h2\" port=\"443\""},"ttl":300,"proxied":false},"createdAt":"2026-01-01T00:00:00Z","state":"needs_review"},
{"id":"444444444444444444444444","accountId":"` + identity + `","zoneId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","zoneName":"example.com","operation":"create","name":"_https._tcp.example.com","type":"URI","desired":{"type":"URI","name":"_https._tcp.example.com","data":{"weight":20,"target":"https://example.net/path"},"priority":10,"ttl":300,"proxied":false},"createdAt":"2026-01-01T00:00:00Z","state":"needs_review"}
]}`)
	if err := a.Store.Write("cloudflare/dns-write-intents.json", intent); err != nil {
		t.Fatal(err)
	}
	legacyToken := []byte(`{"schema":1,"token":"local-fixture-token"}`)
	if err := a.Store.Write("cloudflare/api-token.json", legacyToken); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(context.Background(), original); err != cloudflared.ErrDNSWriteReviewRequired {
		t.Fatalf("restore ignored an unresolved legacy DNS write: %v", err)
	}
	if got, err := a.Store.Read("cloudflare/dns-write-intents.json", backup.MaxFileSize); err != nil || !bytes.Equal(got, intent) {
		t.Fatalf("restore changed existing local DNS intent: %v", err)
	}
	if got, err := a.Store.Read("cloudflare/api-token.json", backup.MaxFileSize); err != nil || !bytes.Equal(got, legacyToken) {
		t.Fatalf("restore changed existing local API token file: %v", err)
	}
	files["cloudflare/dns-write-intents.json"] = intent
	files["cloudflare/api-token.json"] = legacyToken
	archive, err := backup.Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := a.ValidateBackup(archive)
	if err != nil || !bytes.Equal(filtered["cloudflare/dns-write-intents.json"], intent) || filtered["cloudflare/api-token.json"] != nil {
		t.Fatalf("legacy DNS protection or removed API token handling mismatch: %v", err)
	}
	other, _, _, _ := testServer(t)
	if err := other.Store.Write("cloudflare/api-token.json", legacyToken); err != nil {
		t.Fatal(err)
	}
	if err := other.RestoreBackup(context.Background(), archive); err != nil {
		t.Fatal(err)
	}
	if got, err := other.Store.Read("cloudflare/dns-write-intents.json", backup.MaxFileSize); err != nil || !bytes.Equal(got, intent) {
		t.Fatalf("legacy DNS protection state was not restored: %v", err)
	}
	if got, err := other.Store.Read("cloudflare/api-token.json", backup.MaxFileSize); err != nil || !bytes.Equal(got, legacyToken) {
		t.Fatalf("restore changed existing local API token file: %v", err)
	}
}

func TestBackupTaskExcludesConcurrentMutations(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	release := make(chan struct{})
	defer close(release)
	_, err := a.Tasks.Start("backup.restore", "backups", "", nil, func(ctx context.Context, _ *tasks.Run) (map[string]any, error) {
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"tunnel.start", "cloudflare.dns", "cloudflared.install"} {
		if _, err := a.Tasks.Start(kind, "other", "", nil, func(context.Context, *tasks.Run) (map[string]any, error) { return nil, nil }); err != tasks.ErrBusy {
			t.Fatalf("concurrent %s: %v", kind, err)
		}
	}
	if w := call(s, "PATCH", "/api/config", "{}", cookie, csrf, ""); w.Code != 409 {
		t.Fatal("config write during restore")
	}
	if w := call(s, "GET", "/api/backups", "", cookie, "", ""); w.Code != 200 {
		t.Fatal("backup list blocked")
	}
}

func TestBackupPendingRollbackBlocksWrites(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	original, err := a.Store.Read("config.json", backup.MaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.WriteJSON(backup.Journal, map[string]*[]byte{"config.json": &original}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/backups", "/api/tunnels/refresh", "/api/panel-update/install", "/api/cloudflare/logout"} {
		w := call(s, "POST", path, "{}", cookie, csrf, "")
		if w.Code != 409 || !strings.Contains(w.Body.String(), "recovery_required") {
			t.Fatalf("pending rollback %s: %d %s", path, w.Code, w.Body)
		}
	}
	if _, _, err := a.Patch(a.Config(), true); err != backup.ErrRecoveryRequired {
		t.Fatalf("direct config mutation: %v", err)
	}
	if w := call(s, "GET", "/api/backups", "", cookie, "", ""); w.Code != 200 {
		t.Fatal("pending rollback blocks inspection")
	}
	if err := backup.Recover(a.Store); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestorePreservesCurrentAuthorization(t *testing.T) {
	a, _, _, _ := testServer(t)
	certJSON, _ := json.Marshal(cloudflared.OriginCert{ZoneID: "zone", AccountID: strings.Repeat("a", 32), APIToken: "private-fixture"})
	cert := pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: certJSON})
	if err := a.Store.Write("cloudflare/cert.pem", cert); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(cert)
	snapshot := cloudflared.RemoteSnapshot{Items: []cloudflared.RemoteTunnel{}, CheckedAt: time.Now().UTC(), CertificateHash: hex.EncodeToString(hash[:])}
	if err := a.Store.WriteJSON("cloudflare/remote.json", snapshot); err != nil {
		t.Fatal(err)
	}
	if err := a.Cloudflare.ReloadSnapshot(); err != nil {
		t.Fatal(err)
	}
	for _, includeCert := range []bool{true, false} {
		files, err := backup.Collect(a.Store)
		if err != nil {
			t.Fatal(err)
		}
		if !includeCert {
			delete(files, "cloudflare/cert.pem")
		}
		data, err := backup.Pack(files, "v0.5.0")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.RestoreBackup(context.Background(), data); err != nil {
			t.Fatal(err)
		}
		current, _ := a.Store.Read("cloudflare/cert.pem", backup.MaxFileSize)
		if !bytes.Equal(current, cert) || a.Cloudflare.Status().State != "authorized" {
			t.Fatalf("restore changed current authorization (certificate included=%v)", includeCert)
		}
	}
	if err := a.Store.Write("tunnels/"+tunnelID+"/state.json", []byte("broken state")); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	files["config.json"], _ = a.Store.Read("config.json", backup.MaxFileSize)
	data, _ := backup.Pack(files, "v0.5.0")
	if err := a.RestoreBackup(context.Background(), data); err != tunnel.ErrRestoreBusy {
		t.Fatalf("unreadable tunnel was silently replaced: %v", err)
	}
}
