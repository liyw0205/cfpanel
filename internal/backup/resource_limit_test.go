package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestLargeResourceIntentBackupAndRestore(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	targets := make([]apps.KVKeyState, 1000)
	for i := range targets {
		targets[i] = apps.KVKeyState{Key: fmt.Sprintf("key-%04d", i), Exists: true, SHA256: strings.Repeat("a", 64), MetadataSHA256: strings.Repeat("b", 64)}
	}
	file := apps.ResourceCreateFile{Schema: 3, ProfileID: "legacy", AccountID: strings.Repeat("c", 32), Items: []apps.ResourceCreateIntent{}, Resources: []apps.ManagedResource{{ID: strings.Repeat("e", 24), Provider: "pages", Ownership: "referenced", Revision: 2, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{Type: "kv_namespace", ID: strings.Repeat("a", 32), Name: "data"}, KV: &apps.KVMutationIntent{TaskID: strings.Repeat("d", 24), Mode: "import", RequestHash: strings.Repeat("f", 64), Targets: targets, CreatedAt: time.Now().UTC()}}}}
	raw, _ := json.Marshal(file)
	name := apps.ResourceCreatePath("legacy")
	if len(raw) <= int(MaxFileSize) {
		t.Fatal("fixture too small")
	}
	if _, err := apps.ParseResourceCreateFile(name, raw); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte(`{"schemaVersion":29}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(name, raw); err != nil {
		t.Fatal(err)
	}
	files, err := Collect(s)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := Pack(files, "v0.45.0")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(packed)
	if err != nil || !bytes.Equal(parsed[name], raw) {
		t.Fatal("large resource ZIP", err)
	}
	if err := Replace(s, parsed, nil); err != nil {
		t.Fatal("large restore transaction", err)
	}
	if got, err := s.Read(name, apps.ResourceFileLimit); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("lost resource intent", err)
	}
	files["cloudflare/cert.pem"] = make([]byte, MaxFileSize+1)
	if _, err := Pack(files, "v0.45.0"); err == nil {
		t.Fatal("unrelated file limit expanded")
	}
}
