package apps

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

func TestSourceDurableObjectRecordSchemaProtectionAndOldSourceCompatibility(t *testing.T) {
	now := time.Now().UTC()
	receipt := sourcebuild.Receipt{BuildID: strings.Repeat("a", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("b", 64), Target: "workers", Root: ".", Entry: "index.js", CompatibilityDate: "2026-01-01", DurableObjects: []sourcebuild.DurableObjectParams{{Name: "ROOM", ClassName: "$Room", ScriptName: "rooms"}}}, Image: "sha256:" + strings.Repeat("c", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: strings.Repeat("d", 64), CreatedAt: now}
	hooks := []int{}
	m := &Manager{BeforeBuildDurableObjects: func() error { hooks = append(hooks, 46); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
	record := Record{Schema: 23, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("b", 64), BuildSource: &BuildSource{Receipt: receipt, TaskID: strings.Repeat("e", 24), Environment: "production", RecordedAt: now}, CreatedAt: now, UpdatedAt: now}
	parse := func() error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data)
		return err
	}
	if parse() == nil {
		t.Fatal("old Worker format accepted DO source")
	}
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 24 || len(hooks) != 2 || hooks[0] != 46 || parse() != nil {
		t.Fatal("source gate failed", record, hooks, err)
	}
	record.Schema, record.BuildSource.Receipt.Params.DurableObjects = 23, nil
	hooks = nil
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 23 || len(hooks) != 1 || hooks[0] != 26 || parse() != nil {
		t.Fatal("old source rejected or unnecessarily upgraded", hooks, err)
	}
	record.BuildSource.Receipt.Params.DurableObjects = receipt.Params.DurableObjects
	m.BeforeBuildSource = nil
	hooks = nil
	if err := m.prepareBuildRecord(&record); err != nil || len(hooks) != 1 || hooks[0] != 46 {
		t.Fatal("DO gate incorrectly depended on general source hook", hooks, err)
	}
	m.BeforeBuildDurableObjects = func() error { return errors.New("fixture schema failure") }
	if m.prepareBuildRecord(&record) == nil {
		t.Fatal("failed schema gate continued")
	}
}
