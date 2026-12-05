package tunnel

import (
	"context"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestManualCreationRecoveryHonorsOriginalSteps(t *testing.T) {
	for _, test := range []struct {
		name, phase, domain, state string
		start                      bool
		dnsCalls                   int
	}{
		{name: "unattempted-dns", phase: "config_ready", domain: "fixture.example.com", dnsCalls: 1, state: "succeeded"},
		{name: "uncertain-dns", phase: "configuring_dns", domain: "fixture.example.com", state: "partial"},
		{name: "requested-start", phase: "starting_tunnel", start: true, state: "succeeded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			input := defaultInput()
			input.Domain, input.StartAfterCreate = test.domain, test.start
			interruptedCreate(t, f, test.phase, input, true, true, testID)
			original, _ := f.tasks.Get(createRecoveryTaskID)
			if !f.manager.CanResumeCreation(original) {
				t.Fatal("verified interrupted intent is not resumable")
			}
			attempt := workTask(t, f, "tunnel.create.recover", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.ResumeCreation(ctx, run, f.tasks, original.ID)
			})
			original, _ = f.tasks.Get(original.ID)
			if attempt.State != test.state || original.State != test.state || f.creates != 0 || f.dnsCalls != test.dnsCalls {
				t.Fatalf("unsafe manual recovery: attempt=%+v original=%+v creates=%d dns=%d", attempt, original, f.creates, f.dnsCalls)
			}
			item, err := f.manager.Get(testID)
			if err != nil || item.ConfigState != "valid" || !item.CredentialsPresent || (item.RuntimeState == "running") != test.start {
				t.Fatalf("recovered local state: %+v %v", item, err)
			}
			if test.name == "uncertain-dns" && (original.Result["manualReview"] != true || original.Result["dnsOutcome"] != "unknown") {
				t.Fatal("uncertain DNS did not require manual review")
			}
			if f.manager.CanResumeCreation(original) {
				t.Fatal("completed or manual-review task is still resumable")
			}
		})
	}
}

func TestManualCreationRecoveryRequiresMatchingIntent(t *testing.T) {
	f := newFixture(t)
	stage := interruptedCreate(t, f, "creating_remote", defaultInput(), true, true, testID)
	base, _ := f.tasks.Get(createRecoveryTaskID)
	caseVariant := base
	caseVariant.Result = map[string]any{"name": strings.ToUpper(defaultInput().Name)}
	if !f.manager.CanResumeCreation(caseVariant) {
		t.Fatal("case-insensitive remote name match was rejected")
	}
	for _, test := range []struct {
		name   string
		change func(*tasks.Task)
	}{
		{name: "unrelated-kind", change: func(task *tasks.Task) { task.Kind = "cloudflare.login" }},
		{name: "wrong-target", change: func(task *tasks.Task) { task.TargetID = "tunnel:create:other" }},
		{name: "live-task", change: func(task *tasks.Task) { task.State = "running" }},
		{name: "completed-task", change: func(task *tasks.Task) { task.State = "succeeded" }},
		{name: "manual-review", change: func(task *tasks.Task) { task.Result = map[string]any{"manualReview": true} }},
		{name: "wrong-name", change: func(task *tasks.Task) { task.Result = map[string]any{"name": "other"} }},
		{name: "wrong-uuid", change: func(task *tasks.Task) { task.Result = map[string]any{"id": "another-uuid"} }},
		{name: "invalid-task-id", change: func(task *tasks.Task) { task.ID = "../invalid" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			task := base
			test.change(&task)
			if f.manager.CanResumeCreation(task) {
				t.Fatal("unmatched task was offered recovery")
			}
		})
	}
	if err := f.store.RemoveTree(stage); err != nil {
		t.Fatal(err)
	}
	if f.manager.CanResumeCreation(base) {
		t.Fatal("missing durable intent was offered recovery")
	}
}
