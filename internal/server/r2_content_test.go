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

func TestR2ContentBrowseExportAndProtection(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, entryID := strings.Repeat("c", 32), strings.Repeat("e", 24)
	token, mode, reads, bodyReads := "r2-content-fixture", "normal", 0, 0
	entry := apps.ManagedResource{ID: entryID, Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "r2_bucket", ID: "site-data", Name: "site-data", Jurisdiction: "eu", CreatedAt: "2026-12-01T12:00:00.123Z"}}
	file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Resources: []apps.ManagedResource{entry}, Items: []apps.ResourceCreateIntent{}}
	key, value := "../中文/%?key", []byte{0, 255, 10, 32}
	object := cloudflareapi.R2Object{Key: key, Size: 4, ETag: "abcd", LastModified: "2026-12-09T12:00:00Z", StorageClass: "InfrequentAccess", HTTPMetadata: json.RawMessage(`{"contentType":"text/html","future":{"n":9007199254740993}}`), CustomMetadata: json.RawMessage(`{"source":"original"}`)}
	empty := cloudflareapi.R2Object{Key: "empty", Size: 0, ETag: "empty", LastModified: object.LastModified, StorageClass: "Standard"}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong token/account or unexpected cloud mutation")
			w.WriteHeader(403)
			return
		}
		respond := func(result any, cursor string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]string{"cursor": cursor}})
		}
		if strings.HasSuffix(r.URL.Path, "/pages/projects") {
			respond([]any{}, "")
			return
		}
		if r.Header.Get("Cf-R2-Jurisdiction") != "eu" {
			t.Error("jurisdiction missing")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/buckets/site-data"):
			createdAt := entry.Resource.CreatedAt
			if mode == "replaced" {
				createdAt = "2026-12-02T12:00:00Z"
			}
			respond(map[string]string{"name": "site-data", "creation_date": createdAt}, "")
		case strings.HasSuffix(r.URL.Path, "/objects"):
			if mode == "denied" {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"success":false,"errors":[{"message":"do-not-leak"}]}`)
				return
			}
			if mode == "empty" {
				respond([]any{}, "")
				return
			}
			prefix, cursor := r.URL.Query().Get("prefix"), r.URL.Query().Get("cursor")
			item := object
			if mode == "metadata" && bodyReads > 0 {
				item.CustomMetadata = json.RawMessage(`{"source":"changed"}`)
			}
			if mode == "ssec" {
				item.SSEC = true
			}
			if mode == "large" {
				item.Size = cloudflareapi.R2ObjectLimit + 1
			}
			if prefix == key {
				respond([]any{item}, "")
				return
			}
			if prefix == "empty" {
				respond([]any{empty}, "")
				return
			}
			if prefix != "" {
				t.Error("unexpected prefix", prefix)
			}
			if mode == "loop" {
				next := "one"
				if cursor == "one" {
					next = "two"
				}
				respond([]any{}, next)
			} else if cursor == "" {
				respond([]any{item}, "page-two")
			} else if mode == "duplicate" {
				respond([]any{item}, "")
			} else {
				respond([]any{empty}, "")
			}
		case strings.Contains(r.URL.Path, "/objects/"):
			bodyReads++
			if mode == "missing" {
				w.WriteHeader(404)
				return
			}
			if mode == "revision" {
				file.Resources[0].Revision++
				if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
					t.Error(err)
				}
			}
			if strings.HasSuffix(r.URL.Path, "/objects/empty") {
				w.Header().Set("ETag", `"empty"`)
				w.WriteHeader(200)
			} else if strings.HasSuffix(r.URL.Path, "/objects/"+key) {
				w.Header().Set("ETag", `"abcd"`)
				if mode == "etag" {
					w.Header().Set("ETag", `"changed"`)
				}
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write(value)
			} else {
				t.Error("key path changed", r.RequestURI)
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
		bodyReads = 0
		file.Resources = []apps.ManagedResource{entry}
		if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	base := "/api/apps/accounts/legacy/resources/managed/" + entryID + "/r2/"
	get := func(action, extra string) *httptest.ResponseRecorder {
		return call(s, "GET", base+action+"?revision=1"+extra, "", cookie, csrf, "http://panel.test")
	}
	before := reads
	if r := call(s, "GET", base+"export?revision=1", "", nil, "", "http://panel.test"); r.Code != 401 || reads != before {
		t.Fatal("unauthenticated read", r.Code)
	}
	if r := call(s, "POST", base+"export?revision=1", "{}", cookie, csrf, "http://panel.test"); r.Code != 404 || reads != before {
		t.Fatal("read-only route accepted POST", r.Code)
	}
	if r := get("objects", ""); r.Code != 200 || !strings.Contains(r.Body.String(), "page-two") || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("list", r.Code, r.Body)
	}
	if r := get("value", "&key="+url.QueryEscape(key)); r.Code != 200 || !strings.Contains(r.Body.String(), `"data":"AP8KIA=="`) {
		t.Fatal("preview", r.Code, r.Body)
	}
	if r := get("download", "&key="+url.QueryEscape(key)); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), value) || r.Header().Get("Content-Type") != "application/octet-stream" || r.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(r.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("unsafe download", r.Code)
	}
	r := get("export", "")
	if r.Code != 200 {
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
	var manifest apps.R2ExportManifest
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || manifest.Atomic || manifest.Format != "cfpanel-r2-export" || manifest.Schema != 1 || manifest.Bucket != entry.Resource || len(manifest.Items) != 2 || manifest.Items[0].Key != key || manifest.Items[0].File != "objects/000001.bin" || manifest.Items[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(value)) || !bytes.Equal(files["objects/000001.bin"], value) || len(files["objects/000002.bin"]) != 0 || !strings.Contains(string(manifest.Items[0].HTTPMetadata), "9007199254740993") || !strings.Contains(string(manifest.Items[0].CustomMetadata), "original") || manifest.Items[0].StorageClass != "InfrequentAccess" {
		t.Fatal("export lost content/metadata", string(files["manifest.json"]))
	}
	for _, next := range []string{"missing", "denied", "duplicate", "loop", "metadata", "etag", "revision", "replaced", "ssec", "large"} {
		mode = next
		seed()
		r := get("export", "")
		if r.Code == 200 || bytes.HasPrefix(r.Body.Bytes(), []byte("PK")) || strings.Contains(r.Body.String(), "do-not-leak") || r.Header().Get("Content-Disposition") != "" {
			t.Fatal("invalid export accepted", mode, r.Code, r.Body)
		}
		if (mode == "ssec" || mode == "large") && bodyReads != 0 {
			t.Fatal("unsupported object read", mode)
		}
	}
	mode = "empty"
	seed()
	if r := get("export", ""); r.Code != 200 {
		t.Fatal("empty export", r.Code, r.Body)
	}
	s.resourceContentMu.Lock()
	if r := get("export", ""); r.Code != 429 {
		t.Fatal("unbounded export concurrency", r.Code)
	}
	s.resourceContentMu.Unlock()
	file.Resources[0].Ownership = "created"
	file.Resources[0].Delete = &apps.ResourceDeleteIntent{TaskID: strings.Repeat("d", 24), Fingerprint: strings.Repeat("f", 64), CreatedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
		t.Fatal(err)
	}
	before = reads
	if r := get("objects", ""); r.Code != 409 || reads != before {
		t.Fatal("pending deletion allowed read", r.Code)
	}
}
