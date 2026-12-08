package cloudflareapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func compiledPagesFixture(directory bool) PagesArtifact {
	worker := "_worker.js"
	if directory {
		worker += "/index.js"
	}
	artifact := PagesArtifact{Files: []PagesFile{
		{Name: "index.html", Content: []byte("hello")},
		{Name: worker, Content: []byte("export default {fetch(request, env) {return env.ASSETS.fetch(request)}}")},
		{Name: "_routes.json", Content: []byte(`{"version":1,"include":["/*"],"exclude":["/assets/*"],"description":"fixture"}`)},
	}}
	if directory {
		artifact.Files = append(artifact.Files, PagesFile{Name: "_worker.js/lib/a.mjs", Content: []byte("export const a=1")}, PagesFile{Name: "_worker.js/a.wasm", Content: []byte{0, 97, 115, 109}}, PagesFile{Name: "_worker.js/config.json", Content: []byte(`{"a":1}`)}, PagesFile{Name: "_worker.js/raw.bin", Content: []byte{0, 255}})
	}
	return artifact
}

func TestPagesCompiledArtifactAndArchive(t *testing.T) {
	for _, directory := range []bool{false, true} {
		artifact := compiledPagesFixture(directory)
		if err := ValidatePagesArtifact(artifact); err != nil {
			t.Fatal(err)
		}
		var buffer bytes.Buffer
		writer := zip.NewWriter(&buffer)
		for _, file := range artifact.Files {
			part, _ := writer.Create("dist/" + file.Name)
			_, _ = part.Write(file.Content)
		}
		_ = writer.Close()
		parsed, err := ParsePagesArchive(buffer.Bytes(), "dist")
		if err != nil || PagesArtifactHash(parsed) != PagesArtifactHash(artifact) {
			t.Fatal("compiled ZIP not preserved", err)
		}
		bundle, err := PagesWorkerBundle(parsed)
		if err != nil || len(bundle.Modules) != len(artifact.Files)-2 {
			t.Fatal("incorrect modules", bundle, err)
		}
		changed := compiledPagesFixture(directory)
		changed.Files[1].Content = []byte("export default {}")
		if PagesArtifactHash(changed) == PagesArtifactHash(artifact) {
			t.Fatal("server code missing from digest")
		}
	}
	for _, names := range [][]string{{"_worker.js/lib.js"}, {"_worker.js", "_worker.js/index.js"}, {"_worker.js/index.js", "_worker.js/dependency.xyz"}, {"_worker.js/index.js", "_worker.js/a.ts"}, {"nested/_worker.js"}, {"_worker.bundle"}, {"_routes.json"}, {"nested/_routes.json"}} {
		artifact := PagesArtifact{}
		for _, name := range names {
			artifact.Files = append(artifact.Files, PagesFile{Name: name, Content: []byte("fixture")})
		}
		if ValidatePagesArtifact(artifact) == nil {
			t.Error("accepted incomplete or source artifact", names)
		}
	}
	for _, content := range [][]byte{nil, []byte(" \n"), {255}} {
		if ValidatePagesArtifact(PagesArtifact{Files: []PagesFile{{Name: "_worker.js", Content: content}}}) == nil {
			t.Fatal("invalid worker entry accepted")
		}
	}
}

func TestPagesRoutesMatchOfficialValidation(t *testing.T) {
	for _, valid := range []string{`{"version":1,"include":["/*"],"exclude":[]}`, `{"version":1,"include":["/api/*"],"exclude":["/api/private/*"]}`, `{"version":1,"include":["/"],"exclude":["/asset","/asset"]}`} {
		if ValidatePagesRoutes([]byte(valid)) != nil {
			t.Fatal("valid routes rejected", valid)
		}
	}
	for _, invalid := range []string{`{}`, `null`, `{"version":2,"include":["/*"],"exclude":[]}`, `{"version":1,"include":[],"exclude":[]}`, `{"version":1,"include":["/*"]}`, `{"version":1,"include":["/*"],"exclude":null}`, `{"version":1,"include":[5],"exclude":[]}`, `{"version":1,"include":["api/*"],"exclude":[]}`, `{"version":1,"include":["/api/*","/api/item"],"exclude":[]}`, `{"version":1,"include":["/*"],"exclude":["/a/*","/a/file"]}`} {
		if ValidatePagesRoutes([]byte(invalid)) == nil {
			t.Fatal("invalid routes accepted", invalid)
		}
	}
	rules := make([]string, 101)
	for i := range rules {
		rules[i] = "/a"
	}
	data, _ := json.Marshal(map[string]any{"version": 1, "include": rules, "exclude": []string{}})
	if ValidatePagesRoutes(data) == nil {
		t.Fatal("too many rules accepted")
	}
	data, _ = json.Marshal(map[string]any{"version": 1, "include": []string{"/" + strings.Repeat("\U0001f600", 50)}, "exclude": []string{}})
	if ValidatePagesRoutes(data) == nil {
		t.Fatal("rule length must count UTF-16 units like Wrangler")
	}
}

func TestPagesUploadUsesNestedWorkerMultipartAndExcludesServerAssets(t *testing.T) {
	for _, directory := range []bool{false, true} {
		artifact := compiledPagesFixture(directory)
		bundle, _ := PagesWorkerBundle(artifact)
		accountID, assetChecks, deployments := strings.Repeat("a", 32), 0, 0
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var result any = map[string]any{}
			switch {
			case strings.HasSuffix(r.URL.Path, "/upload-token"):
				result = map[string]string{"jwt": "fixture-jwt"}
			case r.URL.Path == "/pages/assets/check-missing":
				assetChecks++
				var input struct{ Hashes []string }
				_ = json.NewDecoder(r.Body).Decode(&input)
				if len(input.Hashes) != 1 || input.Hashes[0] != PagesAssetHash(artifact.Files[0]) {
					t.Error("server code or routes entered asset upload", input)
				}
				result = []string{}
			case r.URL.Path == "/pages/assets/upsert-hashes":
			case strings.HasSuffix(r.URL.Path, "/deployments"):
				deployments++
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
					return
				}
				defer r.MultipartForm.RemoveAll()
				var manifest map[string]string
				_ = json.Unmarshal([]byte(r.FormValue("manifest")), &manifest)
				if len(manifest) != 1 || manifest["/index.html"] == "" || len(r.MultipartForm.File) != 2 {
					t.Error("invalid outer manifest or parts")
				}
				routes, _, err := r.FormFile("_routes.json")
				if err != nil {
					t.Error(err)
					return
				}
				rawRoutes, _ := io.ReadAll(routes)
				_ = routes.Close()
				if !bytes.Equal(rawRoutes, artifact.Files[2].Content) {
					t.Error("routes changed")
				}
				worker, header, err := r.FormFile("_worker.bundle")
				if err != nil {
					t.Error(err)
					return
				}
				contents, _ := io.ReadAll(worker)
				_ = worker.Close()
				if header.Filename != "_worker.bundle" || header.Header.Get("Content-Type") != "application/octet-stream" || !bytes.HasPrefix(contents, []byte("--")) {
					t.Error("worker must be a nested multipart blob, not raw JavaScript")
					return
				}
				boundary := string(contents[2:bytes.Index(contents, []byte("\r\n"))])
				form, err := multipart.NewReader(bytes.NewReader(contents), boundary).ReadForm(1 << 20)
				if err != nil {
					t.Error(err)
					return
				}
				defer form.RemoveAll()
				var metadata map[string]any
				_ = json.Unmarshal([]byte(form.Value["metadata"][0]), &metadata)
				if len(metadata) != 1 || metadata["main_module"] != bundle.MainModule || len(form.File) != len(bundle.Modules) {
					t.Error("unexpected metadata, bindings/config must remain inherited", metadata)
				}
				for _, module := range bundle.Modules {
					parts := form.File[module.Name]
					if len(parts) != 1 || parts[0].Header.Get("Content-Type") != workerModuleMIME[module.Type] {
						t.Error("module name or MIME changed", module.Name)
						continue
					}
					part, _ := parts[0].Open()
					data, _ := io.ReadAll(part)
					_ = part.Close()
					if !bytes.Equal(data, module.Content) {
						t.Error("module content changed", module.Name)
					}
				}
				result = map[string]string{"id": "deployment-fixture"}
			default:
				t.Error("unexpected request", r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
		}))
		client := New()
		client.BaseURL = upstream.URL
		manifest, err := client.UploadPagesAssets(context.Background(), "fixture-token", accountID, "fixture", artifact, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.CreatePagesDeployment(context.Background(), "fixture-token", accountID, "fixture", "preview", "fixture-marker", PagesArtifactHash(artifact), manifest, artifact)
		upstream.Close()
		if err != nil || assetChecks != 1 || deployments != 1 {
			t.Fatal("compiled deployment protocol failed", err)
		}
	}
}

func TestPagesFunctionsWithoutStaticAssetsSkipAssetAPI(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("worker-only artifact called asset API", r.URL.Path)
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	artifact := PagesArtifact{Files: []PagesFile{{Name: "_worker.js", Content: []byte("export default {}")}}}
	progress := false
	manifest, err := client.UploadPagesAssets(context.Background(), "fixture", strings.Repeat("a", 32), "fixture", artifact, func(done, total int) error {
		progress = true
		if done != 0 || total != 0 {
			t.Error("server file counted as an asset")
		}
		return nil
	})
	if err != nil || len(manifest) != 0 || !progress {
		t.Fatal("worker-only artifact upload failed", manifest, err)
	}
}
