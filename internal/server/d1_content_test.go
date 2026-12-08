package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type d1DownloadTransport func(*http.Request) (*http.Response, error)

func (f d1DownloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestD1ContentExportResumeAndScopedDownload(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, databaseID, entryID := strings.Repeat("c", 32), "11111111-2222-4333-8444-555555555555", strings.Repeat("e", 24)
	token, mode, starts, polls, reads, downloads := "d1-secret-fixture", "poll-error", 0, 0, 0, 0
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "d1", ID: databaseID, Name: "site-db"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Resources: []apps.ManagedResource{entry}, Items: []apps.ResourceCreateIntent{}}
	sql := "CREATE TABLE fixture(id INTEGER);\nINSERT INTO fixture VALUES(9007199254740993);"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("incorrect account/provider credential")
		}
		respond := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			respond([]any{})
		case strings.HasSuffix(r.URL.Path, "/"+databaseID):
			name := entry.Resource.Name
			if mode == "renamed" {
				name = "changed-db"
			}
			respond(map[string]string{"uuid": databaseID, "name": name})
		case strings.HasSuffix(r.URL.Path, "/raw"):
			if r.Method != "POST" {
				t.Error("D1 raw must POST")
			}
			if mode == "changed" {
				file.Resources[0].Revision++
				if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
					t.Error(err)
				}
			}
			respond([]any{map[string]any{"success": true, "results": map[string]any{"columns": []string{"name", "type", "sql"}, "rows": [][]string{{"users", "table", "CREATE TABLE users(id INTEGER)"}}}}})
		case strings.HasSuffix(r.URL.Path, "/export"):
			if r.Method != "POST" {
				t.Error("D1 export must POST")
			}
			var body struct {
				Bookmark string `json:"current_bookmark"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid body")
			}
			if body.Bookmark == "" {
				starts++
				respond(map[string]any{"success": true, "type": "export", "status": "active", "at_bookmark": "opaque-mark", "messages": []string{"private-content"}})
				return
			}
			polls++
			if body.Bookmark != "opaque-mark" {
				t.Error("lost bookmark")
			}
			if mode == "poll-error" {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"success":false,"errors":[{"message":"private-upstream"}]}`)
				return
			}
			respond(map[string]any{"success": true, "type": "export", "status": "complete", "at_bookmark": "opaque-mark", "result": map[string]string{"filename": "../../private.sql", "signed_url": "https://d1-download.example.test/file.sql?signature=private-signed"}})
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	transport := upstream.Client().Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	a.Apps.Client.HTTP = &http.Client{Transport: d1DownloadTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "d1-download.example.test" {
			return transport.RoundTrip(r)
		}
		downloads++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("download sent credentials")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sql)), ContentLength: int64(len(sql)), Request: r}, nil
	})}
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, token, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.BeforeResourceInventory(); err != nil {
		t.Fatal(err)
	}
	seed := func() {
		file.Resources = []apps.ManagedResource{entry}
		if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/d1/"
	get := func(action, extra string) *httptest.ResponseRecorder {
		return call(s, "GET", base+action+"?revision=1"+extra, "", cookie, csrf, "http://panel.test")
	}
	before := reads
	if w := call(s, "GET", base+"tables?revision=1", "", nil, "", ""); w.Code != 401 || reads != before {
		t.Fatal("anonymous read", w.Code)
	}
	if w := get("export", ""); w.Code != 404 || starts != 0 {
		t.Fatal("GET started export", w.Code)
	}
	if w := call(s, "POST", base+"export", `{}`, cookie, "", "http://panel.test"); w.Code != 403 {
		t.Fatal("missing CSRF", w.Code)
	}
	if w := call(s, "POST", base+"export", `{"revision":1,"confirmName":"site-db","options":{"mode":"full"}}`, cookie, csrf, "http://panel.test"); w.Code != 400 || reads != before {
		t.Fatal("unconfirmed export", w.Code)
	}
	if w := get("tables", ""); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "users") {
		t.Fatal("table list", w.Code, w.Body)
	}
	for _, next := range []string{"changed", "renamed"} {
		mode = next
		seed()
		if w := get("tables", ""); w.Code != 409 || strings.Contains(w.Body.String(), "CREATE TABLE") {
			t.Fatal("stale content exposed", next, w.Code)
		}
	}
	seed()
	mode = "poll-error"
	request := apps.D1ExportRequest{Revision: 1, ConfirmName: "site-db", ConfirmImpact: true, Options: cloudflareapi.D1ExportOptions{Mode: "full"}}
	post := func(body apps.D1ExportRequest, key string) tasks.Task {
		data, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "http://panel.test"+base+"export", strings.NewReader(string(data)))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Origin", "http://panel.test")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 202 {
			t.Fatal("export rejected", w.Code, w.Body)
		}
		var task tasks.Task
		if json.Unmarshal(w.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitTask(t, a.Tasks, task.ID)
	}
	first := post(request, "d1-export-one")
	if first.State != "failed" || starts != 1 || polls != 1 {
		t.Fatal("failed poll replayed start", first.State, starts, polls)
	}
	record, err := apps.D1ExportTaskRecord(first, "legacy", entryID)
	if err != nil || record.Bookmark != "opaque-mark" || record.Status != "active" {
		t.Fatal("bookmark not recoverable", err)
	}
	if repeated := post(request, "d1-export-one"); repeated.ID != first.ID || starts != 1 {
		t.Fatal("idempotency replayed export")
	}
	mode = "complete"
	request.ResumeTaskID = first.ID
	completed := post(request, "d1-export-resume")
	if completed.State != "succeeded" || starts != 1 || polls != 2 {
		t.Fatal("resume initialized another export", completed.State, starts, polls, completed.Error)
	}
	record, err = apps.D1ExportTaskRecord(completed, "legacy", entryID)
	if err != nil || record.Status != "complete" {
		t.Fatal("completion unavailable", err)
	}
	data, _ := json.Marshal(a.Tasks.List())
	for _, secret := range []string{token, "private-signed", "private-content", "private-upstream", sql} {
		if strings.Contains(string(data), secret) {
			t.Fatal("task leaked sensitive content", secret)
		}
	}
	w := get("download", "&taskId="+completed.ID)
	if w.Code != 200 || w.Body.String() != sql || !strings.Contains(w.Header().Get("Content-Disposition"), databaseID+".sql") || len(w.Header().Get("X-Content-SHA256")) != 64 || w.Header().Get("X-Content-Type-Options") != "nosniff" || starts != 1 || downloads != 1 {
		t.Fatal("download failed or replayed export", w.Code, w.Body)
	}
	if _, err := apps.D1ExportTaskRecord(completed, "other", entryID); err == nil {
		t.Fatal("cross account export accepted")
	}
	if _, err := apps.D1ExportTaskRecord(completed, "legacy", strings.Repeat("a", 24)); err == nil {
		t.Fatal("cross resource export accepted")
	}
	record.StartedAt = time.Now().Add(-2 * time.Hour)
	before = polls
	if data, err := a.Apps.DownloadD1Export(context.Background(), "legacy", entryID, 1, record); err == nil || data != nil || polls != before {
		t.Fatal("expired export repolled or downloaded")
	}
	file.Resources[0].Revision++
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	if w := get("download", "&taskId="+completed.ID); w.Code != 409 || downloads != 1 {
		t.Fatal("stale export downloaded", w.Code)
	}
}
