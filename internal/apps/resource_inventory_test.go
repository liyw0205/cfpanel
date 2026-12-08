package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestResourceInventorySchemaAndIdentity(t *testing.T) {
	entry := ManagedResource{ID: strings.Repeat("e", 24), Provider: "workers", Ownership: "created", Revision: 1, CreatedAt: time.Now().UTC(), Resource: cloudflareapi.WorkerResource{ID: strings.Repeat("b", 32), Name: "data", Type: "kv_namespace"}}
	base := ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Items: []ResourceCreateIntent{}, Resources: []ManagedResource{entry}}
	data, _ := json.Marshal(base)
	if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), data); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*ResourceCreateFile){
		func(f *ResourceCreateFile) { f.Schema = 1 },
		func(f *ResourceCreateFile) { f.Resources = append(f.Resources, f.Resources[0]) },
		func(f *ResourceCreateFile) { f.Resources[0].Ownership = "adopted" },
		func(f *ResourceCreateFile) { f.Resources[0].Provider = "dns" },
		func(f *ResourceCreateFile) { f.Resources[0].Resource.Jurisdiction = "eu" },
		func(f *ResourceCreateFile) { f.Resources[0].Resource.CreatedAt = "yesterday" },
		func(f *ResourceCreateFile) { f.Resources[0].Revision = 0 },
		func(f *ResourceCreateFile) { f.Resources[0].Delete = &ResourceDeleteIntent{TaskID: "invalid"} },
		func(f *ResourceCreateFile) {
			f.Resources[0].Ownership = "referenced"
			f.Resources[0].Delete = &ResourceDeleteIntent{TaskID: strings.Repeat("a", 24), Fingerprint: strings.Repeat("a", 64), CreatedAt: time.Now().UTC()}
		},
	} {
		var file ResourceCreateFile
		_ = json.Unmarshal(data, &file)
		mutate(&file)
		invalid, _ := json.Marshal(file)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), invalid); err == nil {
			t.Fatal("invalid inventory accepted")
		}
	}
	left := cloudflareapi.WorkerResource{Type: "r2_bucket", ID: "bucket-data", Name: "bucket-data", CreatedAt: "2026-12-09T00:00:00Z"}
	right := left
	right.CreatedAt = "2026-12-09T08:00:00+08:00"
	if !sameManagedIdentity(left, right) {
		t.Fatal("equivalent R2 creation time mismatch")
	}
	right.CreatedAt = "2026-12-09T00:00:01Z"
	if sameManagedIdentity(left, right) {
		t.Fatal("replacement bucket accepted")
	}
	right.CreatedAt = ""
	if sameManagedIdentity(left, right) {
		t.Fatal("missing bucket generation accepted")
	}
}
