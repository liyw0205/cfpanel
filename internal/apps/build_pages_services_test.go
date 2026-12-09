package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

func TestPagesSourceServicesRecordSchemaAndArtifactIdentity(t *testing.T) {
	now := time.Now().UTC()
	receipt := sourcebuild.Receipt{BuildID: strings.Repeat("a", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("b", 64), Target: "pages", Root: ".", Output: "dist", CompatibilityDate: "2026-01-01", Services: []sourcebuild.ServiceParams{{Name: "API", Service: "api"}}}, Image: "sha256:" + strings.Repeat("c", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: strings.Repeat("d", 64), CreatedAt: now}
	hooks := []int{}
	m := &Manager{ResolveBuild: func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }, BeforePagesServices: func() error { hooks = append(hooks, 42); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
	source, err := m.buildSource(receipt.BuildID, "pages", receipt.ArtifactSHA256, "preview", "preview", strings.Repeat("e", 24))
	if err != nil {
		t.Fatal("services changed artifact identity", err)
	}
	record := Record{Schema: 17, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "pages", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("f", 64), BuildSource: source, Pages: &PagesIntent{Kind: "adopt", ProjectID: "project-1", ProductionBranch: "main", StartedAt: now}, CreatedAt: now, UpdatedAt: now}
	parse := func() error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "pages", "fixture"), data)
		return err
	}
	if parse() == nil {
		t.Fatal("old Pages format accepted service source")
	}
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 18 || len(hooks) != 2 || hooks[0] != 42 || parse() != nil {
		t.Fatal("Pages source schema gate failed", hooks, err)
	}
	record.Schema = 17
	record.BuildSource.Receipt.Params.Services = nil
	if parse() != nil {
		t.Fatal("old Pages source rejected")
	}
	hooks = nil
	if err := m.prepareBuildRecord(&record); err != nil || len(hooks) != 1 || hooks[0] != 26 {
		t.Fatal("empty services upgraded format")
	}
	record.BuildSource.Receipt.Params.Services = []sourcebuild.ServiceParams{{Name: "API", Service: "../bad"}}
	if err := m.prepareBuildRecord(&record); err == nil || len(hooks) != 1 {
		t.Fatal("invalid source changed config")
	}
}
