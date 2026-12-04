package cloudflared

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type Capabilities struct {
	JSON         bool `json:"json"`
	Login        bool `json:"login"`
	NoAutoUpdate bool `json:"noAutoUpdate"`
}
type Status struct {
	Installed      bool         `json:"installed"`
	Usable         bool         `json:"usable"`
	CurrentVersion string       `json:"currentVersion"`
	Platform       string       `json:"platform"`
	BinaryMode     string       `json:"binaryMode"`
	Capabilities   Capabilities `json:"capabilities"`
	Error          string       `json:"error,omitempty"`
}

var versionPattern = regexp.MustCompile(`(?i)cloudflared version (v?[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?)`)

func ParseVersion(output string) (string, error) {
	m := versionPattern.FindStringSubmatch(output)
	if len(m) != 2 || !ValidTag(m[1]) {
		return "", errors.New("cannot parse cloudflared version")
	}
	return strings.TrimPrefix(m[1], "v"), nil
}

type boundedBuffer struct {
	buffer bytes.Buffer
	Limit  int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.Limit {
		return 0, errors.New("command output exceeds limit")
	}
	return b.buffer.Write(p)
}

func command(ctx context.Context, binary string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	out := &boundedBuffer{Limit: 1 << 20}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cloudflared command failed; verify credentials, permissions and CLI compatibility")
	}
	return out.buffer.Bytes(), nil
}

func ValidatePlatform(binary string) error {
	info, err := os.Lstat(binary)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() > MaxBinarySize {
		return errors.New("binary must be a regular executable file within size limit")
	}
	f, err := elf.Open(binary)
	if err != nil {
		return errors.New("binary is not a supported ELF executable")
	}
	defer f.Close()
	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64, "arm": elf.EM_ARM, "386": elf.EM_386}[runtime.GOARCH]
	if want == 0 || f.Machine != want {
		return errors.New("binary architecture does not match this host")
	}
	if b, err := buildinfo.ReadFile(binary); err == nil {
		for _, setting := range b.Settings {
			if setting.Key == "GOOS" && setting.Value != runtime.GOOS {
				return fmt.Errorf("binary OS %s does not match host %s", setting.Value, runtime.GOOS)
			}
		}
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "android" {
		return errors.New("unsupported binary platform")
	}
	return nil
}

func InspectBinary(ctx context.Context, binary string) (string, Capabilities, error) {
	if err := ValidatePlatform(binary); err != nil {
		return "", Capabilities{}, err
	}
	out, err := command(ctx, binary, "--version")
	if err != nil {
		return "", Capabilities{}, err
	}
	version, err := ParseVersion(string(out))
	if err != nil {
		return "", Capabilities{}, err
	}
	create, err := command(ctx, binary, "tunnel", "create", "--help")
	if err != nil {
		return version, Capabilities{}, err
	}
	list, err := command(ctx, binary, "tunnel", "list", "--help")
	if err != nil {
		return version, Capabilities{}, err
	}
	help, err := command(ctx, binary, "tunnel", "--help")
	if err != nil {
		return version, Capabilities{}, err
	}
	global, err := command(ctx, binary, "--help")
	if err != nil {
		return version, Capabilities{}, err
	}
	caps := Capabilities{JSON: bytes.Contains(create, []byte("--output")) && bytes.Contains(list, []byte("--output")), Login: bytes.Contains(help, []byte("login")), NoAutoUpdate: bytes.Contains(global, []byte("--no-autoupdate")) || bytes.Contains(help, []byte("--no-autoupdate"))}
	if !caps.JSON || !caps.Login || !caps.NoAutoUpdate {
		return version, caps, errors.New("cloudflared lacks required JSON, login or no-autoupdate capability")
	}
	return version, caps, nil
}

func NativeAsset() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	switch runtime.GOARCH {
	case "amd64", "arm64", "arm", "386":
		return "cloudflared-linux-" + runtime.GOARCH
	}
	return ""
}
