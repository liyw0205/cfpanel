package panelupdate

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
)

func TestUpdateProtectsSchema4WorkerHistoryWithoutCopyingPayload(t *testing.T) {
	s, plan, _ := dataPlanFixture(t)
	plan.ID = strings.Repeat("f", 24)
	account, name, id := strings.Repeat("a", 32), "fixture", strings.Repeat("b", 24)
	root := fmt.Sprintf("worker-history/%x", sha256.Sum256([]byte(account+":"+name)))
	manifestPath, payloadPath := root+"/index.json", root+"/"+id+".json"
	payload := []byte("immutable version modules, source maps and private baselines")
	entry := apps.WorkerHistoryEntry{Purpose: "version", ID: id, AccountID: account, Name: name, CreatedAt: time.Now().UTC(), VersionID: "11111111-1111-4111-8111-111111111111", DeploymentID: "33333333-3333-4333-8333-333333333333", Fingerprint: strings.Repeat("1", 64), BundleSHA256: strings.Repeat("2", 64), SettingsSHA256: strings.Repeat("3", 64), ModuleCount: 1, VersionNumber: 3, SourceMapCount: 1, ArtifactSHA256: strings.Repeat("4", 64), CombinedSettingsSHA256: strings.Repeat("5", 64), Size: len(payload), SHA256: fmt.Sprintf("%x", sha256.Sum256(payload))}
	manifest, err := json.Marshal(map[string]any{"schema": 4, "items": []apps.WorkerHistoryEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(manifestPath, manifest); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(payloadPath, payload); err != nil {
		t.Fatal(err)
	}
	plan.Critical, err = persistentIdentity(s)
	if err != nil || plan.Critical[manifestPath] == "" || plan.Critical[payloadPath] != "" {
		t.Fatal("schema4 manifest not protected", err)
	}
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range plan.DataBackup.Files {
		if file.Path == payloadPath {
			t.Fatal("immutable payload copied into panel update backup")
		}
	}
	if err := s.Write(manifestPath, []byte(`{"schema":4,"items":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := criticalMatches(plan.Critical, s); err == nil {
		t.Fatal("schema4 manifest change not detected")
	}
	if err := restoreData(s, plan); err != nil {
		t.Fatal(err)
	}
	for name, expected := range map[string][]byte{manifestPath: manifest, payloadPath: payload} {
		data, err := s.Read(name, 64<<10)
		if err != nil || !bytes.Equal(data, expected) {
			t.Fatal("panel rollback modified independent snapshot", name, err)
		}
	}
}

func TestUpdateProtectsSchema5WorkerConfigurationHistory(t *testing.T) {
	s, plan, _ := dataPlanFixture(t)
	plan.ID = strings.Repeat("f", 24)
	account, name, id := strings.Repeat("a", 32), "fixture", strings.Repeat("b", 24)
	root := fmt.Sprintf("worker-history/%x", sha256.Sum256([]byte(account+":"+name)))
	manifestPath, payloadPath := root+"/index.json", root+"/"+id+".json"
	payload := []byte("immutable classic code, settings, routing and Cron projections")
	entry := apps.WorkerHistoryEntry{Purpose: "configuration", ID: id, AccountID: account, Name: name, CreatedAt: time.Now().UTC(), Fingerprint: strings.Repeat("1", 64), BundleSHA256: strings.Repeat("2", 64), SettingsSHA256: strings.Repeat("3", 64), ModuleCount: 1, DomainCount: 1, RouteCount: 1, CronCount: 1, Size: len(payload), SHA256: fmt.Sprintf("%x", sha256.Sum256(payload))}
	manifest, err := json.Marshal(map[string]any{"schema": 5, "items": []apps.WorkerHistoryEntry{entry}})
	if err != nil {
		t.Fatal(err)
	}
	configuration := []byte(`{"schemaVersion":52}`)
	for name, data := range map[string][]byte{manifestPath: manifest, payloadPath: payload, "config.json": configuration} {
		if err := s.Write(name, data); err != nil {
			t.Fatal(err)
		}
	}
	plan.Critical, err = persistentIdentity(s)
	if err != nil || plan.Critical[manifestPath] == "" || plan.Critical[payloadPath] != "" {
		t.Fatal("schema5 index not protected", err)
	}
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range plan.DataBackup.Files {
		if file.Path == payloadPath {
			t.Fatal("large snapshot copied into update backup")
		}
	}
	if err := s.Write(manifestPath, []byte(`{"schema":5,"items":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Write("config.json", []byte(`{"schemaVersion":51}`)); err != nil {
		t.Fatal(err)
	}
	if err := criticalMatches(plan.Critical, s); err == nil {
		t.Fatal("configuration/index drift not detected")
	}
	if err := restoreData(s, plan); err != nil {
		t.Fatal(err)
	}
	for name, expected := range map[string][]byte{manifestPath: manifest, payloadPath: payload, "config.json": configuration} {
		data, err := s.Read(name, 64<<10)
		if err != nil || !bytes.Equal(data, expected) {
			t.Fatal("rollback damaged combined snapshot", name, err)
		}
	}
	if err := s.WriteJSON(manifestPath, map[string]any{"schema": 4, "items": []apps.WorkerHistoryEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if _, err := persistentIdentity(s); err == nil {
		t.Fatal("configuration history accepted in legacy index")
	}
}
