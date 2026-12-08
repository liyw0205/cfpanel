package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestR2MutationWriteImportAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, entryID := strings.Repeat("c", 32), strings.Repeat("e", 24)
	token := "r2-write-fixture"
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "r2_bucket", ID: "source-data", Name: "source-data", Jurisdiction: "eu", CreatedAt: "2026-12-01T12:00:00Z"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Items: []apps.ResourceCreateIntent{}, Resources: []apps.ManagedResource{entry}}
	values := map[string][]byte{}
	objects := map[string]cloudflareapi.R2Object{}
	mode, writes := "normal", 0
	put := func(key string, data []byte, metadata json.RawMessage, storage string) {
		values[key] = data
		objects[key] = cloudflareapi.R2Object{Key: key, Size: int64(len(data)), ETag: fmt.Sprintf("%x", sha256.Sum256(data)), LastModified: time.Now().UTC().Format(time.RFC3339Nano), StorageClass: storage, HTTPMetadata: metadata}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong identity")
			w.WriteHeader(403)
			return
		}
		respond := func(result any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]string{"cursor": ""}})
		}
		if strings.HasSuffix(r.URL.Path, "/pages/projects") {
			respond([]any{})
			return
		}
		if r.Header.Get("Cf-R2-Jurisdiction") != "eu" {
			t.Error("missing jurisdiction")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/buckets/"+entry.Resource.ID):
			respond(map[string]string{"name": entry.Resource.ID, "creation_date": entry.Resource.CreatedAt})
		case strings.HasSuffix(r.URL.Path, "/objects"):
			keys := []string{}
			for key := range objects {
				if strings.HasPrefix(key, r.URL.Query().Get("prefix")) {
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			items := []cloudflareapi.R2Object{}
			for _, key := range keys {
				items = append(items, objects[key])
			}
			respond(items)
		case strings.Contains(r.URL.Path, "/objects/"):
			key := strings.SplitN(r.URL.Path, "/objects/", 2)[1]
			if r.Method == "GET" {
				object, ok := objects[key]
				if !ok {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("ETag", `"`+object.ETag+`"`)
				_, _ = w.Write(values[key])
				return
			}
			writes++
			if r.Header.Get("Cf-R2-Data-Catalog-Check") != "true" {
				t.Error("catalog protection missing")
			}
			data, err := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
			journal, parseErr := apps.ParseResourceCreateFile(apps.ResourceCreatePath("legacy"), data)
			if err != nil || parseErr != nil || journal.Schema != 5 || journal.Resources[0].R2 == nil || a.Config().SchemaVersion != 31 {
				t.Error("remote write before durable intent/schema", err, parseErr)
				w.WriteHeader(500)
				return
			}
			marked := false
			for _, target := range journal.Resources[0].R2.Targets {
				if target.Key == key && target.Stage == "submitting" {
					marked = true
				}
			}
			if !marked {
				t.Error("object not durably marked before request")
			}
			if mode == "lost" {
				fmt.Fprint(w, `{"success":`)
				return
			}
			if r.Method == "PUT" {
				body, _ := io.ReadAll(r.Body)
				metadata := map[string]string{}
				for field, header := range map[string]string{"contentType": "Content-Type", "contentEncoding": "Content-Encoding", "contentDisposition": "Content-Disposition", "contentLanguage": "Content-Language", "cacheControl": "Cache-Control"} {
					if value := r.Header.Get(header); value != "" {
						metadata[field] = value
					}
				}
				if expiry := r.Header.Get("Expires"); expiry != "" {
					parsed, err := time.Parse(http.TimeFormat, expiry)
					if err != nil {
						t.Error(err)
					}
					metadata["cacheExpiry"] = parsed.UTC().Format(time.RFC3339)
				}
				raw, _ := json.Marshal(metadata)
				put(key, body, raw, r.Header.Get("Cf-R2-Storage-Class"))
			} else if r.Method == "DELETE" {
				delete(values, key)
				delete(objects, key)
			} else {
				t.Error("unexpected method", r.Method)
			}
			if mode == "lost-applied" {
				fmt.Fprint(w, `{"success":`)
				return
			}
			respond(map[string]any{})
		default:
			t.Error("unexpected upstream", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, token, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.BeforeResourceInventory(); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/r2/"
	current := func() apps.ManagedResource {
		t.Helper()
		items, err := a.Apps.ManagedResources("legacy")
		if err != nil || len(items) != 1 {
			t.Fatal("inventory", err)
		}
		return items[0]
	}
	post := func(action string, request any, data []byte, auth bool, key string) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(request)
		body := bytes.NewBuffer(raw)
		contentType := "application/json"
		if data != nil {
			body = &bytes.Buffer{}
			mw := multipart.NewWriter(body)
			_ = mw.WriteField("request", string(raw))
			part, _ := mw.CreateFormFile("file", "data.bin")
			_, _ = part.Write(data)
			_ = mw.Close()
			contentType = mw.FormDataContentType()
		}
		req := httptest.NewRequest("POST", "http://panel.test"+base+action, body)
		req.Header.Set("Content-Type", contentType)
		if auth {
			req.AddCookie(cookie)
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, req)
		return rr
	}
	preview := func(body apps.R2MutationRequest, data []byte) apps.R2MutationRequest {
		t.Helper()
		body.Revision = current().Revision
		r := post("preview", body, data, true, "")
		if r.Code != 200 {
			t.Fatalf("preview %d %s", r.Code, r.Body)
		}
		var result apps.R2MutationPreview
		_ = json.Unmarshal(r.Body.Bytes(), &result)
		body.Fingerprint = result.Fingerprint
		body.ConfirmName = entry.Resource.Name
		body.ConfirmOverwrite = true
		body.ConfirmImpact = true
		return body
	}
	finish := func(r *httptest.ResponseRecorder) tasks.Task {
		t.Helper()
		if r.Code != 202 {
			t.Fatalf("task %d %s", r.Code, r.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(r.Body.Bytes(), &task)
		return waitTask(t, a.Tasks, task.ID)
	}
	write := func(key string) apps.R2MutationRequest {
		return apps.R2MutationRequest{Mode: "write", Key: key, StorageClass: "InfrequentAccess", HTTPMetadata: json.RawMessage(`{"contentType":"text/plain","cacheControl":"private","cacheExpiry":"2030-01-01T08:00:00+08:00"}`)}
	}
	key, data := "../中文/%?key", []byte("fixture-private-body")
	body := preview(write(key), data)
	if writes != 0 {
		t.Fatal("preview mutated remote")
	}
	if r := post("apply", body, data, false, ""); r.Code != 401 || writes != 0 {
		t.Fatal("unauthenticated mutation", r.Code)
	}
	if r := call(s, "POST", base+"resolve", "{}", cookie, "", "http://panel.test"); r.Code != 403 {
		t.Fatal("missing CSRF", r.Code)
	}
	task := finish(post("apply", body, data, true, "r2-original"))
	if task.State != "succeeded" || task.Result["r2Verified"] != true || writes != 1 || !bytes.Equal(values[key], data) {
		t.Fatal("write", task)
	}
	if replay := finish(post("apply", body, data, true, "r2-original")); replay.ID != task.ID || writes != 1 {
		t.Fatal("idempotency replay", replay)
	}
	journal, _ := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
	encodedTask, _ := json.Marshal(task)
	if bytes.Contains(journal, data) || bytes.Contains(encodedTask, data) || bytes.Contains(encodedTask, []byte("cacheExpiry")) {
		t.Fatal("private content persisted")
	}
	body = preview(write(key), []byte("new"))
	put(key, []byte("external change"), objects[key].HTTPMetadata, "InfrequentAccess")
	if task := finish(post("apply", body, []byte("new"), true, "")); task.State != "failed" || writes != 1 {
		t.Fatal("drift overwritten", task)
	}
	body = preview(write(key), []byte("new"))
	body.ConfirmOverwrite = false
	if task := finish(post("apply", body, []byte("new"), true, "")); task.State != "failed" || writes != 1 {
		t.Fatal("unconfirmed overwrite", task)
	}
	body = preview(write("empty"), []byte{})
	if task := finish(post("apply", body, []byte{}, true, "")); task.Result["r2Verified"] != true || len(values["empty"]) != 0 {
		t.Fatal("empty write", task)
	}
	custom := objects[key]
	custom.CustomMetadata = json.RawMessage(`{"owner":"preserve"}`)
	objects[key] = custom
	req := write(key)
	req.Revision = current().Revision
	if r := post("preview", req, []byte("bad"), true, ""); r.Code != 422 {
		t.Fatal("custom metadata overwrite", r.Code, r.Body)
	}
	body = preview(apps.R2MutationRequest{Mode: "delete", Key: key}, nil)
	if task := finish(post("apply", body, nil, true, "")); task.Result["r2Verified"] != true {
		t.Fatal("delete custom object", task)
	}
	if _, exists := objects[key]; exists {
		t.Fatal("delete not applied")
	}
	// An unknown write survives restart; inspection and acceptance never replay PUT.
	mode = "lost"
	body = preview(write("unknown"), data)
	task = finish(post("apply", body, data, true, ""))
	if task.State != "failed" || task.Result["verifyRequired"] != true || current().R2 == nil {
		t.Fatal("unknown write", task)
	}
	before := writes
	if _, err := a.Apps.ExportR2(context.Background(), "legacy", entryID, current().Revision, ""); !errors.Is(err, apps.ErrR2MutationPending) {
		t.Fatal("export during mutation", err)
	}
	if err := a.Apps.ForgetResource("legacy", entryID, apps.ResourceActionRequest{Revision: current().Revision, ConfirmName: entry.Resource.Name}); !errors.Is(err, apps.ErrR2MutationPending) {
		t.Fatal("forgot pending", err)
	}
	if err := a.Apps.HasPendingResourceCreates(); !errors.Is(err, apps.ErrR2MutationPending) {
		t.Fatal("restore guard", err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.49.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("config31 backup", err)
	}
	if err := a.RestoreBackup(context.Background(), packed); !errors.Is(err, apps.ErrR2MutationPending) {
		t.Fatal("restore over unknown", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 30
	files["config.json"], _ = json.Marshal(cfg)
	old, _ := backup.Pack(files, "v0.48.0")
	if _, err := a.ValidateBackup(old); err == nil {
		t.Fatal("config30 accepted new intent")
	}
	restarted := apps.New(a.Store, a.Accounts)
	restarted.Client = a.Apps.Client
	restarted.BeforeR2Write = a.Apps.BeforeR2Write
	resolution := apps.R2ResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: entry.Resource.Name}
	if _, err := restarted.ResolveR2Mutation(context.Background(), "legacy", entryID, resolution); !errors.Is(err, apps.ErrR2MutationPending) || writes != before {
		t.Fatal("unknown replay after restart", err)
	}
	resolution.AcceptUnchecked = true
	if task := finish(post("resolve", resolution, nil, true, "")); task.Result["acceptedUnchecked"] != true || task.Result["r2Verified"] == true || writes != before || current().R2 != nil {
		t.Fatal("accept unknown", task)
	}
	// Export from one bucket, then explicitly import into another; a lost response
	// stops the batch after that object. Continuing submits only pending targets.
	put("first", []byte{0, 255, 1}, json.RawMessage(`{"contentEncoding":"gzip"}`), "Standard")
	archive, err := a.Apps.ExportR2(context.Background(), "legacy", entryID, current().Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	wanted := values
	entry = current()
	entry.Resource.ID = "destination-data"
	entry.Resource.Name = entry.Resource.ID
	entry.Revision++
	file.Schema = 5
	file.Resources = []apps.ManagedResource{entry}
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	values = map[string][]byte{}
	objects = map[string]cloudflareapi.R2Object{}
	mode = "lost-applied"
	body = preview(apps.R2MutationRequest{Mode: "import"}, archive)
	before = writes
	task = finish(post("apply", body, archive, true, ""))
	if task.State != "failed" || writes != before+1 || current().R2.Targets[0].Stage != "verified" || current().R2.Targets[1].Stage != "pending" {
		t.Fatal("partial batch must stop", task)
	}
	before = writes
	resolution = apps.R2ResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: entry.Resource.Name}
	if result, err := restarted.ResolveR2Mutation(context.Background(), "legacy", entryID, resolution); err != nil || result["canContinue"] != true || writes != before {
		t.Fatal("read-only batch resolve", result, err)
	}
	mode = "normal"
	resume := apps.R2MutationRequest{Mode: "import", OperationID: task.ID, Revision: current().Revision}
	wrong := append([]byte{}, archive...)
	wrong = append(wrong, byte(0))
	if r := post("preview", resume, wrong, true, ""); r.Code != 409 {
		t.Fatal("different archive continued", r.Code, r.Body)
	}
	completedKey := current().R2.Targets[0].Key
	originalObject, originalData := objects[completedKey], values[completedKey]
	put(completedKey, []byte("drift"), originalObject.HTTPMetadata, originalObject.StorageClass)
	if r := post("preview", resume, archive, true, ""); r.Code != 409 {
		t.Fatal("changed verified object continued", r.Code)
	}
	objects[completedKey], values[completedKey] = originalObject, originalData
	body = preview(resume, archive)
	if task := finish(post("apply", body, archive, true, "")); task.Result["r2Verified"] != true || writes != before+1 || current().R2 != nil {
		t.Fatal("resume replayed completed object", task)
	}
	for key, data := range wanted {
		if !bytes.Equal(values[key], data) {
			t.Fatal("import changed bytes", key)
		}
	}
	body = preview(write("persistence-failure"), data)
	before = writes
	hook := a.Apps.BeforeR2Write
	a.Apps.BeforeR2Write = func() error { return errors.New("fixture storage failure") }
	if task := finish(post("apply", body, data, true, "")); task.State != "failed" || writes != before || current().R2 != nil {
		t.Fatal("wrote before persistence", task)
	}
	a.Apps.BeforeR2Write = hook
}
