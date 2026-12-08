package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestKVMutationPreviewWriteImportUnknownRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, namespaceID, entryID := strings.Repeat("c", 32), strings.Repeat("a", 32), strings.Repeat("e", 24)
	token := "kv-mutation-fixture"
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "kv_namespace", ID: namespaceID, Name: "data"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Items: []apps.ResourceCreateIntent{}, Resources: []apps.ManagedResource{entry}}
	values := map[string]cloudflareapi.KVWrite{}
	mode, writes := "normal", 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong identity")
			w.WriteHeader(403)
			return
		}
		respond := func(result any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]string{"cursor": ""}})
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			respond([]any{})
		case strings.HasSuffix(r.URL.Path, "/"+namespaceID):
			respond(map[string]string{"id": namespaceID, "title": "data"})
		case strings.HasSuffix(r.URL.Path, "/keys"):
			items := []cloudflareapi.KVKey{}
			for key, value := range values {
				if strings.HasPrefix(key, r.URL.Query().Get("prefix")) {
					items = append(items, cloudflareapi.KVKey{Name: key, Metadata: value.Metadata, Expiration: value.Expiration})
				}
			}
			respond(items)
		case strings.Contains(r.URL.Path, "/values/"):
			key := strings.SplitN(r.URL.Path, "/values/", 2)[1]
			value, ok := values[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			if value.Expiration != nil {
				w.Header().Set("Expiration", strconv.FormatInt(*value.Expiration, 10))
			}
			_, _ = w.Write(value.Data)
		case strings.Contains(r.URL.Path, "/metadata/"):
			key := strings.SplitN(r.URL.Path, "/metadata/", 2)[1]
			respond(values[key].Metadata)
		case strings.HasSuffix(r.URL.Path, "/bulk") || strings.HasSuffix(r.URL.Path, "/bulk/delete"):
			writes++
			data, err := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
			journal, parseErr := apps.ParseResourceCreateFile(apps.ResourceCreatePath("legacy"), data)
			if err != nil || parseErr != nil || journal.Schema != 3 || len(journal.Resources) != 1 || journal.Resources[0].KV == nil || a.Config().SchemaVersion != 29 {
				t.Error("write preceded durable intent/schema")
			}
			if mode == "denied" {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"success":false,"errors":[{"message":"sensitive-upstream"}]}`)
				return
			}
			count := 0
			if r.Method == "PUT" {
				var items []struct {
					Key        string          `json:"key"`
					Value      string          `json:"value"`
					Base64     bool            `json:"base64"`
					Metadata   json.RawMessage `json:"metadata"`
					Expiration *int64          `json:"expiration"`
				}
				if json.NewDecoder(r.Body).Decode(&items) != nil {
					t.Error("invalid bulk")
					return
				}
				count = len(items)
				for index, item := range items {
					value, err := base64.StdEncoding.DecodeString(item.Value)
					if err != nil || !item.Base64 {
						t.Error("bad binary encoding")
					}
					if mode != "lost" && (mode != "partial" || index == 0) {
						values[item.Key] = cloudflareapi.KVWrite{Key: item.Key, Data: value, Metadata: item.Metadata, Expiration: item.Expiration}
					}
				}
			} else if r.Method == "POST" {
				var keys []string
				_ = json.NewDecoder(r.Body).Decode(&keys)
				count = len(keys)
				for _, key := range keys {
					delete(values, key)
				}
			} else {
				t.Error("unexpected bulk method")
			}
			if mode == "lost" || mode == "lost-applied" {
				fmt.Fprint(w, `{"success":`)
				return
			}
			if mode == "partial" {
				respond(map[string]any{"successful_key_count": 1, "unsuccessful_keys": []string{"remaining"}})
				return
			}
			respond(map[string]any{"successful_key_count": count, "unsuccessful_keys": []string{}})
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
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/kv/"
	current := func() apps.ManagedResource {
		t.Helper()
		items, err := a.Apps.ManagedResources("legacy")
		if err != nil || len(items) != 1 {
			t.Fatal("inventory", err)
		}
		return items[0]
	}
	post := func(action string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		return call(s, "POST", base+action, string(data), cookie, csrf, "http://panel.test")
	}
	preview := func(body apps.KVMutationRequest) apps.KVMutationRequest {
		t.Helper()
		body.Revision = current().Revision
		r := post("preview", body)
		if r.Code != 200 {
			t.Fatalf("preview %d %s", r.Code, r.Body)
		}
		var result apps.KVMutationPreview
		_ = json.Unmarshal(r.Body.Bytes(), &result)
		body.Fingerprint = result.Fingerprint
		body.ConfirmName = "data"
		body.ConfirmDataLoss = true
		body.ConfirmOverwrite = true
		return body
	}
	finish := func(response *httptest.ResponseRecorder) tasks.Task {
		t.Helper()
		if response.Code != 202 {
			t.Fatalf("task %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitTask(t, a.Tasks, task.ID)
	}
	writeRequest := func(key, value string) apps.KVMutationRequest {
		return apps.KVMutationRequest{Mode: "write", Values: []apps.KVInputValue{{Key: key, Data: value, Encoding: "utf8", MetadataJSON: `{"n":9007199254740993}`}}}
	}
	body := preview(writeRequest("../中文/%?key", "fixture-private-value"))
	if writes != 0 {
		t.Fatal("preview mutated remote")
	}
	if task := finish(post("apply", body)); task.State != "succeeded" || task.Result["kvVerified"] != true || writes != 1 {
		t.Fatal("write", task)
	}
	journal, _ := a.Store.Read(apps.ResourceCreatePath("legacy"), apps.ResourceFileLimit)
	if bytes.Contains(journal, []byte("fixture-private-value")) || bytes.Contains(journal, []byte("9007199254740993")) {
		t.Fatal("value persisted")
	}
	get := call(s, "GET", base+"edit?revision="+strconv.FormatInt(current().Revision, 10)+"&key="+url.QueryEscape(body.Values[0].Key), "", cookie, csrf, "http://panel.test")
	var editor apps.KVInputValue
	_ = json.Unmarshal(get.Body.Bytes(), &editor)
	if get.Code != 200 || editor.Data != "fixture-private-value" || editor.MetadataJSON != `{"n":9007199254740993}` {
		t.Fatal("full editor/precision", get.Code, get.Body)
	}
	body = preview(writeRequest(body.Values[0].Key, "second"))
	changed := values[body.Values[0].Key]
	changed.Data = []byte("external-change")
	values[changed.Key] = changed
	if task := finish(post("apply", body)); task.State != "failed" || writes != 1 {
		t.Fatal("drift overwrite", task)
	}
	body = preview(writeRequest("denied", "secret-draft"))
	mode = "denied"
	if task := finish(post("apply", body)); task.State != "failed" || task.Result["verifyRequired"] != false || current().KV != nil || strings.Contains(task.Error, "sensitive-upstream") {
		t.Fatal("rejected", task)
	}
	mode = "lost"
	body = preview(writeRequest("lost", "unobserved-value"))
	task := finish(post("apply", body))
	if task.State != "failed" || task.Result["verifyRequired"] != true || current().KV == nil {
		t.Fatal("unknown", task)
	}
	before := writes
	if r := post("preview", apps.KVMutationRequest{Revision: current().Revision, Mode: "delete", Keys: []string{"lost"}}); r.Code != 409 {
		t.Fatal("pending allowed preview", r.Code)
	}
	if err := a.Apps.ForgetResource("legacy", entryID, apps.ResourceActionRequest{Revision: current().Revision, ConfirmName: "data"}); !errors.Is(err, apps.ErrKVMutationPending) {
		t.Fatal("forgot pending", err)
	}
	if err := a.Apps.HasPendingResourceCreates(); !errors.Is(err, apps.ErrKVMutationPending) {
		t.Fatal("restore guard", err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.45.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("schema29 intent ZIP", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 28
	oldFiles := map[string][]byte{}
	for name, data := range files {
		oldFiles[name] = data
	}
	oldFiles["config.json"], _ = json.Marshal(cfg)
	oldArchive, _ := backup.Pack(oldFiles, "v0.44.0")
	if _, err := a.ValidateBackup(oldArchive); err == nil {
		t.Fatal("schema28 accepted KV intent")
	}
	if err := a.RestoreBackup(context.Background(), packed); !errors.Is(err, apps.ErrKVMutationPending) {
		t.Fatal("restored over unknown", err)
	}
	// A fresh manager reads the intent and only performs GET requests.
	restarted := apps.New(a.Store, a.Accounts)
	restarted.Client = a.Apps.Client
	resolution := apps.KVResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: "data"}
	if result, err := restarted.ResolveKVMutation(context.Background(), "legacy", entryID, resolution); err != nil || result["verifyRequired"] != true || writes != before {
		t.Fatal("restart replay", result, err)
	}
	values["lost"] = cloudflareapi.KVWrite{Key: "lost", Data: []byte("unobserved-value"), Metadata: json.RawMessage(`{"n":9007199254740993}`)}
	if task := finish(post("resolve", resolution)); task.Result["kvVerified"] != true || current().KV != nil || writes != before {
		t.Fatal("read-only resolve", task)
	}
	mode = "lost"
	body = preview(writeRequest("accept", "not-applied"))
	task = finish(post("apply", body))
	before = writes
	if task := finish(post("resolve", apps.KVResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: "data", AcceptUnchecked: true})); task.Result["acceptedUnchecked"] != true || task.Result["kvVerified"] == true || current().KV != nil || writes != before {
		t.Fatal("accept unchecked", task)
	}
	mode = "lost-applied"
	body = preview(writeRequest("verified", "applied"))
	if task := finish(post("apply", body)); task.Result["kvVerified"] != true {
		t.Fatal("lost response verified", task)
	}
	mode = "normal"
	empty := preview(apps.KVMutationRequest{Mode: "write", Values: []apps.KVInputValue{{Key: "empty", Encoding: "base64", Data: "", MetadataJSON: "null"}}})
	if task := finish(post("apply", empty)); task.Result["kvVerified"] != true || len(values["empty"].Data) != 0 || string(values["empty"].Metadata) != "null" {
		t.Fatal("empty/null", task)
	}
	body = preview(apps.KVMutationRequest{Mode: "delete", Keys: []string{"verified"}})
	before = writes
	if task := finish(post("apply", body)); task.Result["kvVerified"] != true || writes != before+1 {
		t.Fatal("delete", task)
	}
	// Import the exact export format, through the multipart HTTP API.
	archive, err := a.Apps.ExportKV(context.Background(), "legacy", entryID, current().Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	importRequest := apps.KVMutationRequest{Revision: current().Revision, Mode: "import"}
	multipartPost := func(action string, body apps.KVMutationRequest) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		raw, _ := json.Marshal(body)
		_ = mw.WriteField("request", string(raw))
		part, _ := mw.CreateFormFile("file", "data.zip")
		_, _ = part.Write(archive)
		_ = mw.Close()
		req := httptest.NewRequest("POST", "http://panel.test"+base+action, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-CSRF-Token", csrf)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, req)
		return rr
	}
	r := multipartPost("preview", importRequest)
	var p apps.KVMutationPreview
	_ = json.Unmarshal(r.Body.Bytes(), &p)
	if r.Code != 200 || p.Overwrite != len(values) {
		t.Fatal("import preview", r.Code, r.Body)
	}
	importRequest.Fingerprint = p.Fingerprint
	importRequest.ConfirmName = "data"
	importRequest.ConfirmDataLoss = true
	importRequest.ConfirmOverwrite = true
	before = writes
	if task := finish(multipartPost("apply", importRequest)); task.Result["kvVerified"] != true || writes != before+1 {
		t.Fatal("import single bulk", task)
	}
	values = map[string]cloudflareapi.KVWrite{}
	mode = "partial"
	importRequest.Revision = current().Revision
	r = multipartPost("preview", importRequest)
	_ = json.Unmarshal(r.Body.Bytes(), &p)
	if r.Code != 200 {
		t.Fatal("partial preview", r.Code, r.Body)
	}
	importRequest.Fingerprint = p.Fingerprint
	before = writes
	task = finish(multipartPost("apply", importRequest))
	if task.Result["verifyRequired"] != true || fmt.Sprint(task.Result["matched"]) != "1" || writes != before+1 || len(values) != 1 {
		t.Fatal("partial bulk must remain unknown", task)
	}
	before = writes
	resolution = apps.KVResolutionRequest{Revision: current().Revision, OperationID: task.ID, ConfirmName: "data"}
	if task := finish(post("resolve", resolution)); task.Result["verifyRequired"] != true || writes != before {
		t.Fatal("partial verification replayed", task)
	}
	resolution.AcceptUnchecked = true
	if task := finish(post("resolve", resolution)); task.Result["acceptedUnchecked"] != true || writes != before {
		t.Fatal("partial explicit acceptance", task)
	}
	mode = "normal"
	body = preview(writeRequest("persist-failure", "do-not-write"))
	originalHook := a.Apps.BeforeKVWrite
	a.Apps.BeforeKVWrite = func() error { return errors.New("fixture storage failure") }
	if task := finish(post("apply", body)); task.State != "failed" || writes != before || current().KV != nil {
		t.Fatal("write before local persistence", task)
	}
	a.Apps.BeforeKVWrite = originalHook
}
