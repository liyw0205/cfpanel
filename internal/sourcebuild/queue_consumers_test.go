package sourcebuild

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestInspectQueueConsumersFormatsAndEnvironmentIsolation(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","queues":{"consumers":[{"queue":"jobs","type":"worker","dead_letter_queue":"dead","max_batch_size":100,"max_batch_timeout":0,"max_retries":0,"retry_delay":0,"max_concurrency":null}]},"env":{"staging":{"queues":{"consumers":[{"queue":"staging-jobs","max_batch_timeout":60,"max_concurrency":1}]}},"empty":{}}}`
		if format == "jsonc" {
			config = "// consumers\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[[queues.consumers]]\nqueue = 'jobs'\ntype = 'worker'\ndead_letter_queue = 'dead'\nmax_batch_size = 100\nmax_batch_timeout = 0\nmax_retries = 0\nretry_delay = 0\n[[env.staging.queues.consumers]]\nqueue = 'staging-jobs'\nmax_batch_timeout = 60\nmax_concurrency = 1\n[env.empty]\n"
		}
		for _, environment := range []string{"", "staging", "empty"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: environment, QueueConsumers: []QueueConsumerParams{{QueueName: "injected"}}}
			result, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(result.Blocked) != 0 || validateParams(result.Params) != nil || environment != "empty" && len(result.Review) != 1 {
				t.Fatal(format, environment, result, err)
			}
			if environment == "empty" {
				if len(result.Params.QueueConsumers) != 0 || len(result.Review) != 0 {
					t.Fatal("consumers inherited from another environment")
				}
				continue
			}
			items := result.Params.QueueConsumers
			if len(items) != 1 {
				t.Fatal("consumer not mapped", items)
			}
			item := items[0]
			if environment == "staging" {
				if item.QueueName != "staging-jobs" || *item.Settings.MaxWaitTimeMS != 60000 || *item.Settings.MaxConcurrency != 1 || item.DeadLetterQueue != "" || item.Settings.BatchSize != nil {
					t.Fatal("named environment merged default consumer", item)
				}
			} else if item.QueueName != "jobs" || item.DeadLetterQueue != "dead" || *item.Settings.BatchSize != 100 || *item.Settings.MaxRetries != 0 || *item.Settings.RetryDelay != 0 || *item.Settings.MaxWaitTimeMS != 0 || item.Settings.ConcurrencyAutomatic != (format != "toml") {
				t.Fatal("zeros, seconds or nullable concurrency lost", item)
			}
			var restored []QueueConsumerParams
			data, _ := json.Marshal(items)
			if json.Unmarshal(data, &restored) != nil || !reflect.DeepEqual(items, restored) {
				t.Fatal("consumer receipt round trip changed settings")
			}
			var original map[string]any
			if json.Unmarshal(result.ConfigJSON, &original) != nil || original["queues"] == nil {
				t.Fatal("executor configuration mutated")
			}
		}
	}
}

func TestInspectQueueConsumersRejectsLossyMappings(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `[null]`, `[{}]`, `[{"queue":7}]`, `[{"queue":" invalid"}]`,
		`[{"queue":"jobs"},{"queue":"jobs"}]`, `[{"queue":"jobs","dead_letter_queue":"jobs"}]`,
		`[{"queue":"jobs","max_batch_size":0}]`, `[{"queue":"jobs","max_batch_size":null}]`,
		`[{"queue":"jobs","max_batch_timeout":61}]`, `[{"queue":"jobs","max_batch_timeout":-1}]`,
		`[{"queue":"jobs","max_retries":101}]`, `[{"queue":"jobs","retry_delay":true}]`,
		`[{"queue":"jobs","max_concurrency":0}]`, `[{"queue":"jobs","max_concurrency":251}]`,
		`[{"queue":"jobs","max_concurrency":1.5}]`, `[{"queue":"jobs","max_concurrency":"1"}]`,
		`[{"queue":"jobs","type":"http_pull"}]`, `[{"queue":"jobs","visibility_timeout_ms":0}]`,
		`[{"queue":"jobs","future":true}]`,
	} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		result, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","queues":{"consumers":` + raw + `}}`)}}, p)
		if err != nil || len(result.Blocked) == 0 || len(result.Params.QueueConsumers) != 0 {
			t.Fatal("lossy consumer source accepted", raw, result, err)
		}
	}
	p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Entry: "index.ts", CompatibilityDate: "2026-01-01", QueueConsumers: []QueueConsumerParams{{QueueName: "jobs"}}}
	if validateParams(p) != nil {
		t.Fatal("default worker consumer rejected")
	}
	p.Target, p.Output = "pages", "dist"
	if validateParams(p) == nil {
		t.Fatal("Pages consumer source accepted")
	}
	if validQueueConsumers(make([]QueueConsumerParams, 101)) {
		t.Fatal("consumer limit bypassed")
	}
}
