package sourcebuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const BuilderImage = "cfpanel-source-builder:v1"
const WranglerVersion = "4.171.1"

var taskIDPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)
var imagePattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var secretField = regexp.MustCompile(`(?i)((?:api[_-]?token|authorization|secret|password|token)["']?\s*[=:]\s*["']?)(?:Bearer\s+)?[^\s,;"'}]+`)

func sha256sum(data []byte) [32]byte { return sha256.Sum256(data) }

type docker struct{ namespace string }

func newDocker(dir string) *docker {
	return &docker{namespace: fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))[:16]}
}
func dockerHost() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}
	return "unix:///var/run/docker.sock"
}
func dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"--host", dockerHost()}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	cmd.WaitDelay = 3 * time.Second
	return cmd
}
func (d *docker) Status(ctx context.Context) ExecutorStatus {
	result := ExecutorStatus{Message: ErrUnavailable.Error(), Wrangler: WranglerVersion}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := dockerCommand(ctx, "image", "inspect", "--format", "{{.Id}} {{index .Config.Labels \"io.cfpanel.wrangler\"}}", BuilderImage)
	var out boundedBuffer
	out.limit = 4096
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return result
	}
	fields := strings.Fields(out.String())
	if len(fields) != 2 || !imagePattern.MatchString(fields[0]) || fields[1] != WranglerVersion {
		return result
	}
	result.Ready, result.Image, result.Message = true, fields[0], "独立构建执行器已就绪"
	return result
}

type boundedBuffer struct {
	bytes.Buffer
	limit    int
	truncate bool
	overflow func()
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	n := len(data)
	remaining := b.limit - b.Len()
	if n > remaining {
		_, _ = b.Buffer.Write(data[:remaining])
		if b.truncate {
			return n, nil
		}
		if b.overflow != nil {
			b.overflow()
		}
		return remaining, errors.New("build output exceeds limit")
	}
	return b.Buffer.Write(data)
}

func dockerArgs(name, namespace, image string) []string {
	return []string{"run", "--rm", "--pull=never", "--name", name, "--label", "io.cfpanel.build-owner=" + namespace, "--user", "1000:1000", "--read-only", "--cap-drop=ALL", "--security-opt", "no-new-privileges", "--pids-limit", "128", "--memory", "768m", "--memory-swap", "768m", "--cpus", "1", "--tmpfs", "/work:rw,nosuid,nodev,size=536870912,uid=1000,gid=1000", "--tmpfs", "/tmp:rw,nosuid,nodev,size=67108864,uid=1000,gid=1000", "--workdir", "/work", "--env", "HOME=/work/home", "--env", "CI=true", "--env", "WRANGLER_SEND_METRICS=false", "--env", "npm_config_cache=/work/.npm", "--interactive", image, "node", "/opt/cfpanel-tools/build.mjs"}
}
func (d *docker) Build(ctx context.Context, id, image string, input []byte, phase func(string) error) ([]byte, string, error) {
	if !taskIDPattern.MatchString(id) || !imagePattern.MatchString(image) {
		return nil, "", ErrInput
	}
	name := "cfpanel-build-" + d.namespace + "-" + id
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := dockerCommand(cleanup, "rm", "--force", name)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		_ = cmd.Run()
	}()
	if err := phase("building_source_container"); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := dockerCommand(ctx, dockerArgs(name, d.namespace, image)...)
	var output, logs boundedBuffer
	output.limit, output.overflow = 90<<20, cancel
	logs.limit, logs.truncate = 64<<10, true
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &output, &logs
	err := cmd.Run()
	text := strings.ToValidUTF8(logs.String(), "?")
	text = secretField.ReplaceAllString(text, "${1}[redacted]")
	return output.Bytes(), text, err
}
