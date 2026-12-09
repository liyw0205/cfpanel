package sourcebuild

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestInspectQueuesFormatsAndNonInheritedEnvironment(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","queues":{"producers":[{"binding":"JOBS","queue":"jobs"}]},"env":{"staging":{"queues":{"producers":[{"binding":"JOBS","queue":"staging-jobs"}]}},"empty":{}}}`
		if format == "jsonc" {
			config = "// queues\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[[queues.producers]]\nbinding = 'JOBS'\nqueue = 'jobs'\n[[env.staging.queues.producers]]\nbinding = 'JOBS'\nqueue = 'staging-jobs'\n[env.empty]\n"
		}
		for _, env := range []string{"", "staging", "empty"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: env}
			r, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(r.Blocked) != 0 || len(r.Review) != 0 || validateParams(r.Params) != nil {
				t.Fatal(format, env, r, err)
			}
			want := []QueueParams{{Name: "JOBS", QueueName: "jobs"}}
			if env == "staging" {
				want[0].QueueName = "staging-jobs"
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

func TestInspectQueuesRejectsLossyMappingsAndReviewsConsumers(t *testing.T) {
	for _, value := range []string{`null`, `[]`, `{"producers":null}`, `{"producers":[{}]}`, `{"producers":[{"binding":"JOBS","queue":42}]}`, `{"producers":[{"binding":"JOBS","queue":"jobs","delivery_delay":0}]}`, `{"producers":[{"binding":"JOBS","queue":"jobs"},{"binding":"JOBS","queue":"other"}]}`, `{"future":true}`} {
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
