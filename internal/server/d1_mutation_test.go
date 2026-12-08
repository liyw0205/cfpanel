package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestD1SQLImportDurabilityResumeAndHistory(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, databaseID, entryID := strings.Repeat("c", 32), "11111111-2222-4333-8444-555555555555", strings.Repeat("e", 24)
	token, sql := "d1-import-fixture", "CREATE TABLE secret_fixture(id INTEGER);\r\nINSERT INTO secret_fixture VALUES(9007199254740993);"
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "d1", ID: databaseID, Name: "site-db"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Items: []apps.ResourceCreateIntent{}, Resources: []apps.ManagedResource{entry}}
	mode, inits, ingests, polls, uploads := "upload", 0, 0, 0, 0
	current := func() apps.ManagedResource {
		t.Helper()
		items, err := a.Apps.ManagedResources("legacy")
		if err != nil || len(items) != 1 {
			t.Fatal("inventory", err)
		}
		return items[0]
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong scope or credential")
		}
		respond := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			respond([]any{})
		case strings.HasSuffix(r.URL.Path, "/"+databaseID):
			respond(map[string]string{"uuid": databaseID, "name": "site-db"})
		case strings.HasSuffix(r.URL.Path, "/import"):
			var body map[string]string
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("bad import request")
			}
			data, err := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
			journal, parseErr := apps.ParseResourceCreateFile(apps.ResourceCreatePath("legacy"), data)
			if err != nil || parseErr != nil || journal.Schema != 4 || journal.Resources[0].D1 == nil || a.Config().SchemaVersion != 30 {
				t.Error("remote action preceded intent/schema", err, parseErr)
			}
			switch body["action"] {
			case "init":
				inits++
				if body["etag"] != cloudflareapi.D1ImportETag([]byte(sql)) || journal.Resources[0].D1.Stage != "starting" {
					t.Error("wrong etag or stage")
				}
				if mode == "lost-init" {
					fmt.Fprint(w, `{"success":`)
					return
				}
				if mode == "denied" {
					w.WriteHeader(403)
					fmt.Fprint(w, `{"success":false,"errors":[{"message":"private-error"}]}`)
					return
				}
				if mode == "upload" || mode == "bad-upload" {
					respond(map[string]string{"filename": "private-filename", "upload_url": "https://d1-upload.example.test/private-signed"})
					return
				}
			case "ingest":
				ingests++
				if body["filename"] != "private-filename" || body["etag"] != cloudflareapi.D1ImportETag([]byte(sql)) || journal.Resources[0].D1.Stage != "ingesting" {
					t.Error("ingest changed original upload")
				}
			case "poll":
				polls++
				if body["current_bookmark"] != "import-bookmark" || len(body) != 2 {
					t.Error("poll reexecuted SQL")
				}
				if mode == "poll-error" {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"success":false}`)
					return
				}
			default:
				t.Error("unknown action")
			}
			status := "complete"
			if mode == "poll-error" {
				status = "active"
			}
			if mode == "remote-error" {
				status = "error"
			}
			respond(map[string]any{"success": true, "type": "import", "status": status, "at_bookmark": "import-bookmark", "result": map[string]any{"num_queries": 2, "meta": map[string]int{"rows_read": 1, "rows_written": 1}}, "messages": []string{"private-error"}})
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	transport := upstream.Client().Transport
	a.Apps.Client.BaseURL = upstream.URL
	a.Apps.Client.HTTP = &http.Client{Transport: d1DownloadTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "d1-upload.example.test" {
			return transport.RoundTrip(r)
		}
		uploads++
		data, _ := io.ReadAll(r.Body)
		if r.Method != "PUT" || string(data) != sql || r.ContentLength != int64(len(sql)) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("upload mutated bytes or forwarded credentials")
		}
		etag := cloudflareapi.D1ImportETag(data)
		if mode == "bad-upload" {
			etag = "bad"
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Etag": []string{`"` + etag + `"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, token, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.BeforeResourceInventory(); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/d1/"
	sequence := 0
	post := func(action string, body any, key string, multipartSQL bool) *httptest.ResponseRecorder {
		t.Helper()
		data, _ := json.Marshal(body)
		var reader io.Reader = bytes.NewReader(data)
		contentType := "application/json"
		if multipartSQL {
			var buf bytes.Buffer
			writer := multipart.NewWriter(&buf)
			_ = writer.WriteField("request", string(data))
			part, _ := writer.CreateFormFile("file", "migration.sql")
			_, _ = part.Write([]byte(sql))
			_ = writer.Close()
			contentType, reader = writer.FormDataContentType(), &buf
		}
		r := httptest.NewRequest("POST", "http://panel.test"+base+action, reader)
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Origin", "http://panel.test")
		r.Header.Set("Content-Type", contentType)
		if key == "" {
			sequence++
			key = fmt.Sprintf("d1-%d", sequence)
		}
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	finish := func(w *httptest.ResponseRecorder) tasks.Task {
		t.Helper()
		if w.Code != 202 {
			t.Fatal("task rejected", w.Code, w.Body)
		}
		var task tasks.Task
		if json.Unmarshal(w.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitTask(t, a.Tasks, task.ID)
	}
	preview := func(multipartSQL bool) apps.D1MutationRequest {
		t.Helper()
		body := apps.D1MutationRequest{Revision: current().Revision, Purpose: "migrate", Label: "v1", SQL: sql}
		if multipartSQL {
			body.SQL = ""
		}
		w := post("preview", body, "", multipartSQL)
		if w.Code != 200 {
			t.Fatal("preview", w.Code, w.Body)
		}
		var p apps.D1MutationPreview
		if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Bytes != len(sql) || len(p.SHA256) != 64 {
			t.Fatal("bad preview")
		}
		body.Fingerprint, body.ConfirmName, body.ConfirmImpact, body.ConfirmRepeat = p.Fingerprint, "site-db", true, p.Repeated
		return body
	}
	if w := call(s, "POST", base+"apply", `{}`, nil, "", ""); w.Code != 401 {
		t.Fatal("anonymous mutation", w.Code)
	}
	if w := call(s, "POST", base+"apply", `{}`, cookie, "", "http://panel.test"); w.Code != 403 {
		t.Fatal("missing csrf", w.Code)
	}
	body := preview(false)
	if inits != 0 {
		t.Fatal("preview executed SQL")
	}
	missing := body
	missing.ConfirmImpact = false
	if w := post("apply", missing, "", false); w.Code != 400 {
		t.Fatal("missing confirmation", w.Code)
	}
	first := finish(post("apply", body, "first-import", false))
	if first.State != "succeeded" || inits != 1 || uploads != 1 || ingests != 1 || current().D1 != nil || current().D1History[0].Outcome != "complete" {
		t.Fatal("normal import", first)
	}
	if task := finish(post("apply", body, "first-import", false)); task.ID != first.ID || inits != 1 {
		t.Fatal("idempotency replayed import")
	}
	body = preview(true)
	if !body.ConfirmRepeat {
		t.Fatal("duplicate migration unrecognized")
	}
	missing = body
	missing.ConfirmRepeat = false
	if task := finish(post("apply", missing, "", true)); task.State != "failed" || inits != 1 {
		t.Fatal("duplicate unconfirmed execution")
	}
	mode = "cached"
	if task := finish(post("apply", body, "", true)); task.State != "succeeded" || inits != 2 || uploads != 1 || ingests != 1 {
		t.Fatal("cached init was not treated as execution", task)
	}
	mode = "poll-error"
	task := finish(post("apply", preview(false), "", false))
	if task.Result["verifyRequired"] != true || current().D1.Bookmark != "import-bookmark" || polls != 1 {
		t.Fatal("missing durable polling state", task)
	}
	before := inits
	if err := a.Apps.HasPendingResourceCreates(); !errors.Is(err, apps.ErrD1MutationPending) {
		t.Fatal("restore guard", err)
	}
	if err := a.Apps.ForgetResource("legacy", entryID, apps.ResourceActionRequest{Revision: current().Revision, ConfirmName: "site-db"}); !errors.Is(err, apps.ErrD1MutationPending) {
		t.Fatal("forgot pending", err)
	}
	if err := a.Apps.CheckAccountUnused("legacy"); err == nil {
		t.Fatal("removed pending account")
	}
	if w := post("preview", apps.D1MutationRequest{Revision: current().Revision, Purpose: "write", SQL: sql}, "", false); w.Code != 409 {
		t.Fatal("new write while unresolved", w.Code)
	}
	export := apps.D1ExportRequest{Revision: current().Revision, ConfirmName: "site-db", ConfirmImpact: true, Options: cloudflareapi.D1ExportOptions{Mode: "full"}}
	if task := finish(post("export", export, "", false)); task.State != "failed" {
		t.Fatal("export while unresolved")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.47.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("new schema backup", err)
	}
	if err := a.RestoreBackup(context.Background(), packed); !errors.Is(err, apps.ErrD1MutationPending) {
		t.Fatal("restored over pending", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 29
	files["config.json"], _ = json.Marshal(cfg)
	old, _ := backup.Pack(files, "v0.46.0")
	if _, err := a.ValidateBackup(old); err == nil {
		t.Fatal("old schema accepted D1 intent")
	}
	mode = "cached"
	restarted := apps.New(a.Store, a.Accounts)
	restarted.Client = a.Apps.Client
	resolution := apps.D1ResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: "site-db"}
	if result, err := restarted.ResolveD1Mutation(context.Background(), "legacy", entryID, resolution); err != nil || result["d1Outcome"] != "complete" || inits != before || polls != 2 {
		t.Fatal("restart reexecuted import", result, err)
	}
	mode = "lost-init"
	task = finish(post("apply", preview(false), "", false))
	if current().D1 == nil || current().D1.Stage != "starting" {
		t.Fatal("lost init cleared intent")
	}
	before = inits
	resolution = apps.D1ResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: "site-db"}
	if task := finish(post("resolve", resolution, "", false)); task.Result["verifyRequired"] != true || inits != before {
		t.Fatal("no-bookmark replayed execution", task)
	}
	resolution.AcceptUnchecked = true
	if task := finish(post("resolve", resolution, "", false)); task.Result["d1Outcome"] != "unchecked" || current().D1 != nil || inits != before {
		t.Fatal("unchecked result", task)
	}
	for _, next := range []string{"bad-upload", "denied", "remote-error"} {
		mode = next
		task = finish(post("apply", preview(false), "", false))
		expected := "not_started"
		if next == "remote-error" {
			expected = "error"
		}
		if task.State != "failed" || task.Result["d1Outcome"] != expected || current().D1 != nil {
			t.Fatal("known failure", next, task)
		}
	}
	before = inits
	body = preview(false)
	hook := a.Apps.BeforeD1Write
	a.Apps.BeforeD1Write = func() error { return errors.New("fixture persistence failure") }
	if task := finish(post("apply", body, "", false)); task.State != "failed" || inits != before || current().D1 != nil {
		t.Fatal("executed without persistence")
	}
	a.Apps.BeforeD1Write = hook
	stored, _ := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
	logged, _ := json.Marshal(a.Tasks.List())
	for _, secret := range []string{token, sql, "private-signed", "private-filename", "private-error"} {
		if bytes.Contains(stored, []byte(secret)) || bytes.Contains(logged, []byte(secret)) {
			t.Fatal("sensitive data persisted", secret)
		}
	}
}
