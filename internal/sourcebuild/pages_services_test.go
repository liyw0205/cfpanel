package sourcebuild

import (
	"reflect"
	"strings"
	"testing"
)

func TestPagesSourceServicesFormatsAndEnvironmentIsolation(t *testing.T) {
	for _, format := range []string{"toml", "json", "jsonc"} {
		config := `{"pages_build_output_dir":"dist","services":[{"binding":"API","service":"api","entrypoint":"Api"}],"env":{"preview":{"services":[{"binding":"API","service":"api-preview"}]},"empty":{}}}`
		if format == "jsonc" {
			config = "// Pages services\n" + config
		}
		if format == "toml" {
			config = "pages_build_output_dir = 'dist'\n[[services]]\nbinding = 'API'\nservice = 'api'\nentrypoint = 'Api'\n[[env.preview.services]]\nbinding = 'API'\nservice = 'api-preview'\n[env.empty]\n"
		}
		for _, environment := range []string{"", "preview", "empty"} {
			p := Params{SourceID: strings.Repeat("a", 64), Target: "pages", Root: ".", Config: "wrangler." + format, Environment: environment}
			result, err := inspect([]File{{Name: p.Config, Data: []byte(config)}}, p)
			if err != nil || len(result.Blocked) != 0 || len(result.Review) != 0 || validateParams(result.Params) != nil {
				t.Fatalf("%s/%s: %+v %v", format, environment, result, err)
			}
			want := []ServiceParams{{Name: "API", Service: "api", Entrypoint: "Api"}}
			if environment == "preview" {
				want = []ServiceParams{{Name: "API", Service: "api-preview"}}
			}
			if environment == "empty" {
				want = nil
			}
			if !reflect.DeepEqual(result.Params.Services, want) {
				t.Fatalf("%s/%s: service defaults lost or inherited: %+v", format, environment, result.Params.Services)
			}
		}
	}
}
