package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestKVContentBrowseExportAndProtection(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, namespaceID, entryID := strings.Repeat("c", 32), strings.Repeat("a", 32), strings.Repeat("e", 24)
	token, mode, reads := "kv-content-fixture", "normal", 0
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "kv_namespace", ID: namespaceID, Name: "site-data"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Resources: []apps.ManagedResource{entry}, Items: []apps.ResourceCreateIntent{}}
	key := "../中文/%?key"
	value := []byte{0, 255, 10, 32}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong scoped account/token or cloud mutation")
			w.WriteHeader(403)
			return
		}
		respond := func(result any, cursor string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]string{"cursor": cursor}})
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			respond([]any{}, "")
		case strings.HasSuffix(r.URL.Path, "/"+namespaceID):
			title := entry.Resource.Name
			if mode == "renamed" {
				title = "renamed"
			}
			respond(map[string]string{"id": namespaceID, "title": title}, "")
		case strings.HasSuffix(r.URL.Path, "/keys"):
			if mode == "denied" {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"success":false,"errors":[{"message":"do-not-leak"}]}`)
				return
			}
			if mode == "empty" {
				respond([]any{}, "")
				return
			}
			if r.URL.Query().Get("prefix") != "" {
				t.Error("unexpected export prefix")
			}
			cursor := r.URL.Query().Get("cursor")
			if mode == "loop" {
				next := "one"
				if cursor == "one" {
					next = "two"
				}
				respond([]any{}, next)
			} else if cursor == "" {
				respond([]map[string]any{{"name": key, "metadata": json.RawMessage(`{"large":9007199254740993}`)}}, "page-two")
			} else if mode == "duplicate" {
				respond([]map[string]any{{"name": key}}, "")
			} else {
				respond([]map[string]any{{"name": "empty", "expiration": 1900000000}}, "")
			}
		case strings.Contains(r.URL.Path, "/values/"):
			if mode == "missing" {
				w.WriteHeader(404)
				return
			}
			if mode == "changed" {
				file.Resources[0].Revision++
				if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
					t.Error(err)
				}
			}
			if strings.HasSuffix(r.URL.Path, "/values/empty") {
				w.Header().Set("Expiration", "1900000000")
			} else if strings.HasSuffix(r.URL.Path, "/values/"+key) {
				if mode == "expiration" {
					w.Header().Set("Expiration", "1900000000")
				}
				_, _ = w.Write(value)
			} else {
				t.Error("key path changed", r.URL.Path)
			}
		default:
			t.Error("unexpected request", r.URL.Path)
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
	seed := func() {
		file.Resources = []apps.ManagedResource{entry}
		if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/kv/"
	get := func(action, extra string) *httptest.ResponseRecorder {
		return call(s, "GET", base+action+"?revision=1"+extra, "", cookie, csrf, "http://panel.test")
	}
	before := reads
	unauth := call(s, "GET", base+"export?revision=1", "", nil, "", "http://panel.test")
	if unauth.Code != 401 || reads != before {
		t.Fatal("unauthenticated content access", unauth.Code)
	}
	if r := call(s, "POST", base+"export?revision=1", "{}", cookie, csrf, "http://panel.test"); r.Code != 404 || reads != before {
		t.Fatal("read-only route accepted POST", r.Code)
	}
	if r := get("keys", ""); r.Code != 200 || !strings.Contains(r.Body.String(), "page-two") || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("keys", r.Code, r.Body)
	}
	if r := get("value", "&key="+url.QueryEscape(key)); r.Code != 200 || !strings.Contains(r.Body.String(), `"encoding":"base64"`) || !strings.Contains(r.Body.String(), `"data":"AP8KIA=="`) {
		t.Fatal("preview", r.Code, r.Body)
	}
	if r := get("download", "&key="+url.QueryEscape(key)); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), value) || !strings.Contains(r.Header().Get("Content-Disposition"), "attachment") || r.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("download bytes", r.Code)
	}
	r := get("export", "")
	if r.Code != 200 || r.Header().Get("Content-Type") != "application/zip" {
		t.Fatal("export", r.Code, r.Body)
	}
	archive, err := zip.NewReader(bytes.NewReader(r.Body.Bytes()), int64(r.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, member := range archive.File {
		reader, err := member.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[member.Name], err = io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	var manifest apps.KVExportManifest
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	var metadata bytes.Buffer
	if len(manifest.Items) > 0 {
		_ = json.Compact(&metadata, manifest.Items[0].Metadata)
	}
	if len(files) != 3 || manifest.Atomic || manifest.Format != "cfpanel-kv-export" || len(manifest.Items) != 2 || manifest.Items[0].Name != key || metadata.String() != `{"large":9007199254740993}` || manifest.Items[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(value)) || !bytes.Equal(files["values/000001.bin"], value) || len(files["values/000002.bin"]) != 0 || manifest.Items[1].ValueExpiration == nil {
		t.Fatal("export lost binary, metadata precision, identity or expiration", string(files["manifest.json"]))
	}
	for _, next := range []string{"missing", "denied", "duplicate", "loop", "expiration", "changed", "renamed"} {
		mode = next
		seed()
		r := get("export", "")
		if r.Code == 200 || bytes.HasPrefix(r.Body.Bytes(), []byte("PK")) || strings.Contains(r.Body.String(), "do-not-leak") || r.Header().Get("Content-Disposition") != "" {
			t.Fatal("incomplete export accepted", mode, r.Code, r.Body)
		}
	}
	mode = "empty"
	seed()
	if r := get("export", ""); r.Code != 200 {
		t.Fatal("empty namespace", r.Code, r.Body)
	}
	s.resourceContentMu.Lock()
	if r := get("export", ""); r.Code != 429 {
		t.Fatal("concurrent in-memory export not bounded", r.Code)
	}
	s.resourceContentMu.Unlock()
	file.Resources[0].Ownership = "created"
	file.Resources[0].Delete = &apps.ResourceDeleteIntent{TaskID: strings.Repeat("d", 24), Fingerprint: strings.Repeat("f", 64), CreatedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	before = reads
	if r := get("keys", ""); r.Code != 409 || reads != before {
		t.Fatal("unresolved deletion allowed content read", r.Code)
	}
}

func TestKVPreviewKeepsUTF8AndLimits(t *testing.T) {
	data := []byte(strings.Repeat("a", 65535) + "你好")
	preview := apps.PreviewKVValue(cloudflareapi.KVValue{Data: data})
	if !preview.Truncated || preview.Encoding != "utf8" || len(preview.Data) != 65535 || preview.Size != len(data) {
		t.Fatal("preview broke UTF8 boundary", preview.Size)
	}
	if empty := apps.PreviewKVValue(cloudflareapi.KVValue{}); empty.Size != 0 || empty.Data != "" || empty.Encoding != "utf8" {
		t.Fatal("empty value lost", empty)
	}
}
