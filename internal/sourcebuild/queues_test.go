package sourcebuild

import (
	"context"
	"encoding/json"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBuildQueueDelayUsesTrustedSourceConfig(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := New(s)
	m.Executor = &fixtureExecutor{t: t}
	source, err := m.Import(sourceZIP(t, map[string]string{"src/index.ts": "export default {}", "wrangler.json": `{"main":"src/index.ts","compatibility_date":"2026-01-01","queues":{"producers":[{"binding":"JOBS","queue":"jobs","delivery_delay":0}]}}`}))
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := m.Inspect(Params{SourceID: source.ID, Target: "workers", Root: ".", Config: "wrangler.json"})
	if err != nil {
		t.Fatal(err)
	}
	seconds := 60
	inspection.Params.Queues = []QueueParams{{Name: "INJECTED", QueueName: "wrong", DeliveryDelay: &seconds}}
	tm, err := tasks.Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	task, err := tm.Start("apps.source.build", "source-build", "", inspection.Params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return m.Build(ctx, run, inspection.Params)
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		task, _ = tm.Get(task.ID)
		if task.State == "succeeded" || task.State == "failed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	result, err := m.Result(task.ID)
	if task.State != "succeeded" || err != nil || len(result.Receipt.Params.Queues) != 1 {
		t.Fatal("source build failed", task, err)
	}
	queue := result.Receipt.Params.Queues[0]
	if queue.Name != "JOBS" || queue.QueueName != "jobs" || queue.DeliveryDelay == nil || *queue.DeliveryDelay != 0 {
		t.Fatal("untrusted request replaced source delay", queue)
	}
	if result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
		t.Fatal("queue delay changed code artifact digest")
	}
}

func TestInspectQueueDeliveryDelayPreservesZeroAndOmission(t *testing.T) {
	for _, delay := range []string{"0", "60", "86400"} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","queues":{"producers":[{"binding":"JOBS","queue":"jobs","delivery_delay":` + delay + `}]}}`)}}, p)
		data, _ := json.Marshal(r.Params.Queues)
		if err != nil || len(r.Blocked) != 0 || !strings.Contains(string(data), `"deliveryDelay":`+delay) {
			t.Fatalf("supported producer delay lost: %s blocked=%v err=%v", data, r.Blocked, err)
		}
	}
}

func TestInspectQueuesFormatsAndNonInheritedEnvironment(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","queues":{"producers":[{"binding":"JOBS","queue":"jobs","delivery_delay":0}]},"env":{"staging":{"queues":{"producers":[{"binding":"JOBS","queue":"staging-jobs","delivery_delay":60}]}},"empty":{}}}`
		if format == "jsonc" {
			config = "// queues\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[[queues.producers]]\nbinding = 'JOBS'\nqueue = 'jobs'\ndelivery_delay = 0\n[[env.staging.queues.producers]]\nbinding = 'JOBS'\nqueue = 'staging-jobs'\ndelivery_delay = 60\n[env.empty]\n"
		}
		for _, env := range []string{"", "staging", "empty"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: env}
			r, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(r.Blocked) != 0 || len(r.Review) != 0 || validateParams(r.Params) != nil {
				t.Fatal(format, env, r, err)
			}
			zero, seconds := 0, 60
			want := []QueueParams{{Name: "JOBS", QueueName: "jobs", DeliveryDelay: &zero}}
			if env == "staging" {
				want[0].QueueName = "staging-jobs"
				want[0].DeliveryDelay = &seconds
			}
			if env == "empty" {
				want = nil
			}
			if !reflect.DeepEqual(r.Params.Queues, want) {
				t.Fatal("queues inherited or lost", format, env, r.Params.Queues)
			}
			var original map[string]any
			if json.Unmarshal(r.ConfigJSON, &original) != nil || original["queues"] == nil {
				t.Fatal("executor config changed")
			}
		}
	}
}

func TestQueueSourceDelayRejectsLossAndKeepsOptionalValues(t *testing.T) {
	for _, value := range []string{"null", `"0"`, "1.5", "-1", "86401"} {
		var queue QueueParams
		if json.Unmarshal([]byte(`{"name":"JOBS","queueName":"jobs","deliveryDelay":`+value+`}`), &queue) == nil {
			t.Fatal("invalid persisted delay accepted", value)
		}
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","queues":{"producers":[{"binding":"JOBS","queue":"jobs","delivery_delay":` + value + `}]}}`)}}, p)
		if err != nil || len(r.Blocked) == 0 || len(r.Params.Queues) != 0 {
			t.Fatal("invalid source delay accepted", value)
		}
	}
	var queue QueueParams
	if err := json.Unmarshal([]byte(`{"name":"JOBS","queueName":"jobs"}`), &queue); err != nil || queue.DeliveryDelay != nil {
		t.Fatal("omission changed", err)
	}
	data, _ := json.Marshal(queue)
	if strings.Contains(string(data), "deliveryDelay") {
		t.Fatal("omission converted to zero")
	}
}

func TestInspectQueuesRejectsLossyMappingsAndReviewsConsumers(t *testing.T) {
	for _, value := range []string{`null`, `[]`, `{"producers":null}`, `{"producers":[{}]}`, `{"producers":[{"binding":"JOBS","queue":42}]}`, `{"producers":[{"binding":"JOBS","queue":"jobs","remote":true}]}`, `{"producers":[{"binding":"JOBS","queue":"jobs"},{"binding":"JOBS","queue":"other"}]}`, `{"future":true}`} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","queues":` + value + `}`)}}, p)
		if err != nil || len(r.Blocked) == 0 || len(r.Params.Queues) != 0 {
			t.Fatal("lossy mapping accepted", value, r, err)
		}
	}
	queues, review, blocked := inspectQueues(map[string]any{"consumers": []any{map[string]any{"queue": "jobs"}}, "producers": []any{map[string]any{"binding": "JOBS", "queue": "jobs"}}})
	if len(queues) != 1 || len(review) != 1 || len(blocked) != 0 {
		t.Fatal("consumer omitted without review")
	}
	p := Params{Target: "workers", Entry: "index.ts", CompatibilityDate: "2026-01-01", Queues: queues}
	if validateParams(p) != nil {
		t.Fatal("valid queue rejected")
	}
	p.Services = []ServiceParams{{Name: "JOBS", Service: "api"}}
	if validateParams(p) == nil {
		t.Fatal("service collision accepted")
	}
	p.Services = nil
	p.Target = "pages"
	p.Output = "dist"
	if validateParams(p) == nil {
		t.Fatal("Pages producer mapping accepted")
	}
}
