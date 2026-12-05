package server

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type directoryEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type directoryListing struct {
	Path      string           `json:"path"`
	Parent    string           `json:"parent"`
	Roots     []directoryEntry `json:"roots"`
	Items     []directoryEntry `json:"items"`
	Truncated bool             `json:"truncated"`
}

func localDirectory(raw string) (string, error) {
	if len(raw) > 4096 || strings.ContainsRune(raw, 0) || !filepath.IsAbs(raw) || strings.HasPrefix(raw, `\\`) {
		return "", errors.New("an absolute local directory path is required")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", errors.New("directory is unavailable")
	}
	return real, nil
}

func listDirectories(raw string) (directoryListing, error) {
	result := directoryListing{Roots: []directoryEntry{}, Items: []directoryEntry{}}
	addRoot := func(name, path string) {
		if path, err := localDirectory(path); err == nil {
			for _, root := range result.Roots {
				if root.Path == path {
					return
				}
			}
			result.Roots = append(result.Roots, directoryEntry{Name: name, Path: path})
		}
	}
	home, _ := os.UserHomeDir()
	addRoot("用户目录", home)
	cwd, _ := os.Getwd()
	addRoot("工作目录", cwd)
	for _, root := range localDriveRoots() {
		addRoot(root.Name, root.Path)
	}
	if raw == "" {
		if len(result.Roots) == 0 {
			return result, errors.New("no accessible local directory")
		}
		raw = result.Roots[0].Path
	}
	dir, err := localDirectory(raw)
	if err != nil {
		return result, err
	}
	file, err := os.Open(dir)
	if err != nil {
		return result, err
	}
	defer file.Close()
	entries, err := file.ReadDir(4096)
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	result.Path, result.Parent = dir, filepath.Dir(dir)
	if result.Parent == dir {
		result.Parent = ""
	}
	result.Truncated = len(entries) == 4096
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		result.Items = append(result.Items, directoryEntry{Name: entry.Name(), Path: filepath.Join(dir, entry.Name())})
	}
	sort.Slice(result.Items, func(i, j int) bool {
		return strings.ToLower(result.Items[i].Name) < strings.ToLower(result.Items[j].Name)
	})
	return result, nil
}

func (s *Server) directoriesAPI(w http.ResponseWriter, r *http.Request) {
	listing, err := listDirectories(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, 400, "directory_unavailable", "目录不存在或无法访问，请检查后端路径与权限")
		return
	}
	respond(w, 200, listing)
}
