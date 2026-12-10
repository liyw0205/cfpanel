package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func restoreDocumentFixture(t *testing.T) (*Manager, workerConfigurationRestoreDocument) {
	t.Helper()
	m, credential, record, snapshot := configurationHistoryFixture(t, true)
	entry, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, strings.Repeat("1", 24))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory("legacy", record.Name, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	detail.Configuration.Crons.Items = []cloudflareapi.WorkerCron{}
	detail.Configuration.Crons.Digest = workerHistoryCronsDigest(detail.AccountID, detail.Name, detail.Configuration.Crons)
	snapshot.Routing.Dev.Enabled = !snapshot.Routing.Dev.Enabled
	refreshRestoreRoutingFixture(record.AccountID, &snapshot)
	plan, err := prepareWorkerConfigurationRestore(detail, snapshot, record.Revision, cloudflareapi.WorkerSnapshotReferences{})
	if err != nil || len(plan.Steps) != 2 {
		t.Fatal("plan fixture", err, plan.Steps)
	}
	document := workerConfigurationRestoreDocument{Schema: 1, ID: strings.Repeat("2", 24), ProfileID: record.ProfileID, AccountID: record.AccountID, Name: record.Name, SnapshotID: entry.ID, BaselineSnapshotID: strings.Repeat("3", 24), WorkerTag: snapshot.Worker.Tag, InitialRevision: record.Revision, InitialFingerprint: workerConfigurationStateDigest(snapshot), Steps: plan.Steps}
	return m, document
}

func TestWorkerConfigurationRestoreStateDurableRoundTrip(t *testing.T) {
	m, document := restoreDocumentFixture(t)
	state, err := newWorkerConfigurationRestoreState(document, document.ID)
	if err != nil || state.Status != "prepared" || state.Cursor != 0 || state.StepCount != 2 || state.checkDocument(document) != nil {
		t.Fatal("invalid initial cursor", err, state)
	}
	path := workerConfigurationRestorePlanPath(document.ProfileID, document.Name, document.ID)
	if err := m.Store.WriteJSON(path, document); err != nil {
		t.Fatal(err)
	}
	raw, err := m.Store.Read(path, maxWorkerConfigurationRestorePlanSize)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseWorkerConfigurationRestoreDocument(path, raw)
	if err != nil || !reflect.DeepEqual(document, parsed) || parsed.Steps[0].Crons == nil || state.checkDocument(parsed) != nil {
		t.Fatal("durable plan lost exact empty Cron or digest", err)
	}
	if err := state.beginStep(parsed); err != nil || state.Status != "unknown" {
		t.Fatal("write intent not durable before submission", err)
	}
	if err := m.Store.WriteJSON("test-restore-cursor.json", state); err != nil {
		t.Fatal(err)
	}
	var restarted WorkerConfigurationRestoreState
	if err := m.Store.ReadJSON("test-restore-cursor.json", &restarted); err != nil || !reflect.DeepEqual(restarted, state) || restarted.checkDocument(parsed) != nil {
		t.Fatal("restart lost unresolved cursor", err)
	}
	unchanged := restarted
	if !errors.Is(restarted.beginStep(parsed), ErrWorkerConfigurationRestorePending) || !reflect.DeepEqual(restarted, unchanged) {
		t.Fatal("unknown stage resubmitted after restart")
	}
	if !errors.Is(restarted.verifyStep(parsed, parsed.Steps[0].BeforeDigest), ErrWorkerConfigurationRestorePending) || !reflect.DeepEqual(restarted, unchanged) {
		t.Fatal("old state treated as proof of successful restoration")
	}
	if err := restarted.verifyStep(parsed, parsed.Steps[0].TargetDigest); err != nil || restarted.Cursor != 1 || restarted.Status != "prepared" {
		t.Fatal("read-only target proof did not advance", err)
	}
	if err := restarted.beginStep(parsed); err != nil {
		t.Fatal(err)
	}
	if err := restarted.verifyStep(parsed, parsed.Steps[1].TargetDigest); err != nil || restarted.Cursor != 2 || restarted.Status != "verified" || !validWorkerConfigurationRestoreState(restarted) {
		t.Fatal("completed cursor invalid", err)
	}
	if !errors.Is(restarted.beginStep(parsed), ErrWorkerConfigurationRestorePending) {
		t.Fatal("completed restoration resubmitted")
	}
	if !errors.Is(restarted.verifyStep(parsed, "invalid"), ErrWorkerConfigurationRestorePending) {
		t.Fatal("completed cursor indexed out of range")
	}
	public, _ := json.Marshal(restarted)
	for _, private := range []string{"bindings", "secret", "source", "export default", "fixture-version-history-token", "fixture/image"} {
		if bytes.Contains(public, []byte(private)) || bytes.Contains(raw, []byte(private)) {
			t.Fatal("private input persisted into recovery intent", private)
		}
	}
}

func TestWorkerConfigurationRestoreStateStrictParsingAndTampering(t *testing.T) {
	_, original := restoreDocumentFixture(t)
	for _, mode := range []string{"schema", "wrong-path", "worker", "snapshot", "empty-crons", "invalid-cron", "injected-value", "extra-raw", "mixed-step", "duplicate", "order", "digest", "cursor", "status", "time", "state-snapshot", "state-tag", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			raw, _ := json.Marshal(original)
			var document workerConfigurationRestoreDocument
			if json.Unmarshal(raw, &document) != nil {
				t.Fatal("fixture clone")
			}
			state, err := newWorkerConfigurationRestoreState(document, document.ID)
			if err != nil {
				t.Fatal(err)
			}
			path := workerConfigurationRestorePlanPath(document.ProfileID, document.Name, document.ID)
			switch mode {
			case "schema":
				document.Schema++
			case "wrong-path":
				path = workerConfigurationRestorePlanPath("legacy", "other", document.ID)
			case "worker":
				document.Name = "other"
			case "snapshot":
				document.SnapshotID = document.BaselineSnapshotID
			case "empty-crons":
				document.Steps[0].Crons = nil
			case "invalid-cron":
				document.Steps[0].Crons = []string{"invalid"}
			case "mixed-step":
				document.Steps[0].Pattern = "example.com/*"
			case "duplicate":
				document.Steps = append(document.Steps, document.Steps[0])
			case "order":
				document.Steps = append([]workerConfigurationRestoreStep{{Scope: "routes", Action: "delete", ResourceID: strings.Repeat("a", 32), ZoneID: strings.Repeat("b", 32), ZoneName: "example.com", Pattern: "example.com/*", BeforeDigest: strings.Repeat("1", 64), TargetDigest: strings.Repeat("2", 64)}}, document.Steps...)
			case "digest":
				state.PlanSHA256 = strings.Repeat("0", 64)
			case "cursor":
				state.Cursor = 3
			case "status":
				state.Status = "verified"
			case "time":
				state.CheckedAt = state.StartedAt.Add(-time.Second)
			case "state-snapshot":
				state.SnapshotID = strings.Repeat("4", 24)
			case "state-tag":
				state.WorkerTag = strings.Repeat("4", 32)
			case "unknown":
				state.Status = "unknown"
				if err := state.beginStep(document); !errors.Is(err, ErrWorkerConfigurationRestorePending) {
					t.Fatal("unknown resubmitted", err)
				}
				return
			}
			raw, _ = json.Marshal(document)
			if mode == "injected-value" {
				raw = bytes.Replace(raw, []byte(`"scope":"crons"`), []byte(`"source":"private","scope":"crons"`), 1)
			}
			if mode == "extra-raw" {
				raw = append(raw, []byte(" {}")...)
			}
			parsed, parseErr := parseWorkerConfigurationRestoreDocument(path, raw)
			if parseErr == nil && state.checkDocument(parsed) == nil {
				t.Fatal("tampered plan or invalid cursor accepted", mode)
			}
		})
	}
}

func TestWorkerConfigurationRestoreEmptyPlan(t *testing.T) {
	_, document := restoreDocumentFixture(t)
	document.Steps = []workerConfigurationRestoreStep{}
	state, err := newWorkerConfigurationRestoreState(document, document.ID)
	if err != nil || state.Status != "verified" || state.Cursor != 0 || state.checkDocument(document) != nil {
		t.Fatal("unchanged configuration fabricated a cloud write", err)
	}
}
