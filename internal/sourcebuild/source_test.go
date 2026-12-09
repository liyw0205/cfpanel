package sourcebuild

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func sourceZIP(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for name, content := range files {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(file, content); err != nil {
			t.Fatal(err)
		}
	}
	if writer.Close() != nil {
		t.Fatal("close ZIP")
	}
	return data.Bytes()
}

func TestSourceConfigurationFormatsAndExplicitEnvironment(t *testing.T) {
	for _, format := range []string{"toml", "json", "jsonc"} {
		t.Run(format, func(t *testing.T) {
			config := `{"name":"source-worker","main":"src/index.ts","compatibility_date":"2026-01-01","compatibility_flags":["nodejs_compat"],"build":{"command":"npm run custom"},"kv_namespaces":[{"binding":"KV","id":"existing"}],"env":{"staging":{"main":"src/staging.ts","vars":{"NAME":"staging"},"build":{"command":"npm run staging"}}}}`
			if format == "toml" {
				config = "name = 'source-worker'\nmain = 'src/index.ts'\ncompatibility_date = '2026-01-01'\ncompatibility_flags = ['nodejs_compat']\n[build]\ncommand = 'npm run custom'\n[[kv_namespaces]]\nbinding = 'KV'\nid = 'existing'\n[env.staging]\nmain = 'src/staging.ts'\n[env.staging.build]\ncommand = 'npm run staging'\n[env.staging.vars]\nNAME = 'staging'\n"
			}
			if format == "jsonc" {
				config = "// comment\n" + strings.TrimSuffix(config, "}") + ",}"
			}
			files, err := archiveFiles(sourceZIP(t, map[string]string{"repo/wrangler." + format: config, "repo/src/index.ts": "export default {}", "repo/package-lock.json": "{}"}))
			if err != nil {
				t.Fatal(err)
			}
			result, err := inspect(files, Params{SourceID: strings.Repeat("a", 64), Root: "repo", Config: "wrangler." + format, Environment: "staging", Target: "workers"})
			if err != nil || result.Params.Entry != "src/staging.ts" || result.Params.Command != "npm run staging" || !result.Params.Install || len(result.Review) != 0 || len(result.Variables) != 1 || result.Variables[0].Name != "NAME" || result.Variables[0].Value != "staging" || len(result.Params.Resources) != 0 || len(result.Blocked) != 0 {
				t.Fatalf("inspection: %+v %v", result, err)
			}
			var canonical map[string]any
			_ = json.Unmarshal(result.ConfigJSON, &canonical)
			if canonical["kv_namespaces"] == nil || object(object(canonical["env"])["staging"])["vars"] == nil || canonical["build"] != nil || object(object(canonical["env"])["staging"])["build"] != nil {
				t.Fatal("unknown config dropped or custom build would repeat")
			}
			if _, err := inspect(files, Params{SourceID: strings.Repeat("a", 64), Root: "repo", Config: "wrangler." + format, Environment: "missing", Target: "workers"}); !errors.Is(err, ErrInput) {
				t.Fatal("missing environment accepted")
			}
		})
	}
}
func slicesContains(values []string, prefix string) bool {
	for _, value := range values {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func TestSourceArchiveRejectsUnsafePathsAndDependencies(t *testing.T) {
	for _, name := range []string{"../escape", "/absolute", "C:/escape", "a\\b", ".git/config", "node_modules/package.json", "src/.env.production", ".env", ".dev.vars", "src/.dev.vars.staging", ".cfpanel-build.json"} {
		if _, err := archiveFiles(sourceZIP(t, map[string]string{name: "fixture"})); !errors.Is(err, ErrArchive) {
			t.Fatalf("accepted %s", name)
		}
	}
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	header := &zip.FileHeader{Name: "link"}
	header.SetMode(os.ModeSymlink | 0600)
	file, _ := writer.CreateHeader(header)
	_, _ = io.WriteString(file, "/etc/passwd")
	_ = writer.Close()
	if _, err := archiveFiles(data.Bytes()); !errors.Is(err, ErrArchive) {
		t.Fatal("symlink accepted")
	}
	if _, err := archiveFiles(sourceZIP(t, map[string]string{"path": "file", "path/child": "child"})); !errors.Is(err, ErrArchive) {
		t.Fatal("file/directory collision accepted")
	}
	if _, err := archiveFiles(sourceZIP(t, map[string]string{".env.example": "placeholder", "src/index.ts": "export default {}"})); err != nil {
		t.Fatal(err)
	}
}

type fixtureExecutor struct {
	t     *testing.T
	calls int
	fail  bool
	wait  bool
	image string
}

func (e *fixtureExecutor) Status(context.Context) ExecutorStatus {
	return ExecutorStatus{Ready: true, Image: "sha256:" + strings.Repeat("a", 64), Wrangler: WranglerVersion}
}
func (e *fixtureExecutor) Build(ctx context.Context, id, image string, input []byte, phase func(string) error) ([]byte, string, error) {
	e.calls++
	e.image = image
	reader := tar.NewReader(bytes.NewReader(input))
	seen := map[string]bool{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			e.t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg || !strings.HasPrefix(header.Name, "source/") && header.Name != "request.json" {
			e.t.Fatal("unconfined build payload")
		}
		seen[header.Name] = true
	}
	if !seen["request.json"] || !seen["source/src/index.ts"] {
		e.t.Fatal("source missing from executor")
	}
	if err := phase("building_source_container"); err != nil {
		return nil, "", err
	}
	if e.wait {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	if e.fail {
		return nil, "fixture build failed", errors.New("compiler failed")
	}
	data, _ := json.Marshal(Result{Bundle: ptrBundle(cloudflareapi.SingleWorkerBundle("index.js", "export default {fetch(){return new Response('built')}}"))})
	return data, "fixture compiler finished", nil
}
func ptrBundle(bundle cloudflareapi.WorkerBundle) *cloudflareapi.WorkerBundle { return &bundle }

func TestSourceBuildCacheProvenanceAndNoReplay(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	manager := New(s)
	executor := &fixtureExecutor{t: t}
	manager.Executor = executor
	source, err := manager.Import(sourceZIP(t, map[string]string{"src/index.ts": "export default {}", "wrangler.toml": "main = 'src/index.ts'\ncompatibility_date = '2026-01-01'"}))
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := manager.Inspect(Params{SourceID: source.ID, Root: ".", Config: "wrangler.toml", Target: "workers"})
	if err != nil {
		t.Fatal(err)
	}
	tm, err := tasks.Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	task, err := tm.Start("apps.source.build", "source-build", "key", inspection.Params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return manager.Build(ctx, run, inspection.Params)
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
	if task.State != "succeeded" || task.Result["artifactReady"] != true || task.Result["deployed"] != false || executor.calls != 1 {
		t.Fatalf("task %+v", task)
	}
	result, err := manager.Result(task.ID)
	if result.Receipt.Origin == nil || result.Receipt.Origin.Type != "zip" {
		t.Fatal("ZIP origin not retained in build receipt")
	}
	if err != nil || result.Receipt.Params.SourceID != source.ID || result.Receipt.Image != executor.image || result.Receipt.Wrangler != WranglerVersion || result.Receipt.ArtifactSHA256 != cloudflareapi.WorkerBundleHash(*result.Bundle) {
		t.Fatal("missing provenance", result, err)
	}
	if _, err = tm.Start("apps.source.build", "source-build", "key", inspection.Params, func(context.Context, *tasks.Run) (map[string]any, error) {
		t.Fatal("replayed source scripts")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	reopened := New(s)
	restored, err := reopened.Result(task.ID)
	if err != nil || restored.Receipt.ArtifactSHA256 != result.Receipt.ArtifactSHA256 {
		t.Fatal("result not retained after reopen")
	}
	data, _ := s.Read("tasks/"+task.ID+".json", 1<<20)
	if bytes.Contains(data, []byte("export default")) {
		t.Fatal("artifact leaked to task log")
	}
	for i := 0; i < maxCached+2; i++ {
		_, err := manager.Import(sourceZIP(t, map[string]string{"index.js": strings.Repeat("x", i+1)}))
		if err != nil {
			t.Fatal(err)
		}
	}
	items, _ := os.ReadDir(s.Path("source-build/sources"))
	if len(items) > maxCached {
		t.Fatal("unbounded source cache")
	}
	if _, err := manager.Result("../escape"); !errors.Is(err, ErrInput) {
		t.Fatal("result traversal accepted")
	}
	if err := os.Chtimes(s.Path("source-build/results/"+task.ID), time.Now().Add(-25*time.Hour), time.Now().Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Result(task.ID); !errors.Is(err, ErrMissing) {
		t.Fatal("expired artifact accepted")
	}
}

func TestSourceBuildCancellationDoesNotReturnArtifact(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	manager := New(s)
	manager.Executor = &fixtureExecutor{t: t, wait: true}
	source, err := manager.Import(sourceZIP(t, map[string]string{"src/index.ts": "export default {}"}))
	if err != nil {
		t.Fatal(err)
	}
	params := Params{SourceID: source.ID, Target: "workers", Root: ".", Entry: "src/index.ts", CompatibilityDate: "2026-01-01"}
	tm, err := tasks.Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	task, err := tm.Start("apps.source.build", "source-build", "", params, func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return manager.Build(ctx, run, params)
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		task, _ = tm.Get(task.ID)
		if task.Phase == "building_source_container" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := tm.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		task, _ = tm.Get(task.ID)
		if task.State == "cancelled" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if task.State != "cancelled" || task.Result["artifactReady"] == true {
		t.Fatal("cancelled build yielded artifact", task)
	}
}

func TestDockerHasNoHostMountOrInheritedCredentials(t *testing.T) {
	for _, value := range []string{"TOKEN=plaintext npm run build", `CLOUDFLARE_API_TOKEN="plaintext" npm run build`, `echo '{"password":"plaintext"}'`} {
		if err := validateParams(Params{Target: "workers", Entry: "index.ts", Command: value, CompatibilityDate: "2026-01-01"}); !errors.Is(err, ErrInput) {
			t.Fatal("literal build secret accepted for logging")
		}
	}
	for _, value := range []string{"TOKEN=plaintext", "Authorization: Bearer plaintext", `{"CLOUDFLARE_API_TOKEN":"plaintext"}`, `{'password':'plaintext'}`} {
		if redacted := secretField.ReplaceAllString(value, "${1}[redacted]"); strings.Contains(redacted, "plaintext") || !strings.Contains(redacted, "[redacted]") {
			t.Fatal("build log secret not redacted")
		}
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "must-not-inherit")
	t.Setenv("DOCKER_HOST", "tcp://untrusted:2375")
	cmd := dockerCommand(context.Background(), "version")
	for _, value := range cmd.Env {
		if strings.Contains(value, "must-not-inherit") || strings.Contains(value, "DOCKER_HOST") {
			t.Fatal("inherited credential or Docker host")
		}
	}
	args := dockerArgs("fixture", "owner", "sha256:"+strings.Repeat("a", 64))
	joined := strings.Join(args, " ")
	for _, required := range []string{"--pull=never", "--user 1000:1000", "--read-only", "--cap-drop=ALL", "no-new-privileges", "--pids-limit 128", "--memory 768m", "--cpus 1", "--tmpfs /work", "sha256:"} {
		if !strings.Contains(joined, required) {
			t.Fatal("missing isolation", required)
		}
	}
	for _, arg := range args {
		if arg == "--volume" || arg == "--mount" || arg == "--privileged" || arg == "--env-file" {
			t.Fatal("host access", arg)
		}
	}
}
