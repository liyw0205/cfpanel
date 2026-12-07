package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

type releaseStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

func TestProjectVersionMetadataMatches(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimSpace(string(data))
	if !semver.IsValid(version) {
		t.Fatalf("invalid project VERSION: %q", version)
	}
	want := strings.TrimPrefix(version, "v")
	for _, name := range []string{"package.json", "package-lock.json"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "web", name))
			if err != nil {
				t.Fatal(err)
			}
			var metadata struct {
				Version  string `json:"version"`
				Packages map[string]struct {
					Version string `json:"version"`
				} `json:"packages"`
			}
			if err := json.Unmarshal(data, &metadata); err != nil {
				t.Fatal(err)
			}
			if metadata.Version != want {
				t.Errorf("%s version = %q, want %q from VERSION", name, metadata.Version, want)
			}
			if name == "package-lock.json" && metadata.Packages[""].Version != want {
				t.Errorf("lockfile root package version = %q, want %q from VERSION", metadata.Packages[""].Version, want)
			}
		})
	}
}

func TestReleaseWorkflowUsesPatchedGoVersionFile(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	module, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if module.Go == nil || !semver.IsValid("v"+module.Go.Version) || semver.Compare("v"+module.Go.Version, "v1.26.11") < 0 {
		t.Fatal("release Go version must include the Go 1.26.11 standard-library security fixes")
	}
	_, jobs := loadReleaseWorkflow(t)
	setups := 0
	for _, step := range jobs["build"].Steps {
		if strings.HasPrefix(step.Uses, "actions/setup-go@") {
			setups++
			if step.With["go-version-file"] != "go.mod" || step.With["go-version"] != "" {
				t.Error("release toolchain must follow the patched go.mod version without an override")
			}
		}
	}
	if setups != 1 {
		t.Fatal("release build must configure one patched Go toolchain")
	}
}

type releaseJob struct {
	Env      map[string]string `yaml:"env"`
	Outputs  map[string]string `yaml:"outputs"`
	Steps    []releaseStep     `yaml:"steps"`
	Strategy struct {
		Matrix struct {
			Include []struct {
				Target    string `yaml:"target"`
				GOOS      string `yaml:"goos"`
				GOARCH    string `yaml:"goarch"`
				GOARM     string `yaml:"goarm"`
				Extension string `yaml:"extension"`
			} `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
}

type releaseEvent struct {
	Tags     []string `yaml:"tags"`
	Branches []string `yaml:"branches"`
	Inputs   map[string]struct {
		Required bool   `yaml:"required"`
		Type     string `yaml:"type"`
	} `yaml:"inputs"`
}

func loadReleaseWorkflow(t *testing.T) (map[string]releaseEvent, map[string]releaseJob) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On   map[string]releaseEvent `yaml:"on"`
		Jobs map[string]releaseJob   `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow.On, workflow.Jobs
}

func TestReleaseWorkflowUsesHostPackagerBeforeCrossBuild(t *testing.T) {
	_, jobs := loadReleaseWorkflow(t)
	job := jobs["build"]
	for _, key := range []string{"GOOS", "GOARCH", "GOARM"} {
		if job.Env[key] != "" {
			t.Errorf("target %s leaked into the host packager build", key)
		}
	}
	hostBuilt, crossBuilt := false, false
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "-o build/package ./scripts/package") {
			for _, key := range []string{"GOOS", "GOARCH", "GOARM"} {
				if step.Env[key] != "" {
					t.Errorf("packager build sets target %s", key)
				}
			}
			hostBuilt = true
		}
		if step.Env["GOOS"] == "" && step.Env["GOARCH"] == "" {
			continue
		}
		crossBuilt = true
		if !hostBuilt || !strings.Contains(step.Run, "./build/package -binary") {
			t.Error("cross build must use a previously built host packager")
		}
		if strings.Contains(step.Run, "go run ") {
			t.Error("go run in target environment tries to execute a cross-compiled tool")
		}
	}
	if !hostBuilt || !crossBuilt {
		t.Fatal("missing host packager or target binary build")
	}
}

func TestReleaseWorkflowMatchesPackageTargetsAndLocalTestPolicy(t *testing.T) {
	on, jobs := loadReleaseWorkflow(t)
	if len(on) != 2 || len(on["push"].Tags) != 1 || on["push"].Tags[0] != "v*" || len(on["push"].Branches) != 0 {
		t.Error("release workflow must only allow version tag pushes and explicit tag dispatch")
	}
	dispatch := on["workflow_dispatch"]
	if len(dispatch.Inputs) != 1 || !dispatch.Inputs["tag"].Required || dispatch.Inputs["tag"].Type != "string" {
		t.Error("manual release recovery must require an existing tag")
	}
	seen := make(map[string]bool)
	for _, target := range jobs["build"].Strategy.Matrix.Include {
		if !packageTargets[target.Target] || seen[target.Target] {
			t.Errorf("unsupported or duplicate package target %q", target.Target)
		}
		seen[target.Target] = true
		wantTarget := target.GOOS + "-" + target.GOARCH
		if target.GOARCH == "arm" && target.GOARM == "7" {
			wantTarget += "v7"
		}
		wantExtension := ""
		if target.GOOS == "windows" {
			wantExtension = ".exe"
		}
		if target.Target != wantTarget || target.Extension != wantExtension {
			t.Errorf("target %q has inconsistent binary settings", target.Target)
		}
	}
	if len(seen) != len(packageTargets) {
		t.Error("release matrix does not cover every supported package target")
	}
	for name, job := range jobs {
		for _, step := range job.Steps {
			for _, command := range []string{"go test", "go vet", "run typecheck", "run test", "scripts/check.sh"} {
				if strings.Contains(step.Run, command) {
					t.Errorf("job %q runs local-only check %q", name, command)
				}
			}
		}
	}
	publish := ""
	for _, step := range jobs["publish"].Steps {
		publish += step.Run + "\n"
	}
	for _, command := range []string{"sha256sum --check", "SHA256SUMS", "gh release create", "./*.zip", "./*.zip.sha256", "--verify-tag", "--generate-notes"} {
		if !strings.Contains(publish, command) {
			t.Errorf("release publication is missing %q", command)
		}
	}
}

func TestReleaseRecoveryPinsAllJobsToValidatedTagCommit(t *testing.T) {
	_, jobs := loadReleaseWorkflow(t)
	validation := ""
	for _, step := range jobs["validate"].Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["ref"] != "${{ inputs.tag && format('refs/tags/{0}', inputs.tag) || github.ref }}" {
			t.Error("manual recovery must resolve a tag ref, not a branch or arbitrary expression")
		}
		if step.Run != "" {
			if step.Env["RELEASE_TAG"] != "${{ inputs.tag || github.ref_name }}" {
				t.Error("release tag must be passed as environment data")
			}
			validation += step.Run
		}
	}
	for _, required := range []string{`test "$version" = "$RELEASE_TAG"`, "git rev-parse HEAD", "revision=%s"} {
		if !strings.Contains(validation, required) {
			t.Error("missing validated version/commit output", required)
		}
	}
	if jobs["validate"].Outputs["revision"] != "${{ steps.version.outputs.revision }}" {
		t.Error("validated commit is not exported")
	}
	for _, name := range []string{"web", "build", "publish"} {
		checkouts := 0
		for _, step := range jobs[name].Steps {
			if strings.HasPrefix(step.Uses, "actions/checkout@") {
				checkouts++
				if step.With["ref"] != "${{ needs.validate.outputs.revision }}" {
					t.Error("release job is not pinned to the validated commit", name)
				}
			}
		}
		if checkouts != 1 {
			t.Error("release job needs exactly one checkout", name)
		}
	}
}

func TestReleaseWorkflowUsesVersionedReleaseNotes(t *testing.T) {
	_, jobs := loadReleaseWorkflow(t)
	checkedOut := false
	for _, step := range jobs["publish"].Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkedOut = true
		}
		if strings.Contains(step.Run, "gh release create") {
			if !checkedOut {
				t.Fatal("publish must check out versioned release notes before reading them")
			}
			for _, command := range []string{"$GITHUB_WORKSPACE/docs/releases/${VERSION}.md", `flags+=(--notes-file "$notes")`, "flags+=(--generate-notes)"} {
				if !strings.Contains(step.Run, command) {
					t.Errorf("versioned release publication is missing %q", command)
				}
			}
			return
		}
	}
	t.Fatal("missing release publication step")
}
