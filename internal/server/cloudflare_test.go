package server

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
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
	w := call(s, "POST", "/api/cloudflare/login", "", cookie, csrf, "")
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
