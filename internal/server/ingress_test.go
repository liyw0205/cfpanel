package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

func TestIngressValidateAndImportPreviewAPI(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	if err := a.Store.Write("bin/cloudflared", []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	a.Cloudflared.Inspect = func(context.Context, string) (string, cloudflared.Capabilities, error) {
		return "2026.12.0", cloudflared.Capabilities{JSON: true, Login: true, NoAutoUpdate: true, Ingress: true}, nil
	}
	a.Cloudflared.Invalidate()
	a.Cloudflared.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
		if slices.Contains(args, "rule") {
			return []byte("Matched rule #0\n"), nil
		}
		return nil, nil
	}
	routing := &tunnel.Ingress{Rules: []tunnel.IngressRule{{ID: "web", Hostname: "app.example.com", Service: "http://localhost:8080"}}, Fallback: tunnel.IngressService{Service: "http_status:404"}}
	state := tunnel.State{ID: tunnelID, Name: "fixture", ConfigMode: tunnel.RoutingIngress, Ingress: routing, Protocol: "auto", Revision: 3, Ownership: "managed", RuntimeMode: "process"}
	if err := a.Store.WriteJSON("tunnels/"+tunnelID+"/state.json", state); err != nil {
		t.Fatal(err)
	}
	waitTask := func(response *httptest.ResponseRecorder) tasks.Task {
		t.Helper()
		if response.Code != http.StatusAccepted {
			t.Fatalf("task was not accepted: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			response = call(s, http.MethodGet, "/api/tasks/"+task.ID, "", cookie, "", "")
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &task) != nil {
				t.Fatalf("task poll failed: %d %s", response.Code, response.Body)
			}
			if task.State == "succeeded" {
				return task
			}
			if task.State == "failed" || task.State == "partial" {
				t.Fatalf("ingress task failed: %+v", task)
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("ingress task did not finish: %+v", task)
		return task
	}

	body, _ := json.Marshal(map[string]any{"revision": 3, "configMode": "ingress", "ingress": routing, "protocol": "auto", "sampleUrl": "https://app.example.com/"})
	w := call(s, http.MethodPost, "/api/tunnels/"+tunnelID+"/ingress/validate", string(body), cookie, csrf, "")
	validated := waitTask(w)
	match, ok := validated.Result["match"].(map[string]any)
	if !ok || match["ruleId"] != "web" || match["service"] != "http://localhost:8080" {
		t.Fatalf("sample match missing from validation result: %#v", validated.Result)
	}

	var upload bytes.Buffer
	writer := multipart.NewWriter(&upload)
	part, err := writer.CreateFormFile("file", "config.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("tunnel: " + tunnelID + "\nprotocol: auto\ningress:\n  - hostname: app.example.com\n    service: http://localhost:8080\n  - service: http_status:404\n"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://panel.test/api/tunnels/"+tunnelID+"/ingress/import/preview?revision=3", &upload)
	r.AddCookie(cookie)
	r.Header.Set("X-CSRF-Token", csrf)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	s.ServeHTTP(response, r)
	preview := waitTask(response)
	if preview.Result["valid"] != true || preview.Result["credentialsReplaced"] != false {
		t.Fatalf("invalid import preview result: %#v", preview.Result)
	}
}
