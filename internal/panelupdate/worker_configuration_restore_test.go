package panelupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
)

func restoreIdentityFixture(t *testing.T) (*store.Store, Plan, []string) {
	t.Helper()
	s, plan, _ := dataPlanFixture(t)
	plan.ID = strings.Repeat("f", 24)
	hash := func(value any) string { raw, _ := json.Marshal(value); return fmt.Sprintf("%x", sha256.Sum256(raw)) }
	account, name, tag := strings.Repeat("a", 32), "fixture", strings.Repeat("b", 32)
	targetID, baselineID, planID := strings.Repeat("1", 24), strings.Repeat("2", 24), strings.Repeat("3", 24)
	root := fmt.Sprintf("worker-history/%x", sha256.Sum256([]byte(account+":"+name)))
	recordPath := apps.RecordPath("legacy", "workers", name)
	planPath := strings.TrimSuffix(recordPath, "state.json") + "configuration-restore-" + planID + ".json"
	bundle := cloudflareapi.SingleWorkerBundle("worker.js", "addEventListener('fetch', event => event.respondWith(new Response('fixture')))")
	now := time.Now().UTC()
	routing, err := apps.ProjectWorkerRouting(account, cloudflareapi.WorkerRoutingState{Name: name, Tag: tag, Fingerprint: strings.Repeat("4", 64), Dev: cloudflareapi.WorkerDev{Hostname: name + ".test.workers.dev", Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte(account+":"+name+":false:false")))}})
	if err != nil {
		t.Fatal(err)
	}
	crons := apps.WorkerHistoryCrons{Items: []cloudflareapi.WorkerCron{}, SourceFingerprint: cloudflareapi.WorkerCronsFingerprint(account, name, []string{}), Editable: true}
	crons.Digest = hash([]any{account, name, crons})
	configuration := &apps.WorkerHistoryConfiguration{WorkerFingerprint: strings.Repeat("5", 64), ContentFingerprint: strings.Repeat("6", 64), Routing: routing, Crons: crons}
	entries := []apps.WorkerHistoryEntry{}
	for _, id := range []string{targetID, baselineID} {
		document := apps.WorkerHistoryDocument{Schema: 5, ID: id, AccountID: account, Name: name, ScriptType: "service_worker", Bundle: bundle, Settings: json.RawMessage(`{"bindings":[]}`), Configuration: configuration}
		entry := apps.WorkerHistoryEntry{Purpose: "configuration", ID: id, AccountID: account, Name: name, CreatedAt: now, BundleSHA256: cloudflareapi.WorkerBundleHash(bundle), SettingsSHA256: strings.Repeat("7", 64), ModuleCount: 1}
		entry.Fingerprint = hash([]any{account, name, document.ScriptType, configuration, entry.BundleSHA256, entry.SettingsSHA256, entry.VersionID, entry.DeploymentID, entry.VersionNumber, entry.SourceMapCount, entry.ArtifactSHA256, entry.CombinedSettingsSHA256, entry.HasAssets})
		raw, _ := json.Marshal(document)
		entry.Size, entry.SHA256 = len(raw), fmt.Sprintf("%x", sha256.Sum256(raw))
		entries = append(entries, entry)
		if err := s.Write(root+"/"+id+".json", raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.WriteJSON(root+"/index.json", map[string]any{"schema": 5, "items": entries}); err != nil {
		t.Fatal(err)
	}
	initial := hash([]any{configuration.WorkerFingerprint, configuration.ContentFingerprint, entries[0].BundleSHA256, entries[0].SettingsSHA256, routing.SourceFingerprint, crons.SourceFingerprint, true})
	// Deliberate whitespace makes a valid plan exceed the old 1 MiB critical cap.
	// Digest uses the typed field order, not map key order.
	ordered := fmt.Sprintf(`{"schema":1,"id":%q,"profileId":"legacy","accountId":%q,"name":%q,"snapshotId":%q,"baselineSnapshotId":%q,"workerTag":%q,"initialRevision":1,"initialFingerprint":%q,"steps":[]}`, planID, account, name, targetID, baselineID, tag, initial)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(ordered)))
	raw := append([]byte(ordered), bytes.Repeat([]byte(" "), (1<<20)+1)...)
	if err := s.Write(planPath, raw); err != nil {
		t.Fatal(err)
	}
	record := apps.Record{Schema: 29, ProfileID: "legacy", AccountID: account, Provider: "workers", Name: name, Ownership: "adopted", Status: "ready", Revision: 2, Fingerprint: configuration.WorkerFingerprint, CreatedAt: now, UpdatedAt: now, ConfigurationRestore: &apps.WorkerConfigurationRestoreState{PlanID: planID, PlanSHA256: digest, SnapshotID: targetID, BaselineSnapshotID: baselineID, WorkerTag: tag, Status: "verified", Cursor: 0, StepCount: 0, TaskID: planID, StartedAt: now, CheckedAt: now}}
	if err := s.WriteJSON(recordPath, record); err != nil {
		t.Fatal(err)
	}
	plan.Critical, err = persistentIdentity(s)
	if err != nil {
		t.Fatal("valid large plan/dependencies rejected", err)
	}
	return s, plan, []string{planPath, root + "/" + targetID + ".json", root + "/" + baselineID + ".json"}
}

func TestPanelUpdateProtectsRestorePlanAndBothSnapshotsWithoutCopying(t *testing.T) {
	s, plan, dependencies := restoreIdentityFixture(t)
	for _, name := range dependencies {
		if plan.Critical[name] == "" {
			t.Fatal("missing recovery dependency", name)
		}
	}
	var err error
	plan.DataBackup, err = captureData(s, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range plan.DataBackup.Files {
		for _, name := range dependencies {
			if file.Path == name {
				t.Fatal("immutable dependency copied into bounded backup", name)
			}
		}
	}
	if err := criticalMatches(plan.Critical, s); err != nil {
		t.Fatal("unchanged dependencies do not match", err)
	}
	if err := restoreData(s, plan); err != nil {
		t.Fatal("rollback rejected intact dependencies", err)
	}
}

func TestPanelUpdateRejectsMissingOrChangedRestoreDependencies(t *testing.T) {
	for _, mode := range []string{"plan", "target", "baseline"} {
		t.Run(mode, func(t *testing.T) {
			s, plan, dependencies := restoreIdentityFixture(t)
			var err error
			plan.DataBackup, err = captureData(s, plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Write("config.json", []byte("modified-before-rollback")); err != nil {
				t.Fatal(err)
			}
			index := 0
			if mode == "target" {
				index = 1
			}
			if mode == "baseline" {
				index = 2
			}
			if err := s.Write(dependencies[index], []byte("tampered dependency")); err != nil {
				t.Fatal(err)
			}
			if err := criticalMatches(plan.Critical, s); err == nil {
				t.Fatal("changed restore dependency accepted")
			}
			if err := restoreData(s, plan); err == nil {
				t.Fatal("rollback wrote through changed immutable dependency")
			}
			current, err := s.Read("config.json", 64<<10)
			if err != nil || string(current) != "modified-before-rollback" {
				t.Fatal("failed dependency check changed configuration", err)
			}
			if err := s.Remove(dependencies[index]); err != nil {
				t.Fatal(err)
			}
			if _, err := persistentIdentity(s); err == nil {
				t.Fatal("missing restore dependency silently ignored")
			}
		})
	}
}

func TestCriticalDigestLargeDependencyDoesNotRelaxUnrelatedFileLimit(t *testing.T) {
	s, _, _ := restoreIdentityFixture(t)
	if err := s.Write("control.key", bytes.Repeat([]byte("x"), (1<<20)+1)); err != nil {
		t.Fatal(err)
	}
	if _, err := persistentIdentityContext(context.Background(), s); err == nil {
		t.Fatal("large-plan allowance leaked to control key")
	}
}
