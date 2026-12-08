package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestWorkerRollbackRecordCompatibility(t *testing.T) {
	now, hash := time.Now().UTC(), strings.Repeat("a", 64)
	base := Record{Schema: 10, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "created", Status: "ready", Revision: 1, Fingerprint: hash, CreatedAt: now, UpdatedAt: now,
		Intent:   &WorkerIntent{SourceSHA256: hash, CompatibilityDate: "2026-12-01"},
		Update:   &WorkerUpdateState{Before: WorkerVersionSnapshot{VersionID: "v1", DeploymentID: "d1", SourceSHA256: hash, SettingsSHA256: hash}, ModuleName: "index.js", SourceSHA256: hash, SettingsSHA256: hash, ResultVersionID: "v2", ResultDeploymentID: "d2", ResolvedBy: "verified", StartedAt: now},
		Rollback: &WorkerRollbackState{Status: "unknown", TaskID: strings.Repeat("a", 24), WorkerTag: strings.Repeat("b", 32), BeforeDeploymentID: "d2", BeforeVersions: []cloudflareapi.WorkerTraffic{{VersionID: "v2", Percentage: 100}}, TargetVersionID: "v1", StartedAt: now},
	}
	check := func(record Record, valid bool) {
		t.Helper()
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath(record.ProfileID, record.Provider, record.Name), data)
		if (err == nil) != valid {
			t.Fatalf("record compatibility: wanted valid=%t, got %v", valid, err)
		}
	}
	check(base, true)
	for _, change := range []func(*Record){
		func(r *Record) { r.Schema = 9 },
		func(r *Record) { r.Status = "deploying" },
		func(r *Record) { r.Provider = "pages" },
		func(r *Record) { r.Intent = nil },
		func(r *Record) { r.Rollback.WorkerTag = "other" },
		func(r *Record) { r.Rollback.Status = "ready" },
		func(r *Record) { r.Rollback.SubmittedDeploymentID = "d2" },
		func(r *Record) { r.Rollback.RequiresSecrets = true },
	} {
		r := base
		state := *base.Rollback
		r.Rollback = &state
		change(&r)
		check(r, false)
	}
	state := *base.Rollback
	state.Status, state.ResultDeploymentID, state.SubmittedDeploymentID = "verified", "d3", "d3"
	base.Rollback = &state
	check(base, true)
	state.Status, state.ResultDeploymentID, state.SubmittedDeploymentID, state.RequiresSecrets = "rejected", "", "", true
	check(base, true)
}
