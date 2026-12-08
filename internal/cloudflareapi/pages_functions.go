package cloudflareapi

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const MaxPagesRoutesSize = 64 << 10

func pagesSpecialFile(name string) bool {
	return name == "_headers" || name == "_redirects" || name == "_routes.json" || name == "_worker.js" || strings.HasPrefix(name, "_worker.js/")
}

// Advanced-mode directory modules are relative to _worker.js/, with index.js as entry.
func PagesWorkerBundle(artifact PagesArtifact) (WorkerBundle, error) {
	bundle := WorkerBundle{}
	for _, file := range artifact.Files {
		if file.Name == "_worker.js" {
			bundle.MainModule = "_worker.js"
			bundle.Modules = append(bundle.Modules, WorkerModule{Name: file.Name, Type: "esm", Content: file.Content})
		} else if strings.HasPrefix(file.Name, "_worker.js/") {
			name, kind := strings.TrimPrefix(file.Name, "_worker.js/"), ""
			switch strings.ToLower(path.Ext(name)) {
			case ".js", ".mjs":
				kind = "esm"
			case ".cjs":
				kind = "commonjs"
			case ".wasm":
				kind = "wasm"
			case ".txt", ".html", ".css", ".json", ".svg":
				kind = "text"
			case ".bin":
				kind = "data"
			}
			if name == "index.js" {
				bundle.MainModule = "index.js"
			}
			bundle.Modules = append(bundle.Modules, WorkerModule{Name: name, Type: kind, Content: file.Content})
		}
	}
	if len(bundle.Modules) > 0 && ValidateWorkerBundle(bundle) != nil {
		return WorkerBundle{}, ErrPagesArtifact
	}
	return bundle, nil
}

func ValidatePagesRoutes(data []byte) error {
	var routes struct {
		Version *float64 `json:"version"`
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	}
	if len(data) > MaxPagesRoutesSize || !utf8.Valid(data) || json.Unmarshal(data, &routes) != nil || routes.Version == nil || *routes.Version != 1 || len(routes.Include) == 0 || routes.Exclude == nil || len(routes.Include)+len(routes.Exclude) > 100 {
		return ErrPagesArtifact
	}
	for _, rules := range [][]string{routes.Include, routes.Exclude} {
		for _, rule := range rules {
			if !strings.HasPrefix(rule, "/") || len(utf16.Encode([]rune(rule))) > 100 {
				return ErrPagesArtifact
			}
			if strings.HasSuffix(rule, "/*") {
				for _, other := range rules {
					if other != rule && strings.HasPrefix(other, strings.TrimSuffix(rule, "*")) {
						return ErrPagesArtifact
					}
				}
			}
		}
	}
	return nil
}
