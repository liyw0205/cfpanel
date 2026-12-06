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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestFolderUploadRequiresAuthCSRFAndRejectsUnsafeOrDuplicateFiles(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	upload := func(names []string, authenticated bool, token string) *httptest.ResponseRecorder {
		var data bytes.Buffer
		writer := multipart.NewWriter(&data)
		for _, name := range names {
			part, err := writer.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = part.Write([]byte("tunnel: invalid\n"))
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/migration/upload", &data)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.Header.Set("X-CSRF-Token", token)
		if authenticated {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := upload([]string{"site.yml"}, false, ""); w.Code != 401 {
		t.Fatalf("anonymous upload: %d", w.Code)
	}
	if w := upload([]string{"site.yml"}, true, ""); w.Code != 403 {
		t.Fatalf("missing CSRF: %d", w.Code)
	}
	for _, names := range [][]string{{"site.yml", "site.yml"}, {"../site.yml"}, {"script.sh"}, {}} {
		if w := upload(names, true, csrf); w.Code != 400 {
			t.Fatalf("invalid upload accepted: %v HTTP %d", names, w.Code)
		}
	}
	w := upload([]string{"site.yml"}, true, csrf)
	var result struct {
		UploadID string `json:"uploadId"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.UploadID) != 24 {
		t.Fatalf("valid upload rejected: %d", w.Code)
	}
	if w := call(s, "POST", "/api/migration/upload/import", `{"uploadId":"`+result.UploadID+`","id":"`+tunnelID+`","fingerprint":"bad","confirmLegacyStopped":true}`, cookie, csrf, ""); w.Code != 400 {
		t.Fatalf("invalid fingerprint accepted: %d", w.Code)
	}
	if w := call(s, "DELETE", "/api/migration/upload/"+result.UploadID, "", cookie, csrf, ""); w.Code != 200 {
		t.Fatalf("discard failed: %d", w.Code)
	}
}

func TestFolderUploadAPIRoundTripVerifiesRemoteAndPreservesStoppedState(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true}, nil
	}
	a.Cloudflare.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		if !slices.Contains(args, "list") {
			t.Error("unexpected remote mutation")
			return nil, cloudflared.ErrCommand
		}
		return []byte(`[{"id":"` + tunnelID + `","name":"fixture","connections":[]}]`), nil
	}
	cert, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "fixture-private-cert"})
	credentials, _ := json.Marshal(cloudflared.TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: tunnelID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	files := map[string][]byte{"cert.pem": pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: cert}), tunnelID + ".json": credentials, "site.yml": []byte("tunnel: " + tunnelID + "\ncredentials-file: C:\\old\\" + tunnelID + ".json\nurl: localhost:8080\n")}
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	for name, contents := range files {
		part, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(contents)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/migration/upload", &data)
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var upload struct {
		UploadID string `json:"uploadId"`
		Preview  struct {
			Items []struct {
				Fingerprint string `json:"fingerprint"`
				Adoptable   bool   `json:"adoptable"`
			} `json:"items"`
		} `json:"preview"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &upload) != nil || len(upload.Preview.Items) != 1 || !upload.Preview.Items[0].Adoptable || strings.Contains(w.Body.String(), "fixture-private-cert") {
		t.Fatalf("upload preview failed: HTTP %d", w.Code)
	}
	body := map[string]any{"uploadId": upload.UploadID, "id": tunnelID, "fingerprint": upload.Preview.Items[0].Fingerprint, "confirmLegacyStopped": false}
	encoded, _ := json.Marshal(body)
	if w := call(s, "POST", "/api/migration/upload/import", string(encoded), cookie, csrf, ""); w.Code != 400 {
		t.Fatal("unconfirmed import accepted")
	}
	body["confirmLegacyStopped"] = true
	encoded, _ = json.Marshal(body)
	w = call(s, "POST", "/api/migration/upload/import", string(encoded), cookie, csrf, "")
	var task tasks.Task
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &task) != nil {
		t.Fatalf("import task rejected: HTTP %d", w.Code)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := a.Tasks.Get(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		task = current
		if task.FinishedAt != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if task.State != "succeeded" {
		t.Fatalf("import did not succeed: %s", task.Error)
	}
	profile, ok := a.Accounts.Profile(cloudflared.LegacyAccountID)
	if !ok || profile.AccountID != strings.Repeat("a", 32) {
		t.Fatalf("migration did not persist the verified legacy account identity: %+v", profile)
	}
	item, err := a.Tunnels.Get(tunnelID)
	if err != nil || item.Ownership != "managed" || !item.CredentialsPresent || item.RuntimeState != "stopped" || item.AutoStart || item.OriginURL != "http://localhost:8080" {
		t.Fatal("round-trip import changed unsafe state")
	}
}
