package web

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func manifestFixture() fstest.MapFS {
	return fstest.MapFS{
		"index.html":     {Data: []byte(`<!doctype html><html><head><script type="module" src="/assets/app.js"></script><link rel="stylesheet" href="/assets/app.css"><link rel="icon" href="/favicon.svg"></head><body><div id="app"></div></body></html>`)},
		"assets/app.js":  {Data: []byte(`document.querySelector('#app').textContent='CFPanel';`)},
		"assets/app.css": {Data: []byte(`body { margin: 0; }`)},
		"favicon.svg":    {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
	}
}

func TestAssetManifestUsesActualEmbeddedAssets(t *testing.T) {
	for name, assets := range map[string]fs.FS{"fixture": manifestFixture(), "production embed": Assets()} {
		t.Run(name, func(t *testing.T) {
			manifest, err := BuildAssetManifest(assets, "v0.2.0")
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Version != "v0.2.0" || len(manifest.Files) < 3 {
				t.Fatalf("incorrect manifest: %+v", manifest)
			}
			data, err := json.Marshal(manifest)
			if err != nil || len(data) > MaxManifestSize {
				t.Fatalf("unbounded manifest serialization: %d %v", len(data), err)
			}
			var decoded AssetManifest
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if err := ValidateAssetManifest(decoded); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAssetManifestRejectsIncompleteOrUnsafeHTML(t *testing.T) {
	for _, fault := range []string{"missing index", "missing JS", "missing CSS", "missing icon", "missing mount", "commented script", "wrong script", "external script", "protocol relative", "traversal", "query", "escaped path", "base", "duplicate attribute", "inline script", "wrong stylesheet", "template only", "noscript only"} {
		t.Run(fault, func(t *testing.T) {
			assets := manifestFixture()
			index := string(assets["index.html"].Data)
			switch fault {
			case "missing index":
				delete(assets, "index.html")
			case "missing JS":
				delete(assets, "assets/app.js")
			case "missing CSS":
				delete(assets, "assets/app.css")
			case "missing icon":
				delete(assets, "favicon.svg")
			case "missing mount":
				index = strings.ReplaceAll(index, `id="app"`, `id="other"`)
			case "commented script":
				index = strings.ReplaceAll(index, `<script type="module" src="/assets/app.js"></script>`, `<!-- <script type="module" src="/assets/app.js"></script> -->`)
			case "wrong script":
				index = strings.ReplaceAll(index, "/assets/app.js", "/favicon.svg")
			case "external script":
				index = strings.ReplaceAll(index, "/assets/app.js", "https://example.invalid/assets/app.js")
			case "protocol relative":
				index = strings.ReplaceAll(index, "/assets/app.js", "//example.invalid/assets/app.js")
			case "traversal":
				index = strings.ReplaceAll(index, "/assets/app.js", "../assets/app.js")
			case "query":
				index = strings.ReplaceAll(index, "/assets/app.js", "/assets/app.js?v=1")
			case "escaped path":
				index = strings.ReplaceAll(index, "/assets/app.js", "/assets/%61pp.js")
			case "base":
				index = strings.ReplaceAll(index, "<head>", `<head><base href="/other/">`)
			case "duplicate attribute":
				index = strings.ReplaceAll(index, `id="app"`, `id="other" id="app"`)
			case "inline script":
				index = strings.ReplaceAll(index, ` src="/assets/app.js"`, "")
			case "wrong stylesheet":
				index = strings.ReplaceAll(index, "/assets/app.css", "/assets/app.js")
			case "template only":
				index = "<html><body><template>" + index + "</template></body></html>"
			case "noscript only":
				index = "<html><body><noscript>" + index + "</noscript></body></html>"
			}
			if fault != "missing index" {
				assets["index.html"].Data = []byte(index)
			}
			if _, err := BuildAssetManifest(assets, "v0.2.0"); err == nil {
				t.Fatal("invalid HTML or missing resource accepted")
			}
		})
	}
}

func TestAssetManifestRejectsUnsafeFilesAndCapacity(t *testing.T) {
	for _, fault := range []string{"private file", "symlink", "index size", "asset size", "file count"} {
		t.Run(fault, func(t *testing.T) {
			assets := manifestFixture()
			switch fault {
			case "private file":
				assets[".env"] = &fstest.MapFile{Data: []byte("private")}
			case "symlink":
				assets["unsafe.js"] = &fstest.MapFile{Data: []byte("outside"), Mode: fs.ModeSymlink}
			case "index size":
				assets["index.html"].Data = []byte(strings.Repeat(" ", int(MaxIndexSize+1)))
			case "asset size":
				assets["assets/app.js"].Data = []byte(strings.Repeat(" ", int(MaxAssetSize+1)))
			case "file count":
				for i := 0; i < MaxAssetFiles; i++ {
					assets["assets/"+strings.Repeat("x", i+1)+".js"] = &fstest.MapFile{Data: []byte("1")}
				}
			}
			if _, err := BuildAssetManifest(assets, "v0.2.0"); err == nil {
				t.Fatal("unsafe or unbounded assets accepted")
			}
		})
	}
}

func TestAssetManifestMetadataValidation(t *testing.T) {
	manifest, err := BuildAssetManifest(manifestFixture(), "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"schema", "version", "duplicate", "digest", "uppercase digest", "path", "size", "total", "count"} {
		t.Run(fault, func(t *testing.T) {
			candidate := manifest
			candidate.Files = append([]Asset(nil), manifest.Files...)
			switch fault {
			case "schema":
				candidate.Schema++
			case "version":
				candidate.Version = ""
			case "duplicate":
				candidate.Files[1] = candidate.Files[0]
			case "digest":
				candidate.Files[0].SHA256 = "invalid"
			case "uppercase digest":
				candidate.Files[0].SHA256 = strings.ToUpper(candidate.Files[0].SHA256)
			case "path":
				candidate.Files[0].Path = "../app.js"
			case "size":
				candidate.Files[0].Size = MaxAssetSize + 1
			case "total":
				candidate.Files = nil
				for i := 0; i < 5; i++ {
					candidate.Files = append(candidate.Files, Asset{Path: "assets/" + strings.Repeat("x", i+1) + ".js", Size: MaxAssetSize, SHA256: strings.Repeat("a", 64)})
				}
			case "count":
				candidate.Files = make([]Asset, MaxAssetFiles+1)
			}
			if err := ValidateAssetManifest(candidate); err == nil {
				t.Fatal("invalid asset manifest metadata accepted")
			}
		})
	}
}
