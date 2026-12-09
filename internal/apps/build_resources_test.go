package apps

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

func TestSourceResourceRecordSchemaProtectionAndCompatibility(t *testing.T) {
	for _, provider := range []string{"workers", "pages"} {
		now := time.Now().UTC()
		receipt := sourcebuild.Receipt{BuildID: strings.Repeat("a", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("b", 64), Target: provider, Root: ".", Entry: "index.js", Output: "dist", CompatibilityDate: "2026-01-01", Resources: []sourcebuild.ResourceParams{{Name: "CACHE", Type: "kv_namespace", Resource: strings.Repeat("c", 32)}}}, Image: "sha256:" + strings.Repeat("d", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: strings.Repeat("e", 64), CreatedAt: now}
		hooks := []int{}
		m := &Manager{ResolveBuild: func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }, BeforeBuildResources: func() error { hooks = append(hooks, 44); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
		environment, branch, oldSchema, newSchema := "production", "", 11, 22
		if provider == "pages" {
			environment, branch, oldSchema, newSchema = "preview", "preview", 17, 19
		}
		source, err := m.buildSource(receipt.BuildID, provider, receipt.ArtifactSHA256, environment, branch, strings.Repeat("f", 24))
		if err != nil {
			t.Fatal(err)
		}
		record := Record{Schema: oldSchema, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: provider, Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("b", 64), BuildSource: source, CreatedAt: now, UpdatedAt: now}
		if provider == "pages" {
			record.Pages = &PagesIntent{Kind: "adopt", ProjectID: "project-1", ProductionBranch: "main", StartedAt: now}
		}
		parse := func() error {
			data, _ := json.Marshal(record)
			_, err := ParseRecord(RecordPath("legacy", provider, "fixture"), data)
			return err
		}
		if parse() == nil {
			t.Fatal("old format accepted resource source")
		}
		if err := m.prepareBuildRecord(&record); err != nil || record.Schema != newSchema || len(hooks) != 2 || hooks[0] != 44 || parse() != nil {
			t.Fatal("source gate failed", provider, hooks, err)
		}
		record.Schema = oldSchema
		record.BuildSource.Receipt.Params.Resources = nil
		hooks = nil
		if err := m.prepareBuildRecord(&record); err != nil || record.Schema != oldSchema || len(hooks) != 1 || hooks[0] != 26 || parse() != nil {
			t.Fatal("old source upgraded or rejected", provider, hooks, err)
		}
		record.BuildSource.Receipt.Params.Resources = receipt.Params.Resources
		m.BeforeBuildResources = func() error { return errors.New("fixture schema failure") }
		hooks = nil
		if err := m.prepareBuildRecord(&record); err == nil || len(hooks) != 0 {
			t.Fatal("failed new schema gate continued")
		}
	}
}
