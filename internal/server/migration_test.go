package server

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationPreviewRequiresAuthenticationAndImportRequiresLegacyStopConfirmation(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: []byte(`{"zoneID":"zone","accountID":"` + strings.Repeat("a", 32) + `","apiToken":"do-not-return"}`)}), 0600); err != nil {
		t.Fatal(err)
	}
	credential, _ := json.Marshal(map[string]string{"AccountTag": strings.Repeat("a", 32), "TunnelID": tunnelID, "TunnelSecret": base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err := os.WriteFile(filepath.Join(dir, tunnelID+".json"), credential, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "site.yml"), []byte("tunnel: "+tunnelID+"\ncredentials-file: "+tunnelID+".json\nurl: http://localhost:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := "/api/migration/preview?path=" + url.QueryEscape(dir)
	if w := call(s, "GET", path, "", nil, "", ""); w.Code != 401 {
		t.Fatalf("anonymous preview accepted: %d", w.Code)
	}
	w := call(s, "GET", path, "", cookie, "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "do-not-return") || strings.Contains(w.Body.String(), "TunnelSecret") {
		t.Fatalf("preview leaked certificate or failed: %d %s", w.Code, w.Body)
	}
	var preview struct {
		Items []struct {
			ID          string `json:"id"`
			Fingerprint string `json:"fingerprint"`
			Adoptable   bool   `json:"adoptable"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || len(preview.Items) != 1 || preview.Items[0].ID != tunnelID || preview.Items[0].Fingerprint == "" {
		t.Fatalf("preview payload: %+v %v", preview, err)
	}
	body, _ := json.Marshal(map[string]any{"path": dir, "id": tunnelID, "fingerprint": preview.Items[0].Fingerprint, "confirmLegacyStopped": false})
	if w := call(s, "POST", "/api/migration/import", string(body), cookie, csrf, ""); w.Code != 400 {
		t.Fatalf("migration without legacy service confirmation accepted: %d %s", w.Code, w.Body)
	}
}

func TestPendingMigrationBlocksConflictingWritesButKeepsReadAndAuthAccess(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if _, err := a.Store.Mkdir("tmp/tunnel-migration-0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/cloudflare/logout"},
		{"POST", "/api/tunnels"},
		{"PATCH", "/api/config"},
		{"POST", "/api/migration/import"},
		{"POST", "/api/cloudflared/install"},
		{"POST", "/api/panel-update/install"},
	} {
		w := call(s, tc.method, tc.path, `{}`, cookie, csrf, "")
		if w.Code != 409 || !strings.Contains(w.Body.String(), "recovery_required") {
			t.Fatalf("conflicting request passed migration recovery gate: %s %s HTTP %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/api/tasks", "/api/tunnels", "/api/cloudflare/status", "/api/auth/session"} {
		if w := call(s, "GET", path, "", cookie, "", ""); w.Code != 200 {
			t.Fatalf("read access blocked during recovery: %s HTTP %d", path, w.Code)
		}
	}
	if w := call(s, "POST", "/api/auth/logout", "", cookie, csrf, ""); w.Code != 200 {
		t.Fatalf("authentication access was blocked by migration: HTTP %d %s", w.Code, w.Body)
	}
}
