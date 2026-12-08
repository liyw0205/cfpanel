package cloudflareapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPagesAssetHashMatchesOfficialBLAKE3Protocol(t *testing.T) {
	// Vectors independently generated with Wrangler's hash-wasm BLAKE3 implementation.
	for _, tc := range []struct{ name, content, expected string }{
		{"index.html", "hello", "a2b82584e50075886b08927390f2f573"},
		{"image.png", "hello", "2739e70937f16e2eb481b5a8e7f742df"},
		{"robots.txt", "", "f9bc91770fa5e997cbd47fba833629fc"},
		{"x.js", "console.log(1)", "57368e4cf530bde37181ac2df88342ba"},
	} {
		if got := PagesAssetHash(PagesFile{Name: tc.name, Content: []byte(tc.content)}); got != tc.expected {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
}

func TestPagesArchiveExplicitRootAndSourceRejection(t *testing.T) {
	pack := func(names ...string) []byte {
		var data bytes.Buffer
		archive := zip.NewWriter(&data)
		for _, name := range names {
			part, err := archive.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = part.Write([]byte("fixture"))
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	artifact, err := ParsePagesArchive(pack("source/package.json", "source/dist/index.html", "source/dist/.well-known/security.txt"), "source/dist")
	if err != nil || len(artifact.Files) != 2 || artifact.Files[0].Name != "index.html" {
		t.Fatalf("explicit root: %+v %v", artifact, err)
	}
	for _, names := range [][]string{{"../escape.html"}, {"functions/a.js"}, {"_worker.js"}, {".env"}, {"index.html", "index.html"}, {"assets", "assets/a.js"}} {
		if _, err := ParsePagesArchive(pack(names...), ""); err == nil {
			t.Errorf("accepted %v", names)
		}
	}
	if _, err := ParsePagesArchive(pack("dist/index.html"), "missing"); err == nil {
		t.Fatal("missing output directory accepted")
	}
}

func TestPagesUploadUsesJWTAndPreservesSpecialFiles(t *testing.T) {
	accountID, token, jwt := strings.Repeat("a", 32), "fixture-api-token", "fixture-upload-jwt"
	artifact := PagesArtifact{Files: []PagesFile{{Name: "index.html", Content: []byte("hello")}, {Name: "copy.html", Content: []byte("hello")}, {Name: "_headers", Content: []byte("/*\n X-Fixture: yes")}, {Name: "_redirects", Content: []byte("/old /new 301")}}}
	hash, calls, uploaded := PagesAssetHash(artifact.Files[0]), []string{}, 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		want := token
		if strings.HasPrefix(r.URL.Path, "/pages/assets/") {
			want = jwt
		}
		if r.Header.Get("Authorization") != "Bearer "+want {
			t.Errorf("wrong credential for %s", r.URL.Path)
		}
		var result any = map[string]any{}
		switch r.URL.Path {
		case "/accounts/" + accountID + "/pages/projects/fixture/upload-token":
			result = map[string]string{"jwt": jwt}
		case "/pages/assets/check-missing":
			var input struct {
				Hashes []string `json:"hashes"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			if len(input.Hashes) != 1 || input.Hashes[0] != hash {
				t.Error("special files entered asset manifest or duplicate hash uploaded")
			}
			result = []string{hash}
		case "/pages/assets/upload":
			var input []struct {
				Key, Value string
				Base64     bool
				Metadata   struct{ ContentType string }
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			if len(input) != 1 || input[0].Key != hash || input[0].Value != base64.StdEncoding.EncodeToString([]byte("hello")) || !input[0].Base64 || !strings.HasPrefix(input[0].Metadata.ContentType, "text/html") {
				t.Errorf("bad payload %+v", input)
			}
			uploaded++
		case "/pages/assets/upsert-hashes":
		case "/accounts/" + accountID + "/pages/projects/fixture/deployments":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			if !strings.Contains(r.FormValue("manifest"), "/copy.html") || strings.Contains(r.FormValue("manifest"), "_headers") || r.FormValue("branch") != "preview" {
				t.Error("bad manifest or environment")
			}
			for _, key := range []string{"_headers", "_redirects"} {
				if _, _, err := r.FormFile(key); err != nil {
					t.Error("missing special file", key)
				}
			}
			result = map[string]string{"id": "fixture-deployment"}
		default:
			t.Error("unexpected request", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	manifest, err := client.UploadPagesAssets(context.Background(), token, accountID, "fixture", artifact, nil)
	if err != nil || uploaded != 1 || len(manifest) != 2 {
		t.Fatalf("upload: %v %v", manifest, err)
	}
	if _, err := client.CreatePagesDeployment(context.Background(), token, accountID, "fixture", "preview", "CFPanel "+strings.Repeat("a", 24), strings.Repeat("b", 64), manifest, artifact); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 5 {
		t.Fatalf("unexpected calls %v", calls)
	}
}

func TestPagesSummaryNeverReturnsEnvironmentValues(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"result":{"id":"project-1","name":"fixture","production_branch":"main","source":null,"uses_functions":null,"canonical_deployment":null,"latest_deployment":null,"deployment_configs":{"production":{"env_vars":{"SECRET":{"type":"secret_text","value":"private-value"},"NORMAL":{"type":"plain_text","value":"private-normal"}},"kv_namespaces":{"KV":{"namespace_id":"persistent-resource"}}},"preview":{"env_vars":{"OTHER":{"type":"plain_text","value":"preview-value"}}}}}}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	project, err := client.ReadPagesProject(context.Background(), "fixture-token", accountID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(project)
	for _, secret := range []string{"private-value", "private-normal", "preview-value"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("value leaked", secret)
		}
	}
	if len(project.Environments["production"].Variables) != 2 || project.Environments["production"].BindingCounts["kv_namespaces"] != 1 || project.Environments["preview"].Variables[0].Name != "OTHER" {
		t.Fatalf("summary: %+v", project)
	}
	if !project.FunctionsKnown || project.HasFunctions {
		t.Fatalf("empty project should be safe for static deploy: %+v", project)
	}
}

func TestPagesFunctionSafetyAndDeploymentFingerprint(t *testing.T) {
	accountID := strings.Repeat("c", 32)
	payload := `{"success":true,"result":{"id":"project-1","name":"fixture","production_branch":"main","source":null,"uses_functions":null,"deployment_configs":{"production":{},"preview":{}},"canonical_deployment":{"id":"deployment-1","uses_functions":null},"latest_deployment":{"id":"deployment-1","uses_functions":null}}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(payload)) }))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	read := func() PagesProject {
		t.Helper()
		project, err := client.ReadPagesProject(context.Background(), "fixture-token", accountID, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	first := read()
	if first.FunctionsKnown || first.HasFunctions {
		t.Fatalf("nullable Functions state with an existing deployment must be unknown: %+v", first)
	}
	payload = strings.Replace(payload, `"id":"deployment-1"`, `"id":"deployment-2"`, 2)
	second := read()
	if first.Fingerprint == second.Fingerprint {
		t.Fatal("fingerprint ignored a remote deployment identity change")
	}
	payload = strings.Replace(payload, `"uses_functions":null,"deployment_configs"`, `"uses_functions":true,"deployment_configs"`, 1)
	withFunctions := read()
	if !withFunctions.FunctionsKnown || !withFunctions.HasFunctions {
		t.Fatalf("project Functions flag was not detected: %+v", withFunctions)
	}
	payload = strings.Replace(payload, `"uses_functions":true,"deployment_configs"`, `"uses_functions":false,"deployment_configs"`, 1)
	payload = strings.Replace(payload, `"uses_functions":null}}`, `"uses_functions":true}}`, 1)
	deploymentFunctions := read()
	if !deploymentFunctions.HasFunctions {
		t.Fatalf("deployment Functions flag was not detected: %+v", deploymentFunctions)
	}
	payload = strings.Replace(payload, `"preview":{}`, `"preview":null`, 1)
	if _, err := client.ReadPagesProject(context.Background(), "fixture-token", accountID, "fixture"); err == nil {
		t.Fatal("incomplete environment config was treated as empty")
	}
}
