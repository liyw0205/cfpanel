package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestQueueOperationArchivePreservesLargeOwnershipRecords(t *testing.T) {
	for _, profile := range []string{"legacy", strings.Repeat("a", 32)} {
		t.Run(profile, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Write("config.json", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if profile != "legacy" {
				if err := s.WriteJSON("cloudflare/accounts/registry.json", map[string]any{"schema": 1, "profiles": []map[string]string{{"id": profile}}}); err != nil {
					t.Fatal(err)
				}
			}
			file := apps.QueueOperationFile{Schema: 1, ProfileID: profile, AccountID: strings.Repeat("b", 32), Items: []apps.QueueOperation{}, Owned: []apps.QueueIdentity{}}
			for index := range 512 {
				file.Owned = append(file.Owned, apps.QueueIdentity{QueueID: fmt.Sprintf("%032x", index), Name: strings.Repeat("n", 256), CreatedOn: "2026-12-09T00:00:00Z"})
			}
			data, _ := json.Marshal(file)
			path := apps.QueueOperationPath(profile)
			if int64(len(data)) <= MaxFileSize {
				t.Fatal("fixture must exceed the ordinary file limit")
			}
			if err := s.Write(path, data); err != nil {
				t.Fatal(err)
			}
			files, err := Collect(s)
			if err != nil || !bytes.Equal(files[path], data) {
				t.Fatal("queue file not collected", err)
			}
			archive, err := Pack(files, "v0.61.0")
			if err != nil {
				t.Fatal(err)
			}
			parsed, _, err := Parse(archive)
			if err != nil || !bytes.Equal(parsed[path], data) {
				t.Fatal("queue archive lost ownership", err)
			}
			if _, err := apps.ParseQueueOperationFile(path, parsed[path]); err != nil {
				t.Fatal(err)
			}
			files[path] = bytes.Repeat([]byte("x"), (1<<20)+1)
			if _, err := Pack(files, "v0.61.0"); err == nil {
				t.Fatal("oversized queue record accepted")
			}
		})
	}
}
