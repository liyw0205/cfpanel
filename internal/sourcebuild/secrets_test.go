package sourcebuild

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestBuildSecretsValidationAndTransientTar(t *testing.T) {
	secrets := []Secret{{Name: "NPM_TOKEN", Value: "fixture-build-secret"}, {Name: "PRIVATE_REGISTRY_KEY", Value: "multiline\nfixture"}}
	if err := ValidateSecrets(secrets); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"PATH", "HOME", "NODE_OPTIONS", "BASH_ENV", "LD_PRELOAD", "npm_config_userconfig", "CLOUDFLARE_API_TOKEN", "CF_ACCOUNT_ID", "invalid-name"} {
		if !errors.Is(ValidateSecrets([]Secret{{Name: name, Value: secrets[0].Value}}), ErrSecrets) {
			t.Fatal("reserved name accepted", name)
		}
	}
	for _, value := range []string{"", "short", "        ", "fixture\x00secret", strings.Repeat("a", 4097)} {
		if !errors.Is(ValidateSecrets([]Secret{{Name: "NPM_TOKEN", Value: value}}), ErrSecrets) {
			t.Fatal("invalid secret accepted")
		}
	}
	if ValidateSecrets(append(secrets, secrets[0])) == nil {
		t.Fatal("duplicate secret accepted")
	}
	data, err := sourceTar([]File{{Name: "index.ts", Data: []byte("export default {}")}}, Params{Target: "workers"}, json.RawMessage(`{}`), secrets...)
	if err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(reader)
		if header.Name == "request.json" {
			var request struct {
				Secrets []Secret `json:"secrets"`
				Params  Params   `json:"params"`
			}
			if json.Unmarshal(content, &request) != nil || len(request.Secrets) != 2 || request.Secrets[0] != secrets[0] {
				t.Fatal("task-local input missing")
			}
			params, _ := json.Marshal(request.Params)
			if strings.Contains(string(params), secrets[0].Value) {
				t.Fatal("secret entered build parameters")
			}
		} else if strings.Contains(string(content), secrets[0].Value) {
			t.Fatal("secret entered source files")
		}
	}
}

func TestBuildLogRedactsValuesEncodingsAndClippedSuffix(t *testing.T) {
	secrets := []Secret{{Name: "NPM_TOKEN", Value: "private fixture+/\"\nkey"}}
	for _, value := range secretForms(secrets) {
		log := redactBuildLog("compiler: "+value+" complete", secrets)
		if strings.Contains(log, value) || !strings.Contains(log, "[redacted]") {
			t.Fatal("secret form not redacted", log)
		}
		log = redactBuildLog("compiler: "+value[:len(value)-1], secrets)
		if strings.Contains(log, value[:len(value)-1]) || !strings.Contains(log, "[redacted]") {
			t.Fatal("truncated secret leaked", log)
		}
	}
	log := redactBuildLog(strings.Repeat(".", (64<<10)-4)+secrets[0].Value+strings.Repeat(".", 1024), secrets)
	if strings.Contains(log, "priv") || !strings.Contains(log, "[log truncated]") {
		t.Fatal("redaction occurred after clipping")
	}
	if !containsBuildSecret([]byte("bundle contains "+secrets[0].Value), secretForms(secrets)) || containsBuildSecret([]byte("export default {}"), secretForms(secrets)) {
		t.Fatal("artifact secret detection")
	}
}
