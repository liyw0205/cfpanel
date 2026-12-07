package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
)

func checkWorkerHistoryHTTP(t *testing.T, s *Server, cookie *http.Cookie, csrf, base string, entry apps.WorkerHistoryEntry) {
	t.Helper()
	if response := call(s, http.MethodGet, base+"/history", "", nil, "", ""); response.Code != http.StatusUnauthorized {
		t.Fatal("history is public")
	}
	response := call(s, http.MethodGet, base+"/history", "", cookie, csrf, "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "export default") || strings.Contains(response.Body.String(), "original") || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unsafe history list: %d", response.Code)
	}
	response = call(s, http.MethodGet, base+"/history/"+entry.ID, "", cookie, csrf, "")
	var detail apps.WorkerHistoryDetail
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil || !strings.Contains(string(detail.Settings), "original") || strings.Contains(response.Body.String(), "secret-fixture") || detail.Entry.VersionID != "version-1" {
		t.Fatalf("snapshot detail incomplete: %d", response.Code)
	}
	response = call(s, http.MethodGet, base+"/history/"+entry.ID+"/download", "", cookie, csrf, "")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/zip" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("snapshot export failed: %d", response.Code)
	}
	reader, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range reader.File {
		if file.Mode().Perm()&0077 != 0 {
			t.Fatal("snapshot export permissions")
		}
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil || bytes.Contains(data, []byte("secret-fixture")) {
			t.Fatal("secret exported", err)
		}
		files[file.Name] = data
	}
	if len(files) != 3 || !bytes.Contains(files["modules/main.mjs"], []byte("original")) || !bytes.Contains(files["settings.json"], []byte("original")) || !bytes.Contains(files["manifest.json"], []byte("version-1")) {
		t.Fatal("incomplete snapshot archive")
	}
}
