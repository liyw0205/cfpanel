package apps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func versionUpdateRecordFixture(t *testing.T) (*Manager, Credential, *Record) {
	t.Helper()
	m, credential, record, state := versionHistoryFixture(t)
	tags := []string{"updated"}
	plan, err := cloudflareapi.PrepareWorkerVersionUpdate(record.Name, state.VersionContent, state.ScriptSettings, cloudflareapi.WorkerVersionUpdateInput{WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{ScriptSettings: &cloudflareapi.WorkerScriptSettingsChange{Tags: &tags}}})
	if err != nil {
		t.Fatal(err)
	}
	_, beforeScript, err := cloudflareapi.WorkerVersionStateDigests(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	record.Schema, record.Status, record.TaskID = 26, "deploying", strings.Repeat("2", 24)
	record.Update = &WorkerUpdateState{
		Before:     WorkerVersionSnapshot{VersionID: state.VersionID, DeploymentID: state.DeploymentID, SourceSHA256: state.SourceSHA256, SettingsSHA256: state.SettingsSHA256, BundleSHA256: state.BundleSHA256},
		ModuleName: plan.MainModule, SourceSHA256: plan.SourceSHA256, SettingsSHA256: plan.SettingsSHA256, BundleSHA256: plan.BundleSHA256, NeedsAcceptance: plan.NeedsAcceptance, StartedAt: time.Now().UTC(),
		Version: &WorkerVersionUpdateState{BaseNumber: state.VersionNumber, BeforeArtifactSHA256: state.ArtifactSHA256, ArtifactSHA256: plan.ArtifactSHA256, RuntimeSettingsSHA256: plan.RuntimeSettingsSHA256, BeforeScriptSettingsSHA256: beforeScript, ScriptSettingsSHA256: plan.ScriptSettingsSHA256, ScriptSettingsRequired: true},
	}
	return m, credential, record
}

func TestWorkerVersionUpdateRecordRequiresDurablePhaseEvidence(t *testing.T) {
	_, _, record := versionUpdateRecordFixture(t)
	upload := func(r *Record) {
		r.Update.UploadAccepted = true
		r.Update.Version.UploadedVersionID = "22222222-2222-4222-8222-222222222222"
		r.Update.Version.UploadedNumber = 4
		r.Update.Version.UploadedAt = time.Now().UTC()
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Record)
		valid bool
	}{
		{"before upload", func(*Record) {}, true},
		{"known upload", upload, true},
		{"submitted settings", func(r *Record) { upload(r); r.Update.Version.ScriptSettingsSubmitted = true }, true},
		{"older format", func(r *Record) { r.Schema = 25 }, false},
		{"future format", func(r *Record) { r.Schema = 30 }, false},
		{"accepted without ID", func(r *Record) { r.Update.UploadAccepted = true }, false},
		{"ID without receipt", func(r *Record) { r.Update.Version.UploadedVersionID = "22222222-2222-4222-8222-222222222222" }, false},
		{"alias", func(r *Record) { upload(r); r.Update.Version.UploadedVersionID = "latest" }, false},
		{"base reused", func(r *Record) { upload(r); r.Update.Version.UploadedVersionID = r.Update.Before.VersionID }, false},
		{"old number", func(r *Record) { upload(r); r.Update.Version.UploadedNumber = r.Update.Version.BaseNumber }, false},
		{"no timestamp", func(r *Record) { upload(r); r.Update.Version.UploadedAt = time.Time{} }, false},
		{"submitted before upload", func(r *Record) { r.Update.Version.ScriptSettingsSubmitted = true }, false},
		{"accepted before submitted", func(r *Record) { upload(r); r.Update.Version.ScriptSettingsAccepted = true }, false},
		{"missing runtime hash", func(r *Record) { r.Update.Version.RuntimeSettingsSHA256 = "" }, false},
		{"unsubmitted settings not ready", func(r *Record) {
			upload(r)
			r.Status = "ready"
			r.TaskID = ""
			r.Update.ResolvedBy = "verified"
			r.Update.ResultVersionID = r.Update.Version.UploadedVersionID
			r.Update.ResultDeploymentID = "new-deployment"
		}, false},
		{"known upload not rejection", func(r *Record) { upload(r); r.Status = "ready"; r.TaskID = ""; r.Update.ResolvedBy = "rejected" }, false},
		{"explicit acknowledgement", func(r *Record) { upload(r); r.Status = "ready"; r.TaskID = ""; r.Update.ResolvedBy = "acknowledged" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := json.Marshal(record)
			var candidate Record
			if err := json.Unmarshal(data, &candidate); err != nil {
				t.Fatal(err)
			}
			tc.edit(&candidate)
			data, _ = json.Marshal(candidate)
			_, err := ParseRecord(RecordPath(candidate.ProfileID, candidate.Provider, candidate.Name), data)
			if (err == nil) != tc.valid {
				t.Fatal("invalid phase evidence accepted or valid phase rejected", err)
			}
		})
	}
}

func TestWorkerStreamingTailRecordGuardPreventsPersistence(t *testing.T) {
	m, credential, record := versionUpdateRecordFixture(t)
	path := RecordPath(record.ProfileID, record.Provider, record.Name)
	before, err := m.Store.Read(path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	record.Schema = 27
	guard := errors.New("fixture streaming tail schema guard")
	calls := 0
	m.BeforeWorkerStreamingTail = func() error { calls++; return guard }
	if err := m.saveWorkerOutcome(record, credential); !errors.Is(err, guard) || calls != 1 {
		t.Fatal("streaming tail schema guard was bypassed", err, calls)
	}
	after, err := m.Store.Read(path, 64<<10)
	if err != nil || string(after) != string(before) {
		t.Fatal("failed guard changed the persisted record", err)
	}
	m.BeforeWorkerStreamingTail = func() error { return nil }
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		t.Fatal("guarded Worker27 record was rejected", err)
	}
	data, err := m.Store.Read(path, 64<<10)
	parsed, parseErr := ParseRecord(path, data)
	if err != nil || parseErr != nil || parsed.Schema != 27 {
		t.Fatal("new protected format was lost", err, parseErr)
	}
}

func TestWorkerVersionUpdateHookBlocksBeforeIntentWrite(t *testing.T) {
	m, credential, record := versionUpdateRecordFixture(t)
	before, err := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	blocked := errors.New("fixture version update blocked")
	m.BeforeVersionUpdate = func() error { return blocked }
	if err := m.saveWorkerOutcome(record, credential); !errors.Is(err, blocked) {
		t.Fatal("protection hook bypassed", err)
	}
	after, err := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if err != nil || string(before) != string(after) || record.Revision != 1 {
		t.Fatal("failed hook wrote the intent", err)
	}
}

func TestWorkerObservabilityRecordGuardPreventsPersistence(t *testing.T) {
	m, credential, record := versionUpdateRecordFixture(t)
	path := RecordPath(record.ProfileID, record.Provider, record.Name)
	before, err := m.Store.Read(path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	record.Schema = 28
	guard := errors.New("fixture observability schema guard")
	calls := 0
	m.BeforeWorkerObservability = func() error { calls++; return guard }
	if err := m.saveWorkerOutcome(record, credential); !errors.Is(err, guard) || calls != 1 || record.Revision != 1 {
		t.Fatal("observability schema guard was bypassed", err, calls)
	}
	after, err := m.Store.Read(path, 64<<10)
	if err != nil || string(after) != string(before) {
		t.Fatal("failed guard changed persisted state", err)
	}
	m.BeforeWorkerObservability = func() error { return nil }
	if err := m.saveWorkerOutcome(record, credential); err != nil {
		t.Fatal("protected Worker28 record was rejected", err)
	}
	data, err := m.Store.Read(path, 64<<10)
	parsed, parseErr := ParseRecord(path, data)
	if err != nil || parseErr != nil || parsed.Schema != 28 {
		t.Fatal("protected extension format was lost", err, parseErr)
	}
}

func TestWorkerVersionUpdateWithoutKnownReceiptCannotRecover(t *testing.T) {
	m, credential, record := versionUpdateRecordFixture(t)
	record.Status = "unknown"
	if _, err := m.verifyWorkerUpdate(context.Background(), record, credential); !errors.Is(err, ErrWorkerPending) || record.Status != "unknown" || record.Revision != 1 {
		t.Fatal("unknown upload inferred success", err)
	}
	input := WorkerUpdateRequest{BaseVersionID: record.Update.Before.VersionID, SourceMaps: &[]cloudflareapi.WorkerModule{}}
	if ValidateWorkerUpdateRequest(input) != nil {
		t.Fatal("explicit mapping-only update rejected")
	}
	input.BaseVersionID = ""
	if ValidateWorkerUpdateRequest(input) == nil {
		t.Fatal("old upload accepted version source maps")
	}
	input.BaseVersionID = "latest"
	if ValidateWorkerUpdateRequest(input) == nil {
		t.Fatal("alias accepted as pinned baseline")
	}
}
