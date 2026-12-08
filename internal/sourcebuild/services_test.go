package sourcebuild

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestInspectServicesFormatsAndNonInheritedEnvironment(t *testing.T) {
	for _, format := range []string{"json", "jsonc", "toml"} {
		config := `{"main":"index.ts","services":[{"binding":"API","service":"api","entrypoint":"Api"}],"env":{"staging":{"services":[{"binding":"API","service":"api-staging"}]},"empty":{}}}`
		if format == "jsonc" {
			config = "// services\n" + config
		}
		if format == "toml" {
			config = "main = 'index.ts'\n[[services]]\nbinding = 'API'\nservice = 'api'\nentrypoint = 'Api'\n[[env.staging.services]]\nbinding = 'API'\nservice = 'api-staging'\n[env.empty]\n"
		}
		for _, env := range []string{"", "staging", "empty"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler." + format, Environment: env}
			result, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(result.Blocked) != 0 || len(result.Review) != 0 || validateParams(result.Params) != nil {
				t.Fatal(format, env, result, err)
			}
			want := []ServiceParams{{Name: "API", Service: "api", Entrypoint: "Api"}}
			if env == "staging" {
				want = []ServiceParams{{Name: "API", Service: "api-staging"}}
			}
			if env == "empty" {
				want = nil
			}
			if !reflect.DeepEqual(result.Params.Services, want) {
				t.Fatal("services inherited or lost", format, env, result.Params.Services)
			}
			var original map[string]any
			if json.Unmarshal(result.ConfigJSON, &original) != nil || original["services"] == nil {
				t.Fatal("executor config changed")
			}
		}
	}
}

func TestInspectServicesRejectsLossyOrAmbiguousMappings(t *testing.T) {
	for _, value := range []string{`null`, `{}`, `[{}]`, `[{"binding":"API","service":42}]`, `[{"binding":"API","service":"api","entrypoint":null}]`, `[{"binding":"API","service":"api","environment":"production"}]`, `[{"binding":"API","service":"api","future":true}]`, `[{"binding":"API","service":"api"},{"binding":"API","service":"other"}]`} {
		p := Params{SourceID: strings.Repeat("a", 64), Target: "workers", Root: ".", Config: "wrangler.json"}
		r, err := inspect([]File{{Name: p.Config, Data: []byte(`{"main":"index.ts","services":` + value + `}`)}}, p)
		if err != nil || len(r.Blocked) == 0 || len(r.Params.Services) != 0 {
			t.Fatal("unsafe mapping accepted", value, r, err)
		}
	}
	p := Params{Target: "workers", Entry: "index.ts", CompatibilityDate: "2026-01-01", Services: []ServiceParams{{Name: "API", Service: "api"}}}
	if validateParams(p) != nil {
		t.Fatal("valid service rejected")
	}
	p.Target = "pages"
	p.Output = "dist"
	if !errors.Is(validateParams(p), ErrInput) {
		t.Fatal("Pages service accepted")
	}
	p.Target = "workers"
	p.Services = append(p.Services, p.Services[0])
	if !errors.Is(validateParams(p), ErrInput) {
		t.Fatal("duplicate service accepted")
	}
	p.Services = p.Services[:1]
	p.Assets = assetParams()
	p.Assets.Binding = "API"
	if !errors.Is(validateParams(p), ErrInput) {
		t.Fatal("Assets service conflict accepted")
	}
}
