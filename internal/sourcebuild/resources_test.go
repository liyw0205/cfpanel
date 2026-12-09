package sourcebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestSourceResourcesFormatsAndEnvironmentIsolation(t *testing.T) {
	for _, target := range []string{"workers", "pages"} {
		for _, format := range []string{"json", "jsonc", "toml"} {
			config := `{"main":"index.ts","kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `"}],"d1_databases":[{"binding":"DB","database_id":"11111111-2222-4333-8444-555555555555"}],"r2_buckets":[{"binding":"FILES","bucket_name":"source-files","jurisdiction":"eu"}],"env":{"staging":{"kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("c", 32) + `"}]},"empty":{}}}`
			if format == "jsonc" {
				config = "// source resources\n" + config
			}
			if format == "toml" {
				config = "main = 'index.ts'\n[[kv_namespaces]]\nbinding = 'CACHE'\nid = '" + strings.Repeat("b", 32) + "'\n[[d1_databases]]\nbinding = 'DB'\ndatabase_id = '11111111-2222-4333-8444-555555555555'\n[[r2_buckets]]\nbinding = 'FILES'\nbucket_name = 'source-files'\njurisdiction = 'eu'\n[[env.staging.kv_namespaces]]\nbinding = 'CACHE'\nid = '" + strings.Repeat("c", 32) + "'\n[env.empty]\n"
			}
			for _, environment := range []string{"", "staging", "empty"} {
				p := Params{SourceID: strings.Repeat("a", 64), Target: target, Root: ".", Config: "wrangler." + format, Environment: environment}
				result, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
				data, _ := json.Marshal(result.Params)
				var decoded map[string]json.RawMessage
				_ = json.Unmarshal(data, &decoded)
				var resources []map[string]string
				_ = json.Unmarshal(decoded["resources"], &resources)
				want := 3
				if environment == "staging" {
					want = 1
				}
				if environment == "empty" {
					want = 0
				}
				if err != nil || len(result.Blocked) != 0 || len(result.Review) != 0 || len(resources) != want {
					t.Fatalf("%s/%s/%s lost resources: %s blocked=%v review=%v err=%v", target, format, environment, data, result.Blocked, result.Review, err)
				}
				if want > 0 && (resources[0]["type"] != "kv_namespace" || resources[0]["resource"] != strings.Repeat(map[bool]string{true: "c", false: "b"}[environment == "staging"], 32)) {
					t.Fatalf("incorrect resource mapping: %s", data)
				}
			}
		}
	}
}

func TestSourceResourcesRejectLossAndReviewDevelopmentMetadata(t *testing.T) {
	for _, config := range []string{
		`{"kv_namespaces":null}`, `{"kv_namespaces":[{}]}`, `{"kv_namespaces":[{"binding":"CACHE","id":42}]}`,
		`{"kv_namespaces":[{"binding":"CACHE","preview_id":"` + strings.Repeat("b", 32) + `"}]}`,
		`{"kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `","future":true}]}`,
		`{"kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `","remote":"false"}]}`,
		`{"r2_buckets":[{"binding":"FILES","bucket_name":"source-files","jurisdiction":"unknown"}]}`,
		`{"kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `"}],"r2_buckets":[{"binding":"CACHE","bucket_name":"source-files"}]}`,
	} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
		if err != nil || len(r.Blocked) == 0 || len(r.Params.Resources) != 0 {
			t.Fatalf("lossy resources accepted: %s %+v %v", config, r, err)
		}
	}
	config := `{"main":"index.ts","kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `","preview_id":"` + strings.Repeat("c", 32) + `","remote":false}],"d1_databases":[{"binding":"DB","database_id":"11111111-2222-4333-8444-555555555555","database_name":"source-db","migrations_dir":"migrations","jurisdiction":"eu"}]}`
	p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
	r, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
	if err != nil || len(r.Blocked) != 0 || len(r.Review) != 4 || len(r.Params.Resources) != 2 || r.Params.Resources[0].Resource != strings.Repeat("b", 32) || r.Params.Resources[1].Jurisdiction != "" {
		t.Fatal("development metadata changed cloud bindings", r, err)
	}
	for _, other := range []string{`"services":[{"binding":"CACHE","service":"api"}]`, `"queues":{"producers":[{"binding":"CACHE","queue":"jobs"}]}`, `"assets":{"directory":"public","binding":"CACHE"}`} {
		r, err := inspect([]File{{Name: p.Config, Data: []byte(strings.TrimSuffix(config, "}") + "," + other + "}")}}, p)
		if err != nil || len(r.Blocked) == 0 || validateParams(r.Params) == nil {
			t.Fatal("cross-type collision accepted", other, r, err)
		}
	}
	for _, raw := range []string{`null`, `{"name":"CACHE","type":"kv_namespace","resource":"` + strings.Repeat("b", 32) + `","jurisdiction":null}`, `{"name":"CACHE","type":"kv_namespace","resource":"` + strings.Repeat("b", 32) + `","future":true}`} {
		var value ResourceParams
		if json.Unmarshal([]byte(raw), &value) == nil {
			t.Fatal("persisted extension or null silently lost", raw)
		}
	}
}

func TestBuildResourcesUseTrustedSourceAndNotArtifactIdentity(t *testing.T) {
	for _, target := range []string{"workers", "pages"} {
		s, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		m := New(s)
		executor := &resourceSourceExecutor{}
		m.Executor = executor
		source, err := m.Import(sourceZIP(t, map[string]string{"index.ts": "export default {}", "wrangler.json": `{"main":"index.ts","kv_namespaces":[{"binding":"CACHE","id":"` + strings.Repeat("b", 32) + `"}]}`}))
		if err != nil {
			t.Fatal(err)
		}
		inspection, err := m.Inspect(Params{SourceID: source.ID, Target: target, Root: ".", Config: "wrangler.json"})
		if err != nil {
			t.Fatal(err)
		}
		inspection.Params.Resources = []ResourceParams{{Name: "INJECTED", Type: "kv_namespace", Resource: strings.Repeat("c", 32)}}
		tm, err := tasks.Open(s)
		if err != nil {
			t.Fatal(err)
		}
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
		if task.State != "succeeded" || err != nil || len(result.Receipt.Params.Resources) != 1 || result.Receipt.Params.Resources[0].Name != "CACHE" || result.Receipt.Params.Resources[0].Resource != strings.Repeat("b", 32) {
			t.Fatal("untrusted resources replaced source", target, task, err)
		}
		if len(executor.params.Resources) != 1 || executor.params.Resources[0].Name != "CACHE" {
			t.Fatal("executor received untrusted resource defaults")
		}
		want := ""
		if target == "workers" {
			want = cloudflareapi.WorkerBundleHash(*result.Bundle)
		} else {
			want = cloudflareapi.PagesArtifactHash(*result.Artifact)
		}
		if result.Receipt.ArtifactSHA256 != want {
			t.Fatal("resources changed code artifact identity")
		}
		tm.Close()
		s.Close()
	}
}

type resourceSourceExecutor struct{ params Params }

func (*resourceSourceExecutor) Status(context.Context) ExecutorStatus {
	return ExecutorStatus{Ready: true, Image: "sha256:" + strings.Repeat("a", 64), Wrangler: WranglerVersion}
}
func (e *resourceSourceExecutor) Build(ctx context.Context, id, image string, input []byte, phase func(string) error) ([]byte, string, error) {
	reader := tar.NewReader(bytes.NewReader(input))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		if header.Name == "request.json" {
			var request struct {
				Params Params `json:"params"`
			}
			if err := json.NewDecoder(reader).Decode(&request); err != nil {
				return nil, "", err
			}
			e.params = request.Params
		}
	}
	result := Result{}
	if e.params.Target == "workers" {
		bundle := cloudflareapi.SingleWorkerBundle("index.js", "export default {}")
		result.Bundle = &bundle
	} else {
		result.Artifact = &cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}
	}
	data, err := json.Marshal(result)
	return data, "", err
}
