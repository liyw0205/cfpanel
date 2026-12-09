package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/sourcebuild"
)

func TestSourceQueueDefaultsSchemaAndArtifactIdentity(t *testing.T) {
	receipt := sourcebuild.Receipt{BuildID: strings.Repeat("a", 24), Params: sourcebuild.Params{SourceID: strings.Repeat("b", 64), Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", Queues: []sourcebuild.QueueParams{{Name: "JOBS", QueueName: "jobs"}}}, Image: "sha256:" + strings.Repeat("c", 64), Wrangler: sourcebuild.WranglerVersion, ArtifactSHA256: strings.Repeat("d", 64), CreatedAt: time.Now().UTC()}
	hooks := []int{}
	m := &Manager{ResolveBuild: func(string) (sourcebuild.Result, error) { return sourcebuild.Result{Receipt: receipt}, nil }, BeforeBuildQueues: func() error { hooks = append(hooks, 38); return nil }, BeforeBuildSource: func() error { hooks = append(hooks, 26); return nil }}
	source, err := m.buildSource(receipt.BuildID, "workers", receipt.ArtifactSHA256, "production", "", strings.Repeat("e", 24))
	if err != nil {
		t.Fatal("queue defaults changed artifact identity", err)
	}
	record := Record{Schema: 18, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "producer", Ownership: "adopted", Status: "ready", Revision: 1, Fingerprint: strings.Repeat("f", 64), BuildSource: source, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	parse := func() error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "workers", "producer"), data)
		return err
	}
	if parse() == nil {
		t.Fatal("queue defaults accepted by old record format")
	}
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 19 || len(hooks) != 2 || hooks[0] != 38 || parse() != nil {
		t.Fatal("queue build schema gate failed", hooks, err)
	}
	zero := 0
	record.BuildSource.Receipt.Params.Queues[0].DeliveryDelay = &zero
	if parse() == nil {
		t.Fatal("delay source accepted by old record")
	}
	m.BeforeWorkerQueueDelay = func() error { hooks = append(hooks, 43); return nil }
	if err := m.prepareBuildRecord(&record); err != nil || record.Schema != 21 || parse() != nil || len(hooks) != 5 || hooks[3] != 43 {
		t.Fatal("delay source schema failed", hooks, err)
	}
	record.BuildSource.Receipt.Params.Queues[0].QueueName = " invalid"
	if err := m.prepareBuildRecord(&record); err == nil || len(hooks) != 5 {
		t.Fatal("invalid source mutated config")
	}
}
