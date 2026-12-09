package sourcebuild

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestSourceVariablesFormatsPrecisionAndNonInheritedEnvironment(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","vars":{"TEXT":"private-source-value","EMPTY":"","NUMBER":9007199254740993,"CONFIG":{"items":[1,true,"text"]}},"env":{"staging":{"vars":{"TEXT":"staging"}},"empty":{}}}`
		if format == "jsonc" {
			config = "// variables\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[vars]\nTEXT = 'private-source-value'\nEMPTY = ''\nNUMBER = 9007199254740993\nCONFIG = { items = [1, true, 'text'] }\n[env.staging.vars]\nTEXT = 'staging'\n[env.empty]\n"
		}
		for _, target := range []string{"workers", "pages"} {
			for _, environment := range []string{"", "staging", "empty"} {
				params := Params{SourceID: strings.Repeat("a", 64), Target: target, Root: ".", Config: "wrangler." + format, Environment: environment}
				result, err := inspect([]File{{Name: params.Config, Data: []byte(config)}}, params)
				if err != nil || len(result.Blocked) != 0 || validateParams(result.Params) != nil {
					t.Fatal(format, target, environment, result, err)
				}
				want := 4
				if environment == "staging" {
					want = 1
				} else if environment == "empty" {
					want = 0
				}
				if len(result.Variables) != want || len(result.Params.Variables) != want || (len(result.Review) != 0) != (target == "pages" && environment == "") {
					t.Fatal("variables inherited, lost or not reviewed", format, target, environment, result)
				}
				for i, variable := range result.Variables {
					info := result.Params.Variables[i]
					if info.Name != variable.Name || info.Type != variable.Type || info.ValueSHA256 != cloudflareapi.WorkerVariableHash(variable.Type, variable.Value) {
						t.Fatal("variable summary does not match value")
					}
					if variable.Name == "NUMBER" && (variable.Type != "json" || variable.Value != "9007199254740993") {
						t.Fatal("large JSON number lost precision", variable)
					}
				}
				data, _ := json.Marshal(result.Params)
				if strings.Contains(string(data), "private-source-value") || strings.Contains(string(data), "9007199254740993") {
					t.Fatal("receipt parameters contain source variable values")
				}
			}
		}
	}
	result, err := inspect([]File{{Name: "wrangler.json", Data: []byte(`{"main":"index.ts","vars":{"BOOL":false,"NULL":null,"ARRAY":[9007199254740993,{"nested":null}]}}`)}}, Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"})
	if err != nil || len(result.Blocked) != 0 || len(result.Variables) != 3 || result.Variables[0].Value != `[9007199254740993,{"nested":null}]` || result.Variables[1].Value != "false" || result.Variables[2].Value != "null" {
		t.Fatal("JSON types were converted or lost", result, err)
	}
}

func TestSourceVariablesRejectInvalidValuesAndCrossBindingCollisions(t *testing.T) {
	for _, vars := range []string{`null`, `[]`, `{"bad-name":"text"}`, `{"TEXT":"` + strings.Repeat("x", (16<<10)+1) + `"}`} {
		result, err := inspect([]File{{Name: "wrangler.json", Data: []byte(`{"main":"index.ts","vars":` + vars + `}`)}}, Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"})
		if err != nil || len(result.Blocked) == 0 || len(result.Variables) != 0 {
			t.Fatal("invalid vars partially accepted", result, err)
		}
	}
	for _, other := range []string{`"services":[{"binding":"TEXT","service":"api"}]`, `"queues":{"producers":[{"binding":"TEXT","queue":"jobs"}]}`, `"assets":{"directory":"public","binding":"TEXT"}`, `"kv_namespaces":[{"binding":"TEXT","id":"` + strings.Repeat("b", 32) + `"}]`} {
		result, err := inspect([]File{{Name: "wrangler.json", Data: []byte(`{"main":"index.ts","vars":{"TEXT":"value"},` + other + `}`)}}, Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"})
		if err != nil || len(result.Blocked) == 0 || validateParams(result.Params) == nil {
			t.Fatal("cross-binding conflict accepted", other, result, err)
		}
	}
	variables := make([]Variable, 101)
	for i := range variables {
		variables[i] = Variable{Name: "V" + strings.Repeat("x", i%60), Type: "plain_text", Value: "value"}
	}
	if _, valid := variableInfos(variables); valid {
		t.Fatal("too many variables accepted")
	}
	variables = nil
	for i := range 9 {
		variables = append(variables, Variable{Name: "V" + strings.Repeat("x", i), Type: "plain_text", Value: strings.Repeat("x", 16<<10)})
	}
	if _, valid := variableInfos(variables); valid {
		t.Fatal("total variable size exceeded")
	}
	for _, raw := range []string{`null`, `{"name":"TEXT","type":"plain_text","valueSha256":null}`, `{"name":"TEXT","type":"plain_text","valueSha256":"` + strings.Repeat("a", 64) + `","value":"private"}`} {
		var info VariableInfo
		if json.Unmarshal([]byte(raw), &info) == nil {
			t.Fatal("null or raw-value extension accepted in receipt", raw)
		}
	}
}

type variableSourceExecutor struct {
	resourceSourceExecutor
	log string
}

func (e *variableSourceExecutor) Build(ctx context.Context, id, image string, input []byte, phase func(string) error) ([]byte, string, error) {
	data, _, err := e.resourceSourceExecutor.Build(ctx, id, image, input, phase)
	if err != nil {
		return nil, "", err
	}
	var result Result
	_ = json.Unmarshal(data, &result)
	result.Variables = []Variable{{Name: "INJECTED", Type: "plain_text", Value: "executor-forgery"}}
	data, err = json.Marshal(result)
	return data, e.log, err
}

func TestBuildVariablesTrustedPrivateAndResultTamperRejected(t *testing.T) {
	for _, target := range []string{"workers", "pages"} {
		t.Run(target, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m := New(s)
			value := "private-source-variable"
			executor := &variableSourceExecutor{log: "compiled " + value + " " + base64.StdEncoding.EncodeToString([]byte(value))}
			m.Executor = executor
			source, err := m.Import(sourceZIP(t, map[string]string{"index.ts": "export default {}", "wrangler.json": `{"main":"index.ts","vars":{"TEXT":"` + value + `","EMPTY":""}}`}))
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := m.Inspect(Params{SourceID: source.ID, Target: target, Root: ".", Config: "wrangler.json"})
			if err != nil {
				t.Fatal(err)
			}
			inspection.Params.Variables = []VariableInfo{{Name: "INJECTED", Type: "plain_text", ValueSHA256: strings.Repeat("c", 64)}}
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
			if task.State != "succeeded" || err != nil || len(result.Variables) != 2 || result.Variables[1].Value != value || !ValidResultVariables(result) || len(executor.params.Variables) != 2 || executor.params.Variables[1].Name != "TEXT" {
				t.Fatal("untrusted source values accepted or build failed", task, result, err)
			}
			data, err := s.Read("tasks/"+task.ID+".json", 1<<20)
			if err != nil || strings.Contains(string(data), value) || strings.Contains(string(data), base64.StdEncoding.EncodeToString([]byte(value))) || !strings.Contains(string(data), "compiled [redacted]") {
				t.Fatal("task log leaked values or empty variable masked whole log", string(data), err)
			}
			if digest, err := resultHash(result); err != nil || digest != result.Receipt.ArtifactSHA256 {
				t.Fatal("variables changed artifact identity", err)
			}
			result.Variables[1].Value = "cache-tampered"
			if err := s.WriteJSON("source-build/results/"+task.ID+"/result.json", result); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Result(task.ID); err == nil {
				t.Fatal("tampered variable cache remained valid")
			}
			if !ValidResultVariables(Result{}) || ValidResultVariables(Result{Variables: []Variable{{Name: "TEXT", Type: "plain_text", Value: "unrecorded"}}}) {
				t.Fatal("legacy result or unrecorded values validation failed")
			}
		})
	}
}
