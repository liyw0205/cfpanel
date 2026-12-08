package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestResourceCreateJournalValidation(t *testing.T) {
	base := ResourceCreateFile{Schema: 1, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Items: []ResourceCreateIntent{{TaskID: strings.Repeat("b", 24), Provider: "workers", Type: "kv_namespace", Name: "fixture", CreatedAt: time.Now().UTC()}}}
	data, _ := json.Marshal(base)
	if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), data); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*ResourceCreateFile){
		func(f *ResourceCreateFile) { f.Schema = 2 }, func(f *ResourceCreateFile) { f.AccountID = "bad" }, func(f *ResourceCreateFile) { f.ProfileID = strings.Repeat("c", 32) },
		func(f *ResourceCreateFile) { f.Items = append(f.Items, f.Items[0]) }, func(f *ResourceCreateFile) { f.Items[0].ResourceID = "bad" },
		func(f *ResourceCreateFile) { f.Items[0].Provider = "dns" }, func(f *ResourceCreateFile) { f.Items[0].CreatedAt = time.Time{} },
		func(f *ResourceCreateFile) { f.Items[0].Jurisdiction = "eu" },
	} {
		var file ResourceCreateFile
		_ = json.Unmarshal(data, &file)
		mutate(&file)
		invalid, _ := json.Marshal(file)
		if _, err := ParseResourceCreateFile(ResourceCreatePath("legacy"), invalid); err == nil {
			t.Fatal("invalid journal accepted")
		}
	}
}
