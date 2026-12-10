package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func preparedRestoreFixture(t *testing.T) (*Manager, Credential, *Record, workerConfigurationRestoreDocument) {
	t.Helper()
	m, credential, record, baseline := configurationHistoryFixture(t, true)
	target := baseline
	target.Crons.Items = []cloudflareapi.WorkerCron{}
	target.Crons.Fingerprint = cloudflareapi.WorkerCronsFingerprint(record.AccountID, record.Name, []string{})
	if _, err := m.saveWorkerConfigurationSnapshot(record, credential, target, strings.Repeat("1", 24)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.saveWorkerConfigurationSnapshot(record, credential, baseline, strings.Repeat("3", 24)); err != nil {
		t.Fatal(err)
	}
	detail, err := m.ReadWorkerHistory(record.ProfileID, record.Name, strings.Repeat("1", 24))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepareWorkerConfigurationRestore(detail, baseline, record.Revision, cloudflareapi.WorkerSnapshotReferences{})
	if err != nil || len(plan.Steps) != 1 {
		t.Fatal("restore fixture", err, plan)
	}
	document := workerConfigurationRestoreDocument{Schema: 1, ID: strings.Repeat("2", 24), ProfileID: record.ProfileID, AccountID: record.AccountID, Name: record.Name, SnapshotID: detail.ID, BaselineSnapshotID: strings.Repeat("3", 24), WorkerTag: baseline.Worker.Tag, InitialRevision: record.Revision, InitialFingerprint: workerConfigurationStateDigest(baseline), Steps: plan.Steps}
	return m, credential, record, document
}

func TestPreparedWorkerConfigurationRestorePersistenceAndDependencies(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	hooks := 0
	m.BeforeWorkerConfigurationRestore = func() error { hooks++; return nil }
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil || hooks != 1 || record.Schema != 29 || record.Revision != 2 || !WorkerConfigurationRestorePending(record) {
		t.Fatal("prepare did not persist protected cursor", err, hooks, record)
	}
	loaded, err := New(m.Store, m.Accounts).record(record.ProfileID, record.Name)
	if err != nil || !reflect.DeepEqual(record, loaded) {
		t.Fatal("restart lost restore cursor", err)
	}
	files, err := WorkerConfigurationRestoreFiles(m.Store, *loaded)
	if err != nil || len(files) != 4 || files[workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)] != maxWorkerConfigurationRestorePlanSize {
		t.Fatal("restore dependencies incomplete", err, files)
	}
	before, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	next := *record
	next.ConfigurationRestore = nil
	if err := m.saveWorkerOutcome(&next, credential); !errors.Is(err, ErrWorkerConfigurationRestorePending) {
		t.Fatal("ordinary save discarded recovery cursor", err)
	}
	after, _ := m.Store.Read(RecordPath(record.ProfileID, record.Provider, record.Name), 64<<10)
	if string(before) != string(after) {
		t.Fatal("failed cursor removal changed record")
	}
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err == nil {
		t.Fatal("pending restore replaced")
	}
}

func TestPreparedWorkerConfigurationRestoreRejectsUnsafePersistence(t *testing.T) {
	for _, mode := range []string{"hook", "revision", "identity", "missing-target", "missing-baseline", "wrong-baseline", "existing-plan", "token"} {
		t.Run(mode, func(t *testing.T) {
			m, credential, record, document := preparedRestoreFixture(t)
			name := workerConfigurationRestorePlanPath(record.ProfileID, record.Name, document.ID)
			path := RecordPath(record.ProfileID, record.Provider, record.Name)
			before, _ := m.Store.Read(path, 64<<10)
			switch mode {
			case "hook":
				m.BeforeWorkerConfigurationRestore = func() error { return ErrRecord }
			case "revision":
				document.InitialRevision++
			case "identity":
				document.AccountID = strings.Repeat("d", 32)
			case "missing-target", "missing-baseline":
				id := document.SnapshotID
				if mode == "missing-baseline" {
					id = document.BaselineSnapshotID
				}
				if err := m.Store.Remove(workerHistoryRoot(record.AccountID, record.Name) + "/" + id + ".json"); err != nil {
					t.Fatal(err)
				}
			case "wrong-baseline":
				document.InitialFingerprint = strings.Repeat("0", 64)
			case "existing-plan":
				if err := m.Store.Write(name, []byte("existing immutable plan")); err != nil {
					t.Fatal(err)
				}
			case "token":
				credential.Token = "different-fixture-token"
			}
			if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err == nil {
				t.Fatal("unsafe recovery plan persisted")
			}
			after, _ := m.Store.Read(path, 64<<10)
			if string(before) != string(after) || record.Revision != 1 || record.ConfigurationRestore != nil {
				t.Fatal("rejected preparation changed record")
			}
			if mode != "existing-plan" {
				if _, err := m.Store.Stat(name); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("rejected preparation wrote plan", err)
				}
			}
		})
	}
}

type restoreRejectTransport struct{ calls int }

func (r *restoreRejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls++
	return nil, errors.New("unexpected remote request")
}

func TestWorkerConfigurationRestoreBlocksConflictingEntrypoints(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	transport := &restoreRejectTransport{}
	m.Client.HTTP = &http.Client{Transport: transport}
	ctx := context.Background()
	checks := []struct {
		name string
		run  func() error
	}{
		{"create", func() error {
			_, err := m.CreateWorker(ctx, record.ProfileID, record.Name, "export default {fetch(){return new Response('fixture')}}", "2026-12-01", nil, nil, strings.Repeat("f", 24), nil)
			return err
		}},
		{"forget", func() error { return m.ForgetWorker(ctx, record.ProfileID, record.Name, record.Revision) }},
		{"adopt", func() error {
			_, err := m.AdoptWorker(ctx, record.ProfileID, record.Name, record.Fingerprint)
			return err
		}},
		{"editor", func() error { _, err := m.ReadWorkerEditor(ctx, record.ProfileID, record.Name); return err }},
		{"fixed-editor", func() error { _, err := m.ReadWorkerVersionEditor(ctx, record.ProfileID, record.Name); return err }},
		{"update", func() error {
			_, err := m.UpdateWorker(ctx, record.ProfileID, record.Name, WorkerUpdateRequest{ConfirmName: record.Name, Revision: record.Revision, Fingerprint: record.Fingerprint, WorkerUpdateInput: cloudflareapi.WorkerUpdateInput{Bindings: []cloudflareapi.WorkerBindingChange{{Name: "OLD", Action: "delete"}}}}, nil)
			return err
		}},
		{"domain", func() error {
			_, err := m.ChangeWorkerDomain(ctx, record.ProfileID, record.Name, "attach", WorkerDomainRequest{ConfirmName: record.Name}, nil)
			return err
		}},
		{"delete", func() error {
			_, err := m.DeleteWorker(ctx, record.ProfileID, record.Name, WorkerDeleteRequest{ConfirmName: record.Name, Revision: record.Revision, Fingerprint: record.Fingerprint}, nil)
			return err
		}},
		{"rollback", func() error {
			_, err := m.RollbackWorker(ctx, record.ProfileID, record.Name, WorkerRollbackRequest{ConfirmName: record.Name, Revision: record.Revision, Fingerprint: record.Fingerprint, TargetVersionID: "11111111-1111-4111-8111-111111111111"}, nil)
			return err
		}},
		{"preview", func() error {
			_, err := m.PreviewWorkerConfiguration(ctx, record.ProfileID, record.Name, document.SnapshotID)
			return err
		}},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.run(); !errors.Is(err, ErrWorkerConfigurationRestorePending) {
				t.Fatal("pending restore bypassed", err)
			}
		})
	}
	taskManager, err := tasks.Open(m.Store)
	if err != nil {
		t.Fatal(err)
	}
	defer taskManager.Close()
	done := make(chan error, 1)
	_, err = taskManager.Start("worker.restore.test", record.Name, "", nil, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		flag := false
		_, access := m.ChangeWorkerAccess(ctx, record.ProfileID, record.Name, "workers-dev", "configure", WorkerAccessRequest{ConfirmName: record.Name, Revision: record.Revision, Fingerprint: record.Fingerprint, Enabled: &flag, Previews: &flag}, run)
		_, crons := m.ChangeWorkerCrons(ctx, record.ProfileID, record.Name, WorkerCronsRequest{ConfirmName: record.Name, Revision: record.Revision, Fingerprint: record.Fingerprint, Crons: []string{}}, run)
		_, snapshot := m.SaveWorkerConfiguration(ctx, record.ProfileID, record.Name, WorkerConfigurationRequest{ConfirmName: record.Name, Revision: record.Revision}, run)
		for _, err := range []error{access, crons, snapshot} {
			if !errors.Is(err, ErrWorkerConfigurationRestorePending) {
				done <- fmt.Errorf("pending task entry bypassed: %v", err)
				return nil, nil
			}
		}
		done <- nil
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if transport.calls != 0 {
		t.Fatal("conflicting operation made remote requests", transport.calls)
	}
}

func TestWorkerConfigurationRestoreHistoryPinsDependenciesWithinLimit(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	_, _, _, snapshot := configurationHistoryFixture(t, true)
	for i := 10; i < 10+WorkerHistoryLimit+2; i++ {
		if _, err := m.saveWorkerConfigurationSnapshot(record, credential, snapshot, fmt.Sprintf("%024x", i)); err != nil {
			t.Fatal(err)
		}
	}
	index, err := readWorkerHistoryIndex(m.Store, workerHistoryRoot(record.AccountID, record.Name))
	if err != nil || len(index.Items) != WorkerHistoryLimit {
		t.Fatal("history limit changed", err, len(index.Items))
	}
	if _, err := WorkerConfigurationRestoreFiles(m.Store, *record); err != nil {
		t.Fatal("retention removed restore dependency", err)
	}
}

func TestWorkerConfigurationRestoreRecordSchemaAndProviderGuards(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"schema", "future", "cursor", "pages", "other-task", "concurrent-domain"} {
		t.Run(mode, func(t *testing.T) {
			raw, _ := json.Marshal(record)
			var candidate Record
			if err := json.Unmarshal(raw, &candidate); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "schema":
				candidate.Schema = 28
			case "future":
				candidate.Schema = 30
			case "cursor":
				candidate.ConfigurationRestore.Cursor = candidate.ConfigurationRestore.StepCount
			case "pages":
				candidate.Provider, candidate.Schema = "pages", 20
			case "other-task":
				candidate.Status, candidate.TaskID = "deploying", strings.Repeat("9", 24)
			case "concurrent-domain":
				candidate.DomainIntent = &WorkerDomainIntent{}
			}
			raw, _ = json.Marshal(candidate)
			if _, err := ParseRecord(RecordPath(candidate.ProfileID, candidate.Provider, candidate.Name), raw); err == nil {
				t.Fatal("invalid recovery record accepted")
			}
		})
	}
}

func TestWorkerConfigurationRestoreRecordWriteGuard(t *testing.T) {
	m, credential, record := versionUpdateRecordFixture(t)
	path := RecordPath(record.ProfileID, record.Provider, record.Name)
	before, err := m.Store.Read(path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	record.Schema = 29
	guard := errors.New("fixture configuration restore schema guard")
	calls := 0
	m.BeforeWorkerConfigurationRestore = func() error { calls++; return guard }
	if err := m.saveWorkerOutcome(record, credential); !errors.Is(err, guard) || calls != 1 || record.Revision != 1 {
		t.Fatal("Worker29 write guard bypassed", err, calls)
	}
	after, err := m.Store.Read(path, 64<<10)
	if err != nil || string(after) != string(before) {
		t.Fatal("failed write guard changed record", err)
	}
}

func TestWorkerRefreshPreservesUnknownConfigurationRestoreCursor(t *testing.T) {
	m, credential, record, document := preparedRestoreFixture(t)
	if err := m.savePreparedWorkerConfigurationRestore(record, credential, document); err != nil {
		t.Fatal(err)
	}
	state := *record.ConfigurationRestore
	if err := state.beginStep(document); err != nil {
		t.Fatal(err)
	}
	record.ConfigurationRestore = &state
	path := RecordPath(record.ProfileID, record.Provider, record.Name)
	if err := m.Store.WriteJSON(path, record); err != nil {
		t.Fatal(err)
	}
	before, err := m.Store.Read(path, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("refresh attempted cloud write")
			w.WriteHeader(400)
			return
		}
		var result any = []any{map[string]any{"id": record.Name, "tag": document.WorkerTag, "etag": "refreshed-fixture", "has_modules": true}}
		if strings.HasSuffix(r.URL.Path, "/settings") {
			result = map[string]any{"bindings": []any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	m.Client.BaseURL = upstream.URL
	snapshot, err := m.RefreshWorker(context.Background(), record.ProfileID, record.Name)
	if err != nil || snapshot.Record == nil || !reflect.DeepEqual(snapshot.Record.ConfigurationRestore, &state) {
		t.Fatal("refresh lost unknown restoration", err)
	}
	after, err := m.Store.Read(path, 64<<10)
	if err != nil || string(after) != string(before) {
		t.Fatal("read-only refresh changed durable restoration", err)
	}
}
