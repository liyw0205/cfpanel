package panelupdate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
)

func TestPanelUpdatePreservesFixedVersionIntentAndSettingsPhase(t *testing.T) {
	for _, schema := range []int{26, 27, 28} {
		t.Run(fmt.Sprint(schema), func(t *testing.T) {
			s, plan, _ := dataPlanFixture(t)
			plan.ID = strings.Repeat("e", 24)
			now := time.Now().UTC()
			hash := strings.Repeat("1", 64)
			baseID, uploadedID := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
			record := apps.Record{
				Schema: schema, ProfileID: "legacy", AccountID: strings.Repeat("a", 32), Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "unknown", TaskID: strings.Repeat("2", 24), Revision: 3, Fingerprint: hash, CreatedAt: now, UpdatedAt: now,
				Update: &apps.WorkerUpdateState{
					Before:     apps.WorkerVersionSnapshot{VersionID: baseID, DeploymentID: "base-deployment", SourceSHA256: hash, SettingsSHA256: hash, BundleSHA256: hash},
					ModuleName: "main.mjs", SourceSHA256: hash, SettingsSHA256: hash, BundleSHA256: hash, UploadAccepted: true, StartedAt: now,
					Version: &apps.WorkerVersionUpdateState{BaseNumber: 3, BeforeArtifactSHA256: hash, ArtifactSHA256: hash, RuntimeSettingsSHA256: hash, BeforeScriptSettingsSHA256: hash, ScriptSettingsSHA256: hash, UploadedVersionID: uploadedID, UploadedNumber: 4, UploadedAt: now, ScriptSettingsRequired: true, ScriptSettingsSubmitted: true},
				},
			}
			path := apps.RecordPath("legacy", "workers", "fixture")
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apps.ParseRecord(path, data); err != nil {
				t.Fatal("invalid fixed-version fixture", err)
			}
			cfg := []byte(`{"schemaVersion":49}`)
			if schema == 27 {
				cfg = []byte(`{"schemaVersion":50}`)
			}
			if schema == 28 {
				cfg = []byte(`{"schemaVersion":51}`)
			}
			if err := s.Write(path, data); err != nil {
				t.Fatal(err)
			}
			if err := s.Write("config.json", cfg); err != nil {
				t.Fatal(err)
			}
			plan.Critical, err = persistentIdentity(s)
			if err != nil || plan.Critical[path] == "" {
				t.Fatal("fixed version intent not protected", err)
			}
			plan.DataBackup, err = captureData(s, plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Write(path, []byte(`{"schema":1}`)); err != nil {
				t.Fatal(err)
			}
			if err := s.Write("config.json", []byte(`{"schemaVersion":48}`)); err != nil {
				t.Fatal(err)
			}
			if err := criticalMatches(plan.Critical, s); err == nil {
				t.Fatal("lost upload evidence not detected")
			}
			if err := restoreData(s, plan); err != nil {
				t.Fatal(err)
			}
			for file, want := range map[string][]byte{path: data, "config.json": cfg} {
				got, err := s.Read(file, 64<<10)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatal("panel rollback changed the phase or protection", file, err)
				}
			}
		})
	}
}
