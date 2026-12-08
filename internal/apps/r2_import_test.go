package apps

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestR2ImportPreservesBytesAndRejectsUnsupportedMetadata(t *testing.T) {
	now, value := time.Now().UTC(), []byte{0, 255, 1}
	base := R2ExportManifest{Format: "cfpanel-r2-export", Schema: 1, AccountID: strings.Repeat("a", 32), Bucket: cloudflareapi.WorkerResource{Type: "r2_bucket", ID: "source-data", Name: "source-data", Jurisdiction: "eu"}, StartedAt: now, CompletedAt: now, Items: []R2ExportItem{{R2Object: cloudflareapi.R2Object{Key: "../%?中文", Size: 3, ETag: "etag", LastModified: now.Format(time.RFC3339), StorageClass: "Standard", HTTPMetadata: json.RawMessage(`{"contentEncoding":"gzip"}`)}, File: "objects/000001.bin", SHA256: kvHash(value), ReadAt: now}}}
	pack := func(m R2ExportManifest, tail string, duplicate bool) []byte {
		t.Helper()
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		raw, _ := json.Marshal(m)
		f, _ := w.Create("manifest.json")
		_, _ = f.Write(append(raw, []byte(tail)...))
		for i := range m.Items {
			f, _ = w.Create(fmt.Sprintf("objects/%06d.bin", i+1))
			_, _ = f.Write(value)
		}
		if duplicate {
			f, _ = w.Create("manifest.json")
			_, _ = f.Write(raw)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	archive := pack(base, "", false)
	writes, err := ParseR2Import(archive)
	if err != nil || len(writes) != 1 || !bytes.Equal(writes[0].Data, value) || writes[0].Key != base.Items[0].Key || string(writes[0].HTTPMetadata) != `{"contentEncoding":"gzip"}` {
		t.Fatal("import changed bytes/metadata", err)
	}
	for _, mutate := range []func(*R2ExportManifest){
		func(m *R2ExportManifest) { m.Schema = 2 }, func(m *R2ExportManifest) { m.Atomic = true },
		func(m *R2ExportManifest) { m.Items[0].File = "../escape" }, func(m *R2ExportManifest) { m.Items[0].Size++ },
		func(m *R2ExportManifest) { m.Items[0].SHA256 = strings.Repeat("0", 64) }, func(m *R2ExportManifest) { m.Prefix = "other" },
		func(m *R2ExportManifest) { m.Items[0].CustomMetadata = json.RawMessage(`{"preserve":"me"}`) },
		func(m *R2ExportManifest) { m.Items[0].HTTPMetadata = json.RawMessage(`{"future":"preserve"}`) },
		func(m *R2ExportManifest) { m.Items[0].SSEC = true }, func(m *R2ExportManifest) { m.Items[0].StorageClass = "Unknown" },
		func(m *R2ExportManifest) {
			m.Items = append(m.Items, m.Items[0])
			m.Items[1].File = "objects/000002.bin"
		},
		func(m *R2ExportManifest) { m.CompletedAt = time.Time{} },
	} {
		raw, _ := json.Marshal(base)
		var invalid R2ExportManifest
		_ = json.Unmarshal(raw, &invalid)
		mutate(&invalid)
		if _, err := ParseR2Import(pack(invalid, "", false)); err == nil {
			t.Fatal("invalid archive accepted", string(raw))
		}
	}
	for _, data := range [][]byte{pack(base, "{}", false), pack(base, "", true)} {
		if _, err := ParseR2Import(data); err == nil {
			t.Fatal("trailing/duplicate manifest accepted")
		}
	}
}

func TestR2IntentSchemaAndStages(t *testing.T) {
	now := time.Now().UTC()
	input, err := PrepareR2Mutation(R2MutationRequest{Revision: 1, Mode: "write", Key: "key", StorageClass: "Standard"}, []byte{})
	if err != nil {
		t.Fatal(err)
	}
	targets := input.targets()
	targets[0].BeforeHash = strings.Repeat("b", 64)
	entry := ManagedResource{ID: strings.Repeat("e", 24), Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: now, Resource: cloudflareapi.WorkerResource{Type: "r2_bucket", ID: "site-data", Name: "site-data"}, R2: &R2MutationIntent{TaskID: strings.Repeat("f", 24), Mode: "write", RequestHash: input.SHA256, Targets: targets, CreatedAt: now}}
	file := ResourceCreateFile{Schema: 5, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Items: []ResourceCreateIntent{}, Resources: []ManagedResource{entry}}
	raw, _ := json.Marshal(file)
	if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), raw); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*ResourceCreateFile){
		func(f *ResourceCreateFile) { f.Schema = 4 }, func(f *ResourceCreateFile) { f.Schema = 6 },
		func(f *ResourceCreateFile) { f.Resources[0].R2.Targets[0].Stage = "done" },
		func(f *ResourceCreateFile) { f.Resources[0].R2.Targets[0].BeforeHash = "" },
		func(f *ResourceCreateFile) { f.Resources[0].R2.Targets[0].SHA256 = "" },
		func(f *ResourceCreateFile) { f.Resources[0].R2.Mode = "delete" },
		func(f *ResourceCreateFile) {
			f.Resources[0].Delete = &ResourceDeleteIntent{TaskID: strings.Repeat("d", 24), Fingerprint: strings.Repeat("c", 64), CreatedAt: now}
		},
		func(f *ResourceCreateFile) {
			intent := f.Resources[0].R2
			intent.Mode = "import"
			second := intent.Targets[0]
			second.Key = "second"
			second.Stage = "verified"
			intent.Targets = append(intent.Targets, second)
		},
	} {
		var invalid ResourceCreateFile
		_ = json.Unmarshal(raw, &invalid)
		mutate(&invalid)
		data, _ := json.Marshal(invalid)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), data); err == nil {
			t.Fatal("invalid intent accepted", string(data))
		}
	}
}
