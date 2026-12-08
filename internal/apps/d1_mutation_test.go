package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestD1IntentSchemaAndExecutionValidation(t *testing.T) {
	now := time.Now().UTC()
	entry := ManagedResource{ID: strings.Repeat("a", 24), Provider: "pages", Ownership: "referenced", Revision: 1, CreatedAt: now, Resource: cloudflareapi.WorkerResource{Type: "d1", ID: "11111111-2222-4333-8444-555555555555", Name: "db"}, D1: &D1MutationIntent{D1Execution: D1Execution{TaskID: strings.Repeat("b", 24), Purpose: "migrate", Label: "v1", SHA256: strings.Repeat("a", 64), Bytes: 12, CreatedAt: now}, Stage: "polling", Bookmark: "mark"}}
	file := ResourceCreateFile{Schema: 4, ProfileID: "legacy", AccountID: strings.Repeat("c", 32), Items: []ResourceCreateIntent{}, Resources: []ManagedResource{entry}}
	data, _ := json.Marshal(file)
	if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), data); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*ResourceCreateFile){
		func(f *ResourceCreateFile) { f.Schema = 3 },
		func(f *ResourceCreateFile) { f.Resources[0].D1.Bookmark = "" },
		func(f *ResourceCreateFile) { f.Resources[0].D1.Stage = "starting" },
		func(f *ResourceCreateFile) { f.Resources[0].D1.Purpose = "auto-migrate" },
		func(f *ResourceCreateFile) { f.Resources[0].D1.Label = "" },
		func(f *ResourceCreateFile) { f.Resources[0].D1.Outcome = "complete" },
		func(f *ResourceCreateFile) {
			f.Resources[0].Delete = &ResourceDeleteIntent{TaskID: strings.Repeat("d", 24), Fingerprint: strings.Repeat("d", 64), CreatedAt: now}
		},
		func(f *ResourceCreateFile) {
			f.Resources[0].Resource.Type = "kv_namespace"
			f.Resources[0].Resource.ID = strings.Repeat("c", 32)
		},
	} {
		var changed ResourceCreateFile
		_ = json.Unmarshal(data, &changed)
		mutate(&changed)
		raw, _ := json.Marshal(changed)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), raw); err == nil {
			t.Fatal("invalid intent accepted", string(raw))
		}
	}
	request := D1MutationRequest{Revision: 1, Purpose: "migrate", Label: "v1", SQL: "INSERT INTO t VALUES('private');"}
	prepared, err := PrepareD1Mutation(request, nil)
	if err != nil || prepared.Request.SQL != "" || string(prepared.Data) != request.SQL {
		t.Fatal("raw SQL in task metadata", err)
	}
	if _, err := PrepareD1Mutation(request, []byte(request.SQL)); err == nil {
		t.Fatal("ambiguous source accepted")
	}
	request.SQL = ""
	if _, err := PrepareD1Mutation(request, []byte{0xff}); err == nil {
		t.Fatal("non UTF-8 SQL accepted")
	}
}
