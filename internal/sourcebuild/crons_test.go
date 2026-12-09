package sourcebuild

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestInspectCronsFormatsAndWholeObjectInheritance(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","triggers":{"crons":["0 0 * * mon"]},"env":{"inherited":{},"staging":{"triggers":{"crons":["*/5 * * * *"]}},"empty":{"triggers":{"crons":[]}},"object":{"triggers":{}}}}`
		if format == "jsonc" {
			config = "// Cron fixture\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[triggers]\ncrons = ['0 0 * * mon']\n[env.inherited]\n[env.staging.triggers]\ncrons = ['*/5 * * * *']\n[env.empty.triggers]\ncrons = []\n[env.object.triggers]\n"
		}
		for _, env := range []string{"", "inherited", "staging", "empty", "object"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: env, CronTriggers: &CronParams{Crons: []string{"1 1 * * *"}}}
			r, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(r.Blocked) != 0 || validateParams(r.Params) != nil {
				t.Fatal(format, env, r, err)
			}
			want := &CronParams{Crons: []string{"0 0 * * MON"}}
			if env == "staging" {
				want = &CronParams{Crons: []string{"*/5 * * * *"}}
			}
			if env == "empty" {
				want = &CronParams{Crons: []string{}}
			}
			if env == "object" {
				want = nil
			}
			if !reflect.DeepEqual(r.Params.CronTriggers, want) {
				t.Fatal("triggers were deep-merged or untrusted input retained", format, env, r.Params.CronTriggers)
			}
		}
	}
	p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json", CronTriggers: &CronParams{Crons: []string{"1 1 * * *"}}}
	r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts"}`)}}, p)
	if err != nil || r.Params.CronTriggers != nil {
		t.Fatal("missing source retained client cron input", r, err)
	}
}

func TestInspectCronsRejectsLossyMappingsAndPages(t *testing.T) {
	for _, value := range []string{`null`, `[]`, `{"crons":null}`, `{"crons":"0 0 * * *"}`, `{"crons":[42]}`, `{"crons":["bad"]}`, `{"crons":["0 0 * * *","0 0 * * *"]}`, `{"crons":[],"future":true}`} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","triggers":` + value + `}`)}}, p)
		if err != nil || len(r.Blocked) == 0 || r.Params.CronTriggers != nil {
			t.Fatal("lossy cron source accepted", value, r, err)
		}
	}
	for _, value := range []string{`{}`, `{"crons":null}`, `{"crons":[],"future":true}`, `{"crons":["0 0 * * mon"]}`} {
		var p CronParams
		if json.Unmarshal([]byte(value), &p) == nil {
			t.Fatal("untrusted params accepted", value)
		}
	}
	p := Params{Target: "pages", Output: "dist", CronTriggers: &CronParams{Crons: []string{}}}
	if validateParams(p) == nil {
		t.Fatal("Pages accepted Worker Cron params")
	}
}

func TestBuildCronsReadsTrustedSourceAndPreservesArtifact(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         *CronParams
	}{
		{"configured", `{"main":"index.ts","triggers":{"crons":["0 0 * * mon"]}}`, &CronParams{Crons: []string{"0 0 * * MON"}}},
		{"empty", `{"main":"index.ts","triggers":{"crons":[]}}`, &CronParams{Crons: []string{}}},
		{"missing", `{"main":"index.ts"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			m := New(s)
			executor := &resourceSourceExecutor{}
			m.Executor = executor
			source, err := m.Import(sourceZIP(t, map[string]string{"index.ts": "export default {}", "wrangler.json": tc.config}))
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := m.Inspect(Params{SourceID: source.ID, Target: "workers", Root: ".", Config: "wrangler.json"})
			if err != nil {
				t.Fatal(err)
			}
			params := inspection.Params
			params.CronTriggers = &CronParams{Crons: []string{"1 1 * * *"}}
			tm, err := tasks.Open(s)
			if err != nil {
				t.Fatal(err)
			}
			defer tm.Close()
			task, err := tm.Start("apps.source.build", "source-build", "", params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return m.Build(ctx, run, params)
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
			if task.State != "succeeded" || err != nil || !reflect.DeepEqual(result.Receipt.Params.CronTriggers, tc.want) || !reflect.DeepEqual(executor.params.CronTriggers, tc.want) || result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
				t.Fatal("untrusted Cron input replaced source or changed code identity", task, result, err)
			}
			result.Receipt.Params.CronTriggers = &CronParams{Crons: []string{"0 0 * * mon"}}
			if ValidateReceipt(result.Receipt) == nil {
				t.Fatal("noncanonical Cron source receipt accepted")
			}
			result.Receipt.Params.CronTriggers = tc.want
			if tc.want != nil {
				result.Receipt.Params.Target = "pages"
				if ValidateReceipt(result.Receipt) == nil {
					t.Fatal("Pages accepted Worker Cron source receipt")
				}
			}
		})
	}
}
