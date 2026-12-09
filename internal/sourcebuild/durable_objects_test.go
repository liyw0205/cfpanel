package sourcebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestSourceDurableObjectsFormatsAndNonInheritedEnvironments(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","durable_objects":{"bindings":[{"name":"LOCAL","class_name":"$Room"},{"name":"REMOTE","class_name":"Room","script_name":"rooms"}]},"env":{"staging":{"durable_objects":{"bindings":[{"name":"STAGE","class_name":"Room","script_name":"staging-rooms"}]}},"empty":{}}}`
		if format == "jsonc" {
			config = "// source DO\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[[durable_objects.bindings]]\nname = 'LOCAL'\nclass_name = '$Room'\n[[durable_objects.bindings]]\nname = 'REMOTE'\nclass_name = 'Room'\nscript_name = 'rooms'\n[[env.staging.durable_objects.bindings]]\nname = 'STAGE'\nclass_name = 'Room'\nscript_name = 'staging-rooms'\n[env.empty]\n"
		}
		for _, environment := range []string{"", "staging", "empty"} {
			params := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: environment}
			result, err := inspect([]File{{Name: params.Config, Data: []byte(config)}}, params)
			want := map[string]int{"": 2, "staging": 1, "empty": 0}[environment]
			if err != nil || len(result.Blocked) > 0 || len(result.Review) > 0 || len(result.Params.DurableObjects) != want {
				t.Fatalf("%s/%s: %+v %v", format, environment, result, err)
			}
			if environment == "" && (result.Params.DurableObjects[0].ClassName != "$Room" || result.Params.DurableObjects[0].ScriptName != "" || result.Params.DurableObjects[1].ScriptName != "rooms") || environment == "staging" && result.Params.DurableObjects[0].Name != "STAGE" {
				t.Fatal("source target lost or inherited", result)
			}
		}
	}
	params := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
	config := `{"main":"index.ts","durable_objects":{"bindings":[{"name":"ROOM","class_name":"Room","script_name":"rooms","environment":"legacy"}]}}`
	result, err := inspect([]File{{Name: params.Config, Data: []byte(config)}}, params)
	if err != nil || len(result.Blocked) > 0 || len(result.Review) != 1 || result.Params.DurableObjects[0].Environment != "legacy" {
		t.Fatal("legacy target environment was silently dropped", result, err)
	}
	params.Target = "pages"
	result, err = inspect([]File{{Name: params.Config, Data: []byte(config)}}, params)
	if err != nil || len(result.Params.DurableObjects) != 0 || len(result.Review) != 1 || !strings.Contains(result.Review[0], "durable_objects") {
		t.Fatal("Pages silently applied DO", result, err)
	}
	for _, target := range []string{"workers", "pages"} {
		params.Target = target
		params.DurableObjects = []DurableObjectParams{{Name: "INJECTED", ClassName: "Other"}}
		result, err = inspect([]File{{Name: params.Config, Data: []byte(`{"main":"index.ts"}`)}}, params)
		if err != nil || len(result.Params.DurableObjects) != 0 || len(result.Blocked) > 0 {
			t.Fatal("inspection retained untrusted DO input without source config", result, err)
		}
	}
}

func TestSourceDurableObjectsRejectLossAndCrossBindingConflicts(t *testing.T) {
	for _, config := range []string{
		`null`, `[]`, `{}`, `{"bindings":null}`, `{"bindings":{}}`, `{"bindings":[null]}`, `{"bindings":[{}]}`,
		`{"bindings":[{"name":"ROOM","class_name":42}]}`, `{"bindings":[{"name":"ROOM","class_name":"Room","script_name":null}]}`,
		`{"bindings":[{"name":"ROOM","class_name":"Room","namespace_id":"` + strings.Repeat("b", 32) + `"}]}`,
		`{"bindings":[{"name":"ROOM","class_name":"Room","environment":"legacy"}]}`, `{"bindings":[],"future":true}`,
		`{"bindings":[{"name":"ROOM","class_name":"Room"},{"name":"ROOM","class_name":"Other"}]}`,
	} {
		params := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		result, err := inspect([]File{{Name: params.Config, Data: []byte(`{"durable_objects":` + config + `}`)}}, params)
		if err != nil || len(result.Blocked) == 0 || len(result.Params.DurableObjects) != 0 {
			t.Fatal("lossy source accepted", config, result, err)
		}
	}
	for _, field := range []string{`"vars":{"ROOM":"value"}`, `"services":[{"binding":"ROOM","service":"api"}]`, `"queues":{"producers":[{"binding":"ROOM","queue":"jobs"}]}`, `"kv_namespaces":[{"binding":"ROOM","id":"` + strings.Repeat("b", 32) + `"}]`, `"assets":{"directory":"public","binding":"ROOM"}`} {
		params := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		result, err := inspect([]File{{Name: params.Config, Data: []byte(`{"main":"index.ts","durable_objects":{"bindings":[{"name":"ROOM","class_name":"Room"}]},` + field + `}`)}}, params)
		if err != nil || len(result.Blocked) == 0 || validateParams(result.Params) == nil {
			t.Fatal("cross-binding conflict accepted", field, result, err)
		}
	}
	params := Params{Target: "workers"}
	for i := range 101 {
		params.DurableObjects = append(params.DurableObjects, DurableObjectParams{Name: fmt.Sprintf("ROOM_%d", i), ClassName: "Room"})
	}
	if validDurableObjects(params) {
		t.Fatal("DO count limit ignored")
	}
	for _, raw := range []string{`null`, `{"name":"ROOM","className":"Room","scriptName":null}`, `{"name":"ROOM","className":"Room","future":true}`} {
		var item DurableObjectParams
		if json.Unmarshal([]byte(raw), &item) == nil {
			t.Fatal("persisted DO metadata lost fields", raw)
		}
	}
}

func TestBuildDurableObjectsReadTrustedSourceWithoutChangingArtifact(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := New(s)
	executor := &resourceSourceExecutor{}
	m.Executor = executor
	source, err := m.Import(sourceZIP(t, map[string]string{"index.ts": "export default {}", "wrangler.json": `{"main":"index.ts","durable_objects":{"bindings":[{"name":"ROOM","class_name":"$Room","script_name":"rooms"}]}}`}))
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := m.Inspect(Params{SourceID: source.ID, Target: "workers", Root: ".", Config: "wrangler.json"})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(inspection.Params.DurableObjects)
	inspection.Params.DurableObjects = []DurableObjectParams{{Name: "INJECTED", ClassName: "Other", ScriptName: "other"}}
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
	if task.State != "succeeded" || err != nil || !slices.Equal(result.Receipt.Params.DurableObjects, want) || !slices.Equal(executor.params.DurableObjects, want) || result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
		t.Fatal("source targets or code identity changed", task, result, err)
	}
}
