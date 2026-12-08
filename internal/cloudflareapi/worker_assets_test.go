package cloudflareapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func assetsFixture() WorkerAssets {
	return WorkerAssets{Artifact: PagesArtifact{Files: []PagesFile{{Name: "index.html", Content: []byte("hello")}, {Name: "nested/copy.html", Content: []byte("hello")}, {Name: "image.bin", Content: []byte{0, 255, 1}}}}, Binding: "ASSETS", Config: WorkerAssetsConfig{HTMLHandling: "auto-trailing-slash", NotFoundHandling: "single-page-application"}}
}

func TestWorkerAssetsUploadProtocol(t *testing.T) {
	for _, mode := range []string{"bulk", "single", "cached", "empty-bucket"} {
		t.Run(mode, func(t *testing.T) {
			assets := assetsFixture()
			jwt := "private-upload-jwt"
			if mode == "single" {
				jwt = "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"wrangler_single_asset_uploads":true}`)) + ".signature"
			}
			hashes := []string{PagesAssetHash(assets.Artifact.Files[0]), PagesAssetHash(assets.Artifact.Files[2])}
			uploads, sessions, progress := 0, 0, [][2]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/assets-upload-session") {
					sessions++
					if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-token" {
						t.Error("session did not use account token")
					}
					var input struct {
						Manifest map[string]struct {
							Hash string `json:"hash"`
							Size int    `json:"size"`
						} `json:"manifest"`
					}
					if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Manifest) != 3 || input.Manifest["/index.html"].Hash != hashes[0] || input.Manifest["/index.html"].Size != 5 || input.Manifest["/nested/copy.html"].Hash != hashes[0] {
						t.Error("incorrect path/hash/size manifest")
					}
					buckets := [][]string{{hashes[0]}, {hashes[1]}}
					if mode == "cached" {
						buckets = [][]string{}
					}
					if mode == "empty-bucket" {
						buckets = [][]string{{}}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"jwt": jwt, "buckets": buckets}})
					return
				}
				if r.Method != "POST" || !strings.Contains(r.URL.Path, "/workers/assets/upload") || r.Header.Get("Authorization") != "Bearer "+jwt {
					t.Errorf("unexpected asset request: %s %s", r.Method, r.URL)
				}
				hash := hashes[uploads]
				var got []byte
				if mode == "single" {
					if !strings.HasSuffix(r.URL.Path, "/"+hash) || r.URL.RawQuery != "" {
						t.Error("single upload endpoint")
					}
					got, _ = io.ReadAll(r.Body)
				} else {
					reader, err := r.MultipartReader()
					if err != nil || r.URL.Query().Get("base64") != "true" {
						t.Error("missing base64 multipart")
						return
					}
					part, err := reader.NextPart()
					if err != nil || part.FormName() != hash || part.FileName() != hash {
						t.Error("asset form identity")
						return
					}
					data, _ := io.ReadAll(part)
					got, err = base64.StdEncoding.DecodeString(string(data))
					if err != nil {
						t.Error(err)
					}
					if _, err := reader.NextPart(); err != io.EOF {
						t.Error("duplicate asset content uploaded")
					}
				}
				want := assets.Artifact.Files[0].Content
				if uploads == 1 {
					want = assets.Artifact.Files[2].Content
				}
				if string(got) != string(want) {
					t.Error("asset content changed")
				}
				uploads++
				result := map[string]string{}
				if uploads == 2 {
					result["jwt"] = "private-completion-jwt"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer server.Close()
			client := &Client{HTTP: server.Client(), BaseURL: server.URL}
			result, err := client.UploadWorkerAssets(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", assets, func(done, total int) error {
				progress = append(progress, [2]int{done, total})
				return nil
			})
			if err != nil || sessions != 1 {
				t.Fatal(result, err)
			}
			if mode == "cached" || mode == "empty-bucket" {
				if result != jwt || uploads != 0 || len(progress) != 1 || progress[0] != [2]int{0, 0} {
					t.Fatal("cached assets unnecessarily uploaded")
				}
			} else if result != "private-completion-jwt" || uploads != 2 || len(progress) != 3 || progress[2] != [2]int{2, 2} {
				t.Fatal("incomplete upload", uploads, progress)
			}
		})
	}
}

func TestWorkerAssetsInvalidResponsesDoNotRetryOrLeak(t *testing.T) {
	for _, mode := range []string{"missing-buckets", "unknown-hash", "duplicate-hash", "bad-jwt", "missing-completion", "upload-failed"} {
		t.Run(mode, func(t *testing.T) {
			assets := assetsFixture()
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if strings.HasSuffix(r.URL.Path, "/assets-upload-session") {
					result := map[string]any{"jwt": "private-upload-jwt", "buckets": [][]string{{PagesAssetHash(assets.Artifact.Files[0])}}}
					switch mode {
					case "missing-buckets":
						delete(result, "buckets")
					case "unknown-hash":
						result["buckets"] = [][]string{{strings.Repeat("0", 32)}}
					case "duplicate-hash":
						hash := PagesAssetHash(assets.Artifact.Files[0])
						result["buckets"] = [][]string{{hash, hash}}
					case "bad-jwt":
						result["jwt"] = "private-jwt\ninvalid"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
					return
				}
				if mode == "upload-failed" {
					w.WriteHeader(503)
					_, _ = io.WriteString(w, `{"success":false,"errors":[{"message":"private-upload-jwt"}]}`)
				} else {
					_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
				}
			}))
			defer server.Close()
			client := &Client{HTTP: server.Client(), BaseURL: server.URL}
			jwt, err := client.UploadWorkerAssets(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", assets, nil)
			if err == nil || jwt != "" || strings.Contains(err.Error(), "private") {
				t.Fatal("unsafe error", jwt, err)
			}
			want := 1
			if mode == "upload-failed" || mode == "missing-completion" {
				want = 2
			}
			if calls != want {
				t.Fatal("unexpected retry", calls)
			}
		})
	}
}

func TestWorkerAssetsValidationAndAtomicMetadata(t *testing.T) {
	assets := assetsFixture()
	for _, name := range []string{"_worker.js", "_routes.json", "_headers", "_redirects", "wrangler.json", ".env", "../x", "functions/index.js"} {
		bad := assets
		bad.Artifact = PagesArtifact{Files: []PagesFile{{Name: name, Content: []byte("export default {}")}}}
		if ValidateWorkerAssets(bad) == nil {
			t.Error("unsafe public asset accepted", name)
		}
	}
	state := updateFixture()
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Assets: &assets})
	if err != nil || plan.Assets == nil || !plan.NeedsAcceptance {
		t.Fatal(err)
	}
	serialized, _ := json.Marshal(plan)
	if strings.Contains(string(serialized), "hello") || strings.Contains(string(serialized), "private") {
		t.Fatal("private assets entered public plan")
	}
	conflict := assets
	conflict.Binding = "MODE"
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Assets: &conflict}); err == nil {
		t.Fatal("resource binding replaced a variable")
	}
	mutations := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutations++
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		part, _ := reader.NextPart()
		var metadata map[string]json.RawMessage
		_ = json.NewDecoder(part).Decode(&metadata)
		var associated struct {
			JWT    string             `json:"jwt"`
			Config WorkerAssetsConfig `json:"config"`
		}
		if json.Unmarshal(metadata["assets"], &associated) != nil || associated.JWT != "completion-jwt" || associated.Config != assets.Config || metadata["keep_assets"] != nil {
			t.Error("final script upload did not atomically associate new assets")
		}
		bindings, _ := workerRawBindings(metadata["bindings"])
		if string(bindings["ASSETS"]) != `{"name":"ASSETS","type":"assets"}` {
			t.Error("missing ASSETS binding")
		}
		_, _ = fmt.Fprint(w, `{"success":true,"result":{}}`)
	}))
	defer server.Close()
	client := &Client{HTTP: server.Client(), BaseURL: server.URL}
	if err := client.UploadWorkerUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan); err == nil || mutations != 0 {
		t.Fatal("incomplete assets deployed")
	}
	if err := client.UploadWorkerUpdate(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan, "completion-jwt"); err != nil || mutations != 1 {
		t.Fatal(err)
	}
}
