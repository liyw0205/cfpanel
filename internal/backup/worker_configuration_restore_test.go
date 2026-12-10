package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestConfigurationArchiveDoesNotExportDanglingRestoreReferences(t *testing.T) {
	for _, status := range []string{"prepared", "unknown", "verified", "acknowledged"} {
		t.Run(status, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			now := time.Now().UTC()
			state := &apps.WorkerConfigurationRestoreState{PlanID: strings.Repeat("1", 24), PlanSHA256: strings.Repeat("a", 64), SnapshotID: strings.Repeat("2", 24), BaselineSnapshotID: strings.Repeat("3", 24), WorkerTag: strings.Repeat("b", 32), Status: status, StepCount: 1, TaskID: strings.Repeat("1", 24), StartedAt: now}
			if status == "verified" {
				state.Cursor = 1
			}
			if status == "verified" || status == "acknowledged" {
				state.CheckedAt = now
			}
			record := apps.Record{Schema: 29, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 2, Fingerprint: strings.Repeat("c", 64), CreatedAt: now, UpdatedAt: now, ConfigurationRestore: state}
			path := apps.RecordPath(record.ProfileID, record.Provider, record.Name)
			raw, _ := json.Marshal(record)
			original := map[string][]byte{"config.json": []byte(`{"schemaVersion":53}`), path: raw}
			for name, data := range original {
				if err := s.Write(name, data); err != nil {
					t.Fatal(err)
				}
			}
			files, collectErr := Collect(s)
			packed, packErr := Pack(original, "fixture")
			if status == "prepared" || status == "unknown" {
				if !errors.Is(collectErr, apps.ErrWorkerConfigurationRestorePending) || !errors.Is(packErr, apps.ErrWorkerConfigurationRestorePending) {
					t.Fatal("unresolved cursor exported without dependencies", collectErr, packErr)
				}
			} else {
				if collectErr != nil || packErr != nil {
					t.Fatal(collectErr, packErr)
				}
				parsed, _, err := Parse(packed)
				if err != nil || !bytes.Equal(files[path], parsed[path]) {
					t.Fatal("export paths inconsistent", err)
				}
				var exported apps.Record
				if json.Unmarshal(parsed[path], &exported) != nil || exported.ConfigurationRestore != nil || exported.Revision != record.Revision || exported.Schema != 29 {
					t.Fatal("archive contains dangling history reference")
				}
			}
			live, err := s.Read(path, MaxFileSize)
			if err != nil || !bytes.Equal(live, raw) || !bytes.Equal(original[path], raw) {
				t.Fatal("archive changed live cursor or input map", err)
			}
		})
	}
}
