package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
)

const MaxManifestSize = 32 << 10
const MaxAssetFiles = 64
const MaxIndexSize int64 = 64 << 10
const MaxAssetSize int64 = 8 << 20
const MaxAssetsSize int64 = 32 << 20

type Asset struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type AssetManifest struct {
	Schema  int     `json:"schema"`
	Version string  `json:"version"`
	Files   []Asset `json:"files"`
}

func safeAssetPath(name string) bool {
	if len(name) > 256 || !fs.ValidPath(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/._-", c)) {
			return false
		}
	}
	return true
}

func assetTypes(name string) []string {
	if name == "index.html" {
		return []string{"text/html"}
	}
	switch path.Ext(name) {
	case ".js":
		return []string{"text/javascript", "application/javascript"}
	case ".css":
		return []string{"text/css"}
	case ".svg":
		return []string{"image/svg+xml"}
	case ".png":
		return []string{"image/png"}
	case ".jpg", ".jpeg":
		return []string{"image/jpeg"}
	case ".webp":
		return []string{"image/webp"}
	case ".ico":
		return []string{"image/x-icon", "image/vnd.microsoft.icon"}
	case ".woff":
		return []string{"font/woff", "application/font-woff"}
	case ".woff2":
		return []string{"font/woff2"}
	case ".ttf":
		return []string{"font/ttf"}
	}
	return nil
}

func ValidAssetContentType(name, value string) bool {
	media, _, err := mime.ParseMediaType(value)
	if err != nil {
		return false
	}
	for _, expected := range assetTypes(name) {
		if media == expected {
			return true
		}
	}
	return false
}

func ValidateAssetManifest(manifest AssetManifest) error {
	if manifest.Schema != 1 || manifest.Version == "" || len(manifest.Version) > 64 || len(manifest.Files) == 0 || len(manifest.Files) > MaxAssetFiles {
		return errors.New("invalid embedded UI manifest identity or capacity")
	}
	var total int64
	index, script, style := false, false, false
	last := ""
	for _, file := range manifest.Files {
		limit := MaxAssetSize
		if file.Path == "index.html" {
			limit = MaxIndexSize
			index = true
		}
		digest, err := hex.DecodeString(file.SHA256)
		if !safeAssetPath(file.Path) || file.Path <= last || len(assetTypes(file.Path)) == 0 || file.Size <= 0 || file.Size > limit || total > MaxAssetsSize-file.Size || err != nil || len(digest) != sha256.Size || strings.ToLower(file.SHA256) != file.SHA256 {
			return errors.New("invalid embedded UI file metadata")
		}
		script = script || path.Ext(file.Path) == ".js"
		style = style || path.Ext(file.Path) == ".css"
		total += file.Size
		last = file.Path
	}
	if !index || !script || !style {
		return errors.New("embedded UI is missing its HTML, JavaScript or stylesheet")
	}
	return nil
}

func BuildAssetManifest(assets fs.FS, version string) (AssetManifest, error) {
	manifest := AssetManifest{Schema: 1, Version: version}
	var index []byte
	var total int64
	entries := 0
	err := fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		entries++
		if entries > 2*MaxAssetFiles {
			return errors.New("embedded UI exceeds directory entry limit")
		}
		if name == "." {
			return nil
		}
		if !safeAssetPath(name) || entry.Type()&fs.ModeSymlink != 0 {
			return errors.New("unsafe embedded UI path")
		}
		if entry.IsDir() {
			return nil
		}
		limit := MaxAssetSize
		if name == "index.html" {
			limit = MaxIndexSize
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || len(assetTypes(name)) == 0 || info.Size() <= 0 || info.Size() > limit || len(manifest.Files) >= MaxAssetFiles || total > MaxAssetsSize-info.Size() {
			return errors.New("unsupported or oversized embedded UI asset")
		}
		f, err := assets.Open(name)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		closeErr := f.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return err
		}
		if int64(len(data)) != info.Size() {
			return errors.New("embedded UI asset size changed while reading")
		}
		hash := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, Asset{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:])})
		total += int64(len(data))
		if name == "index.html" {
			index = data
		}
		return nil
	})
	if err != nil {
		return manifest, err
	}
	if err := ValidateAssetManifest(manifest); err != nil {
		return manifest, err
	}
	return manifest, validateIndex(index, manifest)
}

func validateIndex(index []byte, manifest AssetManifest) error {
	files := make(map[string]bool, len(manifest.Files))
	for _, file := range manifest.Files {
		files[file.Path] = true
	}
	reference := func(raw string) (string, error) {
		u, err := url.Parse(raw)
		if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || strings.HasPrefix(raw, "//") {
			return "", errors.New("embedded UI references an unsafe resource URL")
		}
		name := strings.TrimPrefix(u.Path, "/")
		if !safeAssetPath(name) || name == "index.html" || !files[name] {
			return "", fmt.Errorf("embedded UI references a missing resource: %s", name)
		}
		return name, nil
	}
	mount, script, style := false, false, false
	root, err := html.Parse(bytes.NewReader(index))
	if err != nil {
		return err
	}
	nodes := []*html.Node{root}
	for len(nodes) > 0 {
		token := nodes[len(nodes)-1]
		nodes = nodes[:len(nodes)-1]
		if token.Type == html.ElementNode && (token.Data == "template" || token.Data == "noscript") {
			continue
		}
		for child := token.LastChild; child != nil; child = child.PrevSibling {
			nodes = append(nodes, child)
		}
		if token.Type == html.ElementNode {
			attributes := make(map[string]string, len(token.Attr))
			for _, attr := range token.Attr {
				if _, exists := attributes[attr.Key]; exists {
					return errors.New("duplicate embedded UI attribute")
				}
				attributes[attr.Key] = attr.Val
			}
			switch token.Data {
			case "base":
				return errors.New("embedded UI must not rewrite resource base URLs")
			case "div":
				mount = mount || attributes["id"] == "app"
			case "script":
				name, err := reference(attributes["src"])
				if err != nil || path.Ext(name) != ".js" {
					return errors.New("embedded UI has an invalid script reference")
				}
				script = script || attributes["type"] == "module"
			case "link":
				for _, rel := range strings.Fields(strings.ToLower(attributes["rel"])) {
					if rel != "stylesheet" && rel != "icon" && rel != "modulepreload" && rel != "preload" {
						continue
					}
					name, err := reference(attributes["href"])
					if err != nil {
						return err
					}
					if rel == "stylesheet" {
						if path.Ext(name) != ".css" {
							return errors.New("embedded UI stylesheet is not CSS")
						}
						style = true
					}
					if rel == "modulepreload" && path.Ext(name) != ".js" {
						return errors.New("embedded UI module preload is not JavaScript")
					}
				}
			}
		}
	}
	if !mount || !script || !style {
		return errors.New("embedded UI lacks an app mount, module script or stylesheet link")
	}
	return nil
}
