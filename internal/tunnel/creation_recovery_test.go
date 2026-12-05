package tunnel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

const createRecoveryTaskID = "abcdef0123456789abcdef01"

func interruptedCreate(t *testing.T, f *fixture, phase string, input Input, remote, credentials bool, remoteID string) string {
	t.Helper()
	f.tasks.Close()
	if err := f.store.WriteJSON("tasks/"+createRecoveryTaskID+".json", tasks.Task{
		ID: createRecoveryTaskID, Kind: "tunnel.create", TargetID: "tunnel:create:" + strings.ToLower(input.Name),
		State: "running", StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	manager, err := tasks.Open(f.store)
	if err != nil {
		t.Fatal(err)
	}
	f.tasks = manager
	t.Cleanup(manager.Close)
	f.created = remote
	stage := f.manager.createStage(createRecoveryTaskID)
	if _, err := f.store.Mkdir(stage); err != nil {
		t.Fatal(err)
	}
	intent := createIntent{Schema: 1, DataDir: f.store.Dir, TaskID: createRecoveryTaskID, Input: input,
		Phase: phase, RemoteID: remoteID, StartedAt: time.Now().UTC()}
	if err := f.manager.writeCreateIntent(stage, intent); err != nil {
		t.Fatal(err)
	}
	if credentials {
		credentialPath := filepath.Join(stage, ".cloudflared", "credentials.json")
		if err := f.store.Write(credentialPath, credentialFixture()); err != nil {
			t.Fatal(err)
		}
	}
	return stage
}

func TestCreateRecoveryDoesNotReplayRemoteCreate(t *testing.T) {
	for _, tc := range []struct {
		name        string
		phase       string
		remote      bool
		credentials bool
		wantState   string
		wantStage   bool
	}{
		{name: "before-call", phase: "prepared", wantState: "failed"},
		{name: "uncertain-no-list-match", phase: "creating_remote", wantState: "partial", wantStage: true},
		{name: "remote-without-credentials", phase: "remote_created", remote: true, wantState: "partial", wantStage: true},
		{name: "remote-with-staged-credentials", phase: "creating_remote", remote: true, credentials: true, wantState: "succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			stage := interruptedCreate(t, f, tc.phase, defaultInput(), tc.remote, tc.credentials, "")
			skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks)
			if err != nil || skipAutoStart {
				t.Fatalf("recover: skipAutoStart=%v err=%v", skipAutoStart, err)
			}
			task, err := f.tasks.Get(createRecoveryTaskID)
			if err != nil || task.State != tc.wantState {
				t.Fatalf("task state: %+v %v", task, err)
			}
			if f.creates != 0 {
				t.Fatal("startup recovery replayed remote create")
			}
			_, err = os.Stat(f.store.Path(stage))
			if tc.wantStage && err != nil || !tc.wantStage && !os.IsNotExist(err) {
				t.Fatalf("staging presence mismatch: %v", err)
			}
			if tc.wantState == "succeeded" {
				item, err := f.manager.Get(testID)
				if err != nil || item.ConfigState != "valid" || !item.CredentialsPresent || item.RuntimeState != "stopped" {
					t.Fatalf("local config not recovered: %+v %v", item, err)
				}
			}
		})
	}
}

func TestCreateFailurePersistsObservedRemoteUUID(t *testing.T) {
	f := newFixture(t)
	f.listFail = true
	task := createFixture(t, f, defaultInput())
	if task.State != "partial" || task.Result["creationUncertain"] != true || task.Result["id"] != testID {
		t.Fatalf("unexpected uncertain creation result: %+v", task)
	}
	stage := f.manager.createStage(task.ID)
	intent, err := f.manager.validCreateIntent(stage, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.Phase != "creating_remote" || intent.RemoteID != testID {
		t.Fatalf("observed remote identity was not journaled: %+v", intent)
	}
}

func TestCreateRecoveryRequiresCreationCredentialEvidence(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	interruptedCreate(t, f, "creating_remote", defaultInput(), true, false, "")
	if changed, err := f.manager.RecoverCreations(context.Background(), f.tasks); err != nil || !changed {
		t.Fatal(changed, err)
	}
	task, _ := f.tasks.Get(createRecoveryTaskID)
	if task.State != "partial" || task.Result["manualReview"] != true || task.Result["configReady"] != false {
		t.Fatalf("existing local credentials substituted for creation evidence: %+v", task)
	}
}

func TestCreateRecoveryRejectsInvalidStagedCredentialsInsteadOfFallingBack(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	stage := interruptedCreate(t, f, "remote_created", defaultInput(), true, true, testID)
	if err := f.store.Write(filepath.Join(stage, ".cloudflared", "credentials.json"), []byte(`{"invalid":true}`)); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.manager.RecoverCreations(context.Background(), f.tasks); err != nil || !changed {
		t.Fatal(changed, err)
	}
	task, _ := f.tasks.Get(createRecoveryTaskID)
	if task.State != "partial" || task.Result["manualReview"] != true {
		t.Fatalf("invalid staged credentials were bypassed by local fallback: %+v", task)
	}
}

func TestCreateRecoveryHandlesDNSIntentByPhase(t *testing.T) {
	t.Run("not-started", func(t *testing.T) {
		f := newFixture(t)
		input := defaultInput()
		input.Domain = "fixture.example.com"
		stage := interruptedCreate(t, f, "config_ready", input, true, true, "")
		if skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks); err != nil || skipAutoStart {
			t.Fatal(skipAutoStart, err)
		}
		task, _ := f.tasks.Get(createRecoveryTaskID)
		if task.State != "succeeded" || f.dnsCalls != 1 {
			t.Fatalf("unstarted DNS intent not completed once: %+v calls=%d", task, f.dnsCalls)
		}
		item, _ := f.manager.Get(testID)
		if !slicesContainsFold(item.DNSRoutes, input.Domain) {
			t.Fatal("DNS outcome not persisted locally")
		}
		if item.Revision != 2 {
			t.Fatal("DNS recovery did not advance the local revision")
		}
		if _, err := os.Stat(f.store.Path(stage)); !os.IsNotExist(err) {
			t.Fatalf("staging not cleaned: %v", err)
		}
	})
	t.Run("uncertain-does-not-replay", func(t *testing.T) {
		f := newFixture(t)
		input := defaultInput()
		input.Domain = "fixture.example.com"
		interruptedCreate(t, f, "configuring_dns", input, true, true, testID)
		if skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks); err != nil || skipAutoStart {
			t.Fatal(skipAutoStart, err)
		}
		task, _ := f.tasks.Get(createRecoveryTaskID)
		if task.State != "partial" || task.Result["dnsOutcome"] != "unknown" || f.dnsCalls != 0 {
			t.Fatalf("uncertain DNS was replayed: %+v calls=%d", task, f.dnsCalls)
		}
	})
}

func TestCreateRecoveryPersistsSuccessBeforeStagingCleanup(t *testing.T) {
	f := newFixture(t)
	stage := interruptedCreate(t, f, "completed", defaultInput(), true, true, testID)
	taskPath := "tasks/" + createRecoveryTaskID + ".json"
	if err := f.store.Remove(taskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Mkdir(taskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverCreations(context.Background(), f.tasks); err == nil {
		t.Fatal("task persistence failure was not returned")
	}
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatal("staging removed before successful task persistence", err)
	}
	if err := f.store.RemoveTree(taskPath); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.manager.RecoverCreations(context.Background(), f.tasks); err != nil || !changed {
		t.Fatal(changed, err)
	}
	task, _ := f.tasks.Get(createRecoveryTaskID)
	if task.State != "succeeded" || f.creates != 0 {
		t.Fatalf("failed task save was not safely retried: %+v", task)
	}
	if _, err := os.Stat(f.store.Path(stage)); !os.IsNotExist(err) {
		t.Fatal("acknowledged staging not removed", err)
	}
}

func TestCreateRecoveryDoesNotReplayDNSAfterTaskSaveFailure(t *testing.T) {
	f := newFixture(t)
	input := defaultInput()
	input.Domain = "fixture.example.com"
	interruptedCreate(t, f, "config_ready", input, true, true, testID)
	taskPath := "tasks/" + createRecoveryTaskID + ".json"
	if err := f.store.Remove(taskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Mkdir(taskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverCreations(context.Background(), f.tasks); err == nil {
		t.Fatal("task save failure not returned")
	}
	if err := f.store.RemoveTree(taskPath); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.manager.RecoverCreations(context.Background(), f.tasks); err != nil || !changed {
		t.Fatal(changed, err)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.Revision != 2 || len(item.DNSRoutes) != 1 || f.dnsCalls != 1 {
		t.Fatalf("repeated recovery changed the DNS outcome: %+v calls=%d err=%v", item, f.dnsCalls, err)
	}
}

func TestCreateRecoveryDoesNotSuppressOrdinaryAutoStart(t *testing.T) {
	f := newFixture(t)
	input := defaultInput()
	input.AutoStart = true
	requireSuccess(t, createFixture(t, f, input))
	interruptedCreate(t, f, "prepared", defaultInput(), true, false, "")
	skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks)
	if err != nil || skipAutoStart {
		t.Fatal("creation recovery suppressed unrelated startup policy", skipAutoStart, err)
	}
	if err := f.manager.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.RuntimeState != "running" || !item.AutoStart {
		t.Fatalf("ordinary autoStart was not preserved: %+v %v", item, err)
	}
}

func TestCreateRecoveryCleanupAcceptsOnlyAcknowledgedCreateTasks(t *testing.T) {
	for _, tc := range []struct {
		name, kind, state string
		cleanupPending    bool
		wantError         bool
	}{
		{name: "success", kind: "tunnel.create", state: "succeeded"},
		{name: "pending-cleanup", kind: "tunnel.create", state: "partial", cleanupPending: true},
		{name: "unrelated-task", kind: "cloudflare.login", state: "succeeded", wantError: true},
		{name: "unacknowledged", kind: "tunnel.create", state: "interrupted", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.tasks.Close()
			task := tasks.Task{ID: createRecoveryTaskID, Kind: tc.kind, State: tc.state, StartedAt: time.Now().UTC()}
			if tc.cleanupPending {
				task.Phase, task.Result = "cleanup_pending", map[string]any{"cleanupPending": true, "configReady": true}
			}
			if err := f.store.WriteJSON("tasks/"+task.ID+".json", task); err != nil {
				t.Fatal(err)
			}
			var err error
			f.tasks, err = tasks.Open(f.store)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(f.tasks.Close)
			stage := f.manager.createStage(task.ID)
			if _, err := f.store.Mkdir(stage); err != nil {
				t.Fatal(err)
			}
			_, err = f.manager.RecoverCreations(context.Background(), f.tasks)
			if (err != nil) != tc.wantError {
				t.Fatal("unexpected cleanup recovery error", err)
			}
			_, stageErr := os.Stat(f.store.Path(stage))
			if tc.wantError && stageErr != nil || !tc.wantError && !os.IsNotExist(stageErr) {
				t.Fatal("incorrect staging retention", stageErr)
			}
			if !tc.wantError {
				current, _ := f.tasks.Get(task.ID)
				if current.State != "succeeded" || current.Result["cleanupPending"] == true {
					t.Fatalf("cleanup result not acknowledged: %+v", current)
				}
			}
		})
	}
}

func TestCreateStagingRetentionKeepsUnresolvedEvidence(t *testing.T) {
	for i, tc := range []struct {
		name, phase, state string
		wantKeep           bool
	}{
		{name: "success", phase: "completed", state: "succeeded"},
		{name: "never-attempted", phase: "prepared", state: "failed"},
		{name: "cancelled-before-call", phase: "prepared", state: "cancelled"},
		{name: "partial", phase: "config_ready", state: "partial", wantKeep: true},
		{name: "interrupted", phase: "creating_remote", state: "interrupted", wantKeep: true},
		{name: "orphaned-remote-create", phase: "remote_created", wantKeep: true},
		{name: "orphaned-preparation", phase: "prepared"},
		{name: "orphaned-completion", phase: "completed"},
		{name: "unknown-task-state", phase: "remote_created", state: "unknown", wantKeep: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			id := fmt.Sprintf("%024x", i+1)
			stage := f.manager.createStage(id)
			now := time.Now().UTC()
			intent := createIntent{Schema: 1, DataDir: f.store.Dir, TaskID: id, Input: defaultInput(), Phase: tc.phase, StartedAt: now.Add(-createStageTTL - time.Hour)}
			if err := f.manager.writeCreateIntent(stage, intent); err != nil {
				t.Fatal(err)
			}
			if tc.state != "" {
				if err := f.store.WriteJSON("tasks/"+id+".json", tasks.Task{ID: id, Kind: "tunnel.create", State: tc.state, StartedAt: intent.StartedAt}); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.manager.pruneCreateStages(now); err != nil {
				t.Fatal(err)
			}
			_, err := os.Stat(f.store.Path(stage))
			if tc.wantKeep && err != nil || !tc.wantKeep && !os.IsNotExist(err) {
				t.Fatal("incorrect staging retention", err)
			}
		})
	}
}

func TestCreateStagingCapacityRefusesWithoutDiscardingEvidence(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < createStageLimit; i++ {
		if _, err := f.store.Mkdir(f.manager.createStage(fmt.Sprintf("%024x", i+1))); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.manager.ensureCreateStageCapacity(); err == nil {
		t.Fatal("full creation staging storage was accepted")
	}
	entries, err := os.ReadDir(f.store.Path("tmp"))
	if err != nil || len(entries) != createStageLimit {
		t.Fatal("capacity enforcement discarded recovery evidence", err)
	}
}

func TestCreateRecoveryStartsOnlyRequestedTunnel(t *testing.T) {
	f := newFixture(t)
	input := defaultInput()
	input.StartAfterCreate = true
	interruptedCreate(t, f, "starting_tunnel", input, true, true, testID)
	if skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks); err != nil || skipAutoStart {
		t.Fatal(skipAutoStart, err)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.RuntimeState != "running" {
		t.Fatalf("requested start not recovered: %+v %v", item, err)
	}
	task, _ := f.tasks.Get(createRecoveryTaskID)
	if task.State != "succeeded" || task.Result["started"] != true {
		t.Fatalf("start result not recorded: %+v", task)
	}
}

func TestCreateRecoveryRejectsRemoteUUIDSubstitution(t *testing.T) {
	f := newFixture(t)
	otherID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	stage := interruptedCreate(t, f, "remote_created", defaultInput(), true, true, otherID)
	if skipAutoStart, err := f.manager.Recover(context.Background(), f.tasks); err != nil || skipAutoStart {
		t.Fatal(skipAutoStart, err)
	}
	task, _ := f.tasks.Get(createRecoveryTaskID)
	if task.State != "partial" || task.Result["recoveryRequired"] != true {
		t.Fatalf("UUID mismatch was not held for inspection: %+v", task)
	}
	if _, err := os.Stat(f.store.Path(filepath.Join("tunnels", testID))); !os.IsNotExist(err) {
		t.Fatal("recovery wrote files for a same-name replacement tunnel")
	}
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatal("recovery evidence was discarded")
	}
}

func TestCreateRecoveryIntentRejectsWrongDataDirAndInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*createIntent)
	}{
		{name: "wrong-data-directory", edit: func(intent *createIntent) { intent.DataDir = "/tmp/foreign" }},
		{name: "invalid-input", edit: func(intent *createIntent) { intent.Input.OriginURL = "file:///etc/passwd" }},
		{name: "unknown-phase", edit: func(intent *createIntent) { intent.Phase = "unknown" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			stage := f.manager.createStage(createRecoveryTaskID)
			if _, err := f.store.Mkdir(stage); err != nil {
				t.Fatal(err)
			}
			intent := createIntent{Schema: 1, DataDir: f.store.Dir, TaskID: createRecoveryTaskID, Input: defaultInput(), Phase: "prepared", StartedAt: time.Now().UTC()}
			tc.edit(&intent)
			if err := f.manager.writeCreateIntent(stage, intent); err != nil {
				t.Fatal(err)
			}
			if _, err := f.manager.validCreateIntent(stage, createRecoveryTaskID); err == nil {
				t.Fatal("invalid tunnel creation recovery intent accepted")
			}
		})
	}
}

func TestCreateRecoveryMalformedStageFailsClosed(t *testing.T) {
	f := newFixture(t)
	stage := f.manager.createStage(createRecoveryTaskID)
	if _, err := f.store.Mkdir(stage); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Write(filepath.Join(stage, "intent.json"), []byte(`{"taskId":"`+createRecoveryTaskID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecoverCreations(context.Background(), f.tasks); err == nil {
		t.Fatal("malformed recovery record accepted")
	}
	if _, err := os.Stat(f.store.Path(stage)); err != nil {
		t.Fatal("malformed recovery evidence discarded")
	}
}
