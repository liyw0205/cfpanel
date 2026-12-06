package cloudflared

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"debug/elf"
	"debug/pe"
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
	Ingress      bool `json:"ingress"`
}
type Status struct {
	Installed      bool         `json:"installed"`
	Usable         bool         `json:"usable"`
	CurrentVersion string       `json:"currentVersion"`
	Platform       string       `json:"platform"`
	BinaryMode     string       `json:"binaryMode"`
	InstallMethod  string       `json:"installMethod"`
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
	return validatePlatform(binary, runtime.GOOS, runtime.GOARCH)
}

func validatePlatform(binary, goos, arch string) error {
	info, err := os.Lstat(binary)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || (goos != "windows" && info.Mode().Perm()&0111 == 0) || info.Size() > MaxBinarySize {
		return errors.New("binary must be a regular executable file within size limit")
	}
	switch goos {
	case "windows":
		f, err := pe.Open(binary)
		if err != nil {
			return errors.New("binary is not a supported Windows PE executable")
		}
		defer f.Close()
		want := map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64, "386": pe.IMAGE_FILE_MACHINE_I386}[arch]
		// Windows on ARM may run the official x64 binary. InspectBinary still
		// executes every required capability check, so missing emulation fails.
		if want == 0 || (f.Machine != want && !(arch == "arm64" && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64)) || f.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return errors.New("binary architecture or executable type does not match this host")
		}
	case "linux", "android":
		f, err := elf.Open(binary)
		if err != nil {
			return errors.New("binary is not a supported ELF executable")
		}
		defer f.Close()
		want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64, "arm": elf.EM_ARM, "386": elf.EM_386}[arch]
		if want == 0 || f.Machine != want {
			return errors.New("binary architecture does not match this host")
		}
	default:
		return errors.New("unsupported binary platform")
	}
	if b, err := buildinfo.ReadFile(binary); err == nil {
		for _, setting := range b.Settings {
			if setting.Key == "GOOS" && setting.Value != goos {
				return fmt.Errorf("binary OS %s does not match host %s", setting.Value, goos)
			}
		}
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
	if bytes.Contains(help, []byte("ingress")) {
		if ingress, err := command(ctx, binary, "tunnel", "ingress", "--help"); err == nil {
			caps.Ingress = bytes.Contains(ingress, []byte("validate")) && bytes.Contains(ingress, []byte("rule"))
		}
	}
	return version, caps, nil
}

func NativeAsset() string {
	return nativeAsset(runtime.GOOS, runtime.GOARCH)
}

func nativeAsset(goos, arch string) string {
	if goos == "windows" {
		switch arch {
		case "amd64", "arm64":
			return "cloudflared-windows-amd64.exe"
		case "386":
			return "cloudflared-windows-386.exe"
		}
	}
	if goos != "linux" {
		return ""
	}
	switch arch {
	case "amd64", "arm64", "arm", "386":
		return "cloudflared-linux-" + arch
	}
	return ""
}

func managedName() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

func previousName() string { return managedName() + ".previous" }
