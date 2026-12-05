package server

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationDirectorySelectionRequiresAuthAndListsOnlyDirectories(t *testing.T) {
	_, s, cookie, _ := testServer(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "配置目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private-token.txt"), []byte("must-not-return"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "配置目录"), filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	path := "/api/migration/directories?path=" + url.QueryEscape(dir)
	if w := call(s, "GET", path, "", nil, "", ""); w.Code != 401 {
		t.Fatalf("anonymous browse: %d", w.Code)
	}
	w := call(s, "GET", path, "", cookie, "", "")
	var listing directoryListing
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &listing) != nil || len(listing.Items) != 1 || listing.Items[0].Name != "配置目录" || listing.Path != dir || listing.Parent != filepath.Dir(dir) {
		t.Fatalf("unexpected directory listing: %d", w.Code)
	}
	for _, raw := range []string{"relative/path", filepath.Join(dir, "missing"), filepath.Join(dir, "private-token.txt"), `\\server\share`} {
		if w := call(s, "GET", "/api/migration/directories?path="+url.QueryEscape(raw), "", cookie, "", ""); w.Code != 400 {
			t.Fatalf("invalid path accepted: %d", w.Code)
		}
	}
}
