package apps

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestWorkerLiveExportsRecordGuardsAndLegacyCompatibility(t *testing.T) {
	hash := strings.Repeat("a", 64)
	now := time.Now().UTC()
	record := Record{Schema: 17, ProfileID: "legacy", AccountID: strings.Repeat("c", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "unknown", Revision: 1, Fingerprint: hash, CreatedAt: now, UpdatedAt: now,
		Update: &WorkerUpdateState{Before: WorkerVersionSnapshot{VersionID: "v1", DeploymentID: "d1", SourceSHA256: hash, SettingsSHA256: hash}, ModuleName: "index.js", SourceSHA256: hash, SettingsSHA256: hash, StartedAt: now,
			LiveExports: &WorkerLiveExportsState{Exports: map[string]cloudflareapi.WorkerLiveExport{"Room": {Type: "durable-object", Storage: "sqlite"}}, Namespaces: []cloudflareapi.WorkerLiveNamespace{{ClassName: "Room", NamespaceID: strings.Repeat("b", 32), Storage: "sqlite"}}}}}
	parse := func(record Record) error {
		data, _ := json.Marshal(record)
		_, err := ParseRecord(RecordPath("legacy", "workers", "fixture"), data)
		return err
	}
	if err := parse(record); err != nil {
		t.Fatal("valid pending preservation rejected", err)
	}
	for _, mutate := range []func(*Record){
		func(r *Record) { r.Schema = 16 },
		func(r *Record) { r.Update.LiveExports.Exports = nil },
		func(r *Record) {
			r.Update.LiveExports.Exports["Room"] = cloudflareapi.WorkerLiveExport{Type: "durable-object", State: "deleted"}
		},
		func(r *Record) { r.Update.LiveExports.Namespaces = nil },
		func(r *Record) { r.Update.LiveExports.Namespaces[0].Storage = "legacy-kv" },
		func(r *Record) { r.Update.LiveExports.Namespaces[0].NamespaceID = "invalid" },
		func(r *Record) { r.Update.UploadAccepted = true },
	} {
		data, _ := json.Marshal(record)
		var bad Record
		_ = json.Unmarshal(data, &bad)
		mutate(&bad)
		if err := parse(bad); err == nil {
			t.Fatal("invalid preservation intent accepted")
		}
	}
	for schema := 3; schema <= 16; schema++ {
		legacy := record
		update := *record.Update
		legacy.Schema, update.LiveExports, legacy.Update = schema, nil, &update
		if err := parse(legacy); err != nil {
			t.Fatal("legacy update rejected", schema, err)
		}
	}
	// A read-only recovery can prove unchanged readable state without inventing a receipt.
	record.Status, record.Update.ResolvedBy = "ready", "verified"
	record.Update.ResultVersionID, record.Update.ResultDeploymentID = "v2", "d2"
	if err := parse(record); err != nil {
		t.Fatal("read-only recovery rejected", err)
	}
	record.Update.NeedsAcceptance = true
	if err := parse(record); err == nil {
		t.Fatal("opaque Secret accepted without upload response")
	}
}

func TestWorkerClassUpdateRecordGuards(t *testing.T) {
	hash := strings.Repeat("a", 64)
	now := time.Now().UTC()
	path := RecordPath("legacy", "workers", "fixture")
	record := Record{Schema: 18, ProfileID: "legacy", AccountID: strings.Repeat("c", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "unknown", Revision: 1, Fingerprint: hash, CreatedAt: now, UpdatedAt: now,
		Update: &WorkerUpdateState{Before: WorkerVersionSnapshot{VersionID: "v1", DeploymentID: "d1", SourceSHA256: hash, SettingsSHA256: hash}, ModuleName: "index.js", SourceSHA256: hash, SettingsSHA256: hash, StartedAt: now,
			LiveExports: &WorkerLiveExportsState{Exports: map[string]cloudflareapi.WorkerLiveExport{"Room": {Type: "durable-object", Storage: "sqlite"}}, Namespaces: []cloudflareapi.WorkerLiveNamespace{}, AddedClasses: []cloudflareapi.WorkerDurableObjectClass{{Name: "ROOM", ClassName: "Room"}}}}}
	data, _ := json.Marshal(record)
	if _, err := ParseRecord(path, data); err != nil {
		t.Fatal("new class update with no old namespace rejected", err)
	}
	for _, mutate := range []func(*Record){
		func(r *Record) { r.Schema = 17 },
		func(r *Record) { r.Update.LiveExports.AddedClasses[0].ClassName = "Other" },
		func(r *Record) { r.Update.LiveExports.AddedClasses[0].Name = "$INVALID" },
		func(r *Record) {
			r.Update.LiveExports.Exports["Room"] = cloudflareapi.WorkerLiveExport{Type: "durable-object", Storage: "legacy-kv"}
		},
		func(r *Record) { r.Update.LiveExports.AddedClasses = nil },
		func(r *Record) { r.Update.UploadAccepted = true },
	} {
		var bad Record
		_ = json.Unmarshal(data, &bad)
		mutate(&bad)
		raw, _ := json.Marshal(bad)
		if _, err := ParseRecord(path, raw); err == nil {
			t.Fatal("invalid class-update intent accepted")
		}
	}
}
