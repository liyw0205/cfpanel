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
	"net/textproto"
	"os"
	"slices"
	"strings"
	"testing"
)

func fixtureBundle() WorkerBundle {
	return WorkerBundle{MainModule: "src/main.mjs", Modules: []WorkerModule{
		{Name: "src/main.mjs", Type: "esm", Content: []byte("import { message } from './helper.mjs'; export default { fetch() { return new Response(message) } }")},
		{Name: "src/helper.mjs", Type: "esm", Content: []byte("export const message = 'hello'")},
		{Name: "data/empty.txt", Type: "text", Content: []byte{}},
		{Name: "data/value.bin", Type: "data", Content: []byte{0, 1, 255, 128}},
		{Name: "src/legacy.cjs", Type: "commonjs", Content: []byte("module.exports = 1")},
		{Name: "src/module.wasm", Type: "wasm", Content: []byte{0, 97, 115, 109, 1, 0, 0, 0}},
	}}
}

func TestWorkerBundleMultipartPreservesCompleteArtifact(t *testing.T) {
	bundle := fixtureBundle()
	var uploaded WorkerBundle
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, _ := reader.NextPart()
			var meta struct {
				Main string `json:"main_module"`
			}
			if json.NewDecoder(part).Decode(&meta) != nil {
				t.Error("invalid upload metadata")
				return
			}
			uploaded.MainModule = meta.Main
			for {
				part, err = reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				kind := ""
				for key, value := range workerModuleMIME {
					if value == part.Header.Get("Content-Type") {
						kind = key
					}
				}
				content, _ := io.ReadAll(part)
				uploaded.Modules = append(uploaded.Modules, WorkerModule{Name: part.FormName(), Type: kind, Content: content})
			}
			_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/content/v2") {
			t.Error("wrong content endpoint")
		}
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, module := range slices.Backward(uploaded.Modules) {
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", `form-data; name="`+module.Name+`"; filename="`+module.Name+`"`)
			header.Set("Content-Type", workerModuleMIME[module.Type])
			part, _ := writer.CreatePart(header)
			_, _ = part.Write(module.Content)
		}
		_ = writer.Close()
		w.Header().Set("Content-Type", writer.FormDataContentType())
		w.Header().Set("cf-entrypoint", uploaded.MainModule)
		_, _ = w.Write(body.Bytes())
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	if err := client.CreateWorkerBundle(context.Background(), "fixture-token", strings.Repeat("a", 32), "worker", bundle, "2026-01-01", nil, nil); err != nil {
		t.Fatal(err)
	}
	got, err := client.ReadWorkerBundle(context.Background(), "fixture-token", strings.Repeat("a", 32), "worker")
	if err != nil || WorkerBundleHash(got) != WorkerBundleHash(bundle) {
		t.Fatalf("multipart lost artifact: %v", err)
	}
	for _, change := range []string{"content", "type", "path", "entry", "missing"} {
		changed := got
		changed.Modules = slices.Clone(got.Modules)
		switch change {
		case "content":
			changed.Modules[0].Content = []byte("different")
		case "type":
			changed.Modules[0].Type = "data"
		case "path":
			changed.Modules[0].Name = "moved.bin"
		case "entry":
			changed.MainModule = "src/helper.mjs"
		case "missing":
			changed.Modules = changed.Modules[1:]
		}
		if WorkerBundleHash(changed) == WorkerBundleHash(bundle) {
			t.Errorf("%s change invisible to digest", change)
		}
	}
	state := updateFixture()
	state.Bundle, state.ModuleName, state.Source = bundle, bundle.MainModule, WorkerBundleEntry(bundle)
	entry := "export default {}"
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &entry})
	if err != nil || len(plan.bundle.Modules) != len(bundle.Modules) || string(plan.bundle.Modules[1].Content) != string(bundle.Modules[1].Content) {
		t.Fatalf("entry edit lost auxiliary modules: %v", err)
	}
	if WorkerBundleHash(state.Bundle) != WorkerBundleHash(bundle) {
		t.Fatal("update preflight mutated preview")
	}
}

func TestWorkerArchiveRejectsUnsafeEntriesAndPreservesBytes(t *testing.T) {
	makeZip := func(modules []WorkerModule, special string) []byte {
		var data bytes.Buffer
		writer := zip.NewWriter(&data)
		for _, module := range modules {
			header := &zip.FileHeader{Name: module.Name, Method: zip.Deflate}
			if special == "symlink" {
				header.SetMode(os.ModeSymlink | 0600)
			}
			part, err := writer.CreateHeader(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(module.Content); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	bundle := fixtureBundle()
	parsed, err := ParseWorkerArchive(makeZip(bundle.Modules, ""))
	if err != nil {
		t.Fatal(err)
	}
	parsed.MainModule = bundle.MainModule
	if ValidateWorkerBundle(parsed) != nil || WorkerBundleHash(parsed) != WorkerBundleHash(bundle) {
		t.Fatal("archive changed bytes, types or names")
	}
	for _, name := range []string{"../secret", "/absolute", "C:/file", `bad\path`, "a/../b", "a//b", "metadata", "a\nheader"} {
		if _, err := ParseWorkerArchive(makeZip([]WorkerModule{{Name: name, Content: []byte("x")}}, "")); err == nil {
			t.Errorf("unsafe path accepted: %q", name)
		}
	}
	if _, err := ParseWorkerArchive(makeZip(bundle.Modules, "symlink")); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := ParseWorkerArchive(makeZip(append(bundle.Modules, bundle.Modules[0]), "")); err == nil {
		t.Fatal("duplicate path accepted")
	}
	oversized := []WorkerModule{{Name: "main.js", Content: bytes.Repeat([]byte("a"), MaxWorkerSourceSize+1)}}
	if _, err := ParseWorkerArchive(makeZip(oversized, "")); err == nil {
		t.Fatal("compressed oversize accepted")
	}
	parsed, err = ParseWorkerArchive(makeZip([]WorkerModule{{Name: "main.ts", Content: []byte("unbuilt")}}, ""))
	if err != nil || parsed.Modules[0].Type != "" || ValidateWorkerBundle(parsed) == nil {
		t.Fatal("unbuilt TypeScript was silently treated as JavaScript")
	}
	for _, invalid := range []WorkerBundle{
		{MainModule: "main.js", Modules: []WorkerModule{{Name: "main.js", Type: "esm", Content: []byte{255}}}},
		{MainModule: "data.bin", Modules: []WorkerModule{{Name: "data.bin", Type: "data", Content: []byte{1}}}},
		{MainModule: "main.js", Modules: []WorkerModule{{Name: "main.js", Type: "esm", Content: []byte("export default {}")}, {Name: "main.js/other.js", Type: "esm"}}},
	} {
		if ValidateWorkerBundle(invalid) == nil {
			t.Fatal("invalid deployment bundle accepted")
		}
	}
}
