package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/config"
)

func TestWorkerConfigurationRestoreFormatHookAndBackupValidation(t *testing.T) {
	a, _, _, _ := testServer(t)
	if err := a.Apps.BeforeWorkerConfigurationRestore(); err != nil {
		t.Fatal(err)
	}
	stored, err := config.Load(a.Store)
	if err != nil || stored.SchemaVersion != 53 || a.Config().SchemaVersion != 53 {
		t.Fatal("restore write guard not durable", err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("a", 32)
	files["cloudflare/accounts/registry.json"] = []byte(`{"schema":1,"legacyAccountId":"` + account + `","profiles":[]}`)
	now := time.Now().UTC()
	record := apps.Record{Schema: 29, ProfileID: "legacy", AccountID: account, Provider: "workers", Name: "fixture", Ownership: "adopted", Status: "ready", Revision: 2, Fingerprint: strings.Repeat("b", 64), CreatedAt: now, UpdatedAt: now}
	path := apps.RecordPath(record.ProfileID, record.Provider, record.Name)
	files[path], _ = json.Marshal(record)
	for _, schema := range []int{52, 53} {
		cfg := a.Config()
		cfg.SchemaVersion = schema
		files["config.json"], _ = json.Marshal(cfg)
		archive, err := backup.Pack(files, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.ValidateBackup(archive)
		if (err == nil) != (schema == 53) {
			t.Fatal("Worker29 backup schema protection incorrect", schema, err)
		}
	}
	compatibleArchive, err := backup.Pack(files, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	record.ConfigurationRestore = &apps.WorkerConfigurationRestoreState{PlanID: strings.Repeat("1", 24), PlanSHA256: strings.Repeat("c", 64), SnapshotID: strings.Repeat("2", 24), BaselineSnapshotID: strings.Repeat("3", 24), WorkerTag: account, Status: "unknown", StepCount: 1, TaskID: strings.Repeat("1", 24), StartedAt: now}
	if err := a.Store.WriteJSON(path, record); err != nil {
		t.Fatal(err)
	}
	before, err := a.Store.Read("config.json", backup.MaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(context.Background(), compatibleArchive); !errors.Is(err, apps.ErrWorkerConfigurationRestorePending) {
		t.Fatal("configuration restore discarded active Worker recovery", err)
	}
	after, err := a.Store.Read("config.json", backup.MaxFileSize)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected restore changed live configuration", err)
	}
	record.ConfigurationRestore.Status, record.ConfigurationRestore.StepCount, record.ConfigurationRestore.CheckedAt = "verified", 0, now
	files[path], _ = json.Marshal(record)
	manifest := backup.Manifest{Schema: 3, Version: "fixture", CreatedAt: now, Files: map[string]string{}}
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for name, data := range files {
		manifest.Files[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		dst, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dst.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	dst, err := writer.Create("backup.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(dst).Encode(manifest); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(out.Bytes()); err == nil {
		t.Fatal("uploaded archive accepted dangling restore reference")
	}
}

func TestWorkerConfigurationRestorePendingHTTPError(t *testing.T) {
	response := httptest.NewRecorder()
	errorResponse(response, apps.ErrWorkerConfigurationRestorePending)
	if response.Code != 409 || !strings.Contains(response.Body.String(), "worker_configuration_restore_pending") {
		t.Fatal("pending restore error not mapped", response.Code, response.Body)
	}
}
