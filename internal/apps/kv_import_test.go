package apps

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestKVImportValidationAndPrecision(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Unix() + 3600
	value := []byte{0, 255, 10}
	base := KVExportManifest{Format: "cfpanel-kv-export", Schema: 1, AccountID: strings.Repeat("a", 32), Namespace: cloudflareapi.WorkerResource{Type: "kv_namespace", ID: strings.Repeat("b", 32), Name: "data"}, StartedAt: now, CompletedAt: now, Items: []KVExportItem{{KVKey: cloudflareapi.KVKey{Name: "binary", Metadata: json.RawMessage(`{"large":9007199254740993}`), Expiration: &expires}, File: "values/000001.bin", Size: len(value), SHA256: kvHash(value), ValueExpiration: &expires, ReadAt: now}}}
	pack := func(manifest KVExportManifest, tail string, duplicate bool) []byte {
		t.Helper()
		var buf bytes.Buffer
		writer := zip.NewWriter(&buf)
		raw, _ := json.Marshal(manifest)
		dst, _ := writer.Create("manifest.json")
		_, _ = dst.Write(append(raw, []byte(tail)...))
		for i := range manifest.Items {
			dst, _ = writer.Create(fmt.Sprintf("values/%06d.bin", i+1))
			_, _ = dst.Write(value)
		}
		if duplicate {
			dst, _ = writer.Create("manifest.json")
			_, _ = dst.Write(raw)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	writes, skipped, err := ParseKVImport(pack(base, "", false), false, now)
	if err != nil || len(writes) != 1 || len(skipped) != 0 || !bytes.Equal(writes[0].Data, value) || string(writes[0].Metadata) != `{"large":9007199254740993}` || *writes[0].Expiration != expires {
		t.Fatal("import lost bytes/precision/expiration", err)
	}
	for _, change := range []func(*KVExportManifest){
		func(m *KVExportManifest) { m.Schema = 2 }, func(m *KVExportManifest) { m.Atomic = true }, func(m *KVExportManifest) { m.Items[0].SHA256 = strings.Repeat("0", 64) },
		func(m *KVExportManifest) { m.Items[0].File = "../escape" }, func(m *KVExportManifest) { m.Items[0].Size++ }, func(m *KVExportManifest) { m.Prefix = "different" },
		func(m *KVExportManifest) {
			m.Items = append(m.Items, m.Items[0])
			m.Items[1].File = "values/000002.bin"
		},
		func(m *KVExportManifest) { n := int64(-1); m.Items[0].Expiration = &n; m.Items[0].ValueExpiration = &n },
		func(m *KVExportManifest) { m.Items[0].ValueExpiration = nil }, func(m *KVExportManifest) { m.CompletedAt = time.Time{} },
	} {
		raw, _ := json.Marshal(base)
		var invalid KVExportManifest
		_ = json.Unmarshal(raw, &invalid)
		change(&invalid)
		if _, _, err := ParseKVImport(pack(invalid, "", false), true, now); !errors.Is(err, ErrKVArchive) {
			t.Fatal("invalid import accepted", err)
		}
	}
	for _, archive := range [][]byte{pack(base, "{}", false), pack(base, "", true)} {
		if _, _, err := ParseKVImport(archive, false, now); !errors.Is(err, ErrKVArchive) {
			t.Fatal("trailing/duplicate accepted", err)
		}
	}
	expires = now.Unix() + 30
	if _, _, err := ParseKVImport(pack(base, "", false), false, now); !errors.Is(err, ErrKVExpiration) {
		t.Fatal("expiration accepted", err)
	}
	if values, skipped, err := ParseKVImport(pack(base, "", false), true, now); err != nil || len(values) != 0 || len(skipped) != 1 {
		t.Fatal("explicit skip", err)
	}
	if _, err := PrepareKVMutation(KVMutationRequest{Revision: 1, Mode: "import", SkipExpired: true}, pack(base, "", false), now); !errors.Is(err, ErrInput) {
		t.Fatal("empty import accepted", err)
	}
}

func TestKVIntentSchemaAndInput(t *testing.T) {
	now := time.Now().UTC()
	input, err := PrepareKVMutation(KVMutationRequest{Revision: 1, Mode: "write", Values: []KVInputValue{{Key: "empty", Encoding: "utf8", MetadataJSON: ` {"n":9007199254740993} `}}}, nil, now)
	if err != nil || len(input.Writes) != 1 || string(input.Writes[0].Metadata) != `{"n":9007199254740993}` {
		t.Fatal(err)
	}
	intent := &KVMutationIntent{TaskID: strings.Repeat("e", 24), Mode: "write", RequestHash: input.SHA256, Targets: input.targets(), CreatedAt: now}
	entry := ManagedResource{ID: strings.Repeat("f", 24), Provider: "pages", Ownership: "referenced", Revision: 2, CreatedAt: now, Resource: cloudflareapi.WorkerResource{Type: "kv_namespace", ID: strings.Repeat("a", 32), Name: "data"}, KV: intent}
	file := ResourceCreateFile{Schema: 3, ProfileID: "legacy", AccountID: strings.Repeat("b", 32), Items: []ResourceCreateIntent{}, Resources: []ManagedResource{entry}}
	for _, schema := range []int{3, 4, 5} {
		file.Schema = schema
		raw, _ := json.Marshal(file)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), raw); err != nil {
			t.Fatal("compatible schema rejected KV intent", schema, err)
		}
	}
	for _, schema := range []int{1, 2, 6} {
		file.Schema = schema
		raw, _ := json.Marshal(file)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), raw); err == nil {
			t.Fatal("schema accepted intent", schema)
		}
	}
	for _, metadata := range []string{`{} {}`, `{"broken":}`, strings.Repeat(" ", 1025)} {
		if _, err := canonicalKVMetadata([]byte(metadata)); err == nil {
			t.Fatal("invalid metadata accepted")
		}
	}
	if _, err := PrepareKVMutation(KVMutationRequest{Revision: 1, Mode: "write", Values: []KVInputValue{{Key: "x", Encoding: "base64", Data: "%%%"}}}, nil, now); err == nil {
		t.Fatal("bad base64 accepted")
	}
}
