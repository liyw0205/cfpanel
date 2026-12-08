package install

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellInstallerOffline(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires POSIX shell")
	}
	for _, mode := range []string{"linux", "termux", "pinned", "fallback", "bad-digest", "html-probe", "all-failed", "no-probes", "missing-digest", "duplicate-asset", "invalid-version", "bad-contents", "custom-bin", "linked-command", "direct-bin", "command-conflict", "update", "update-failed", "update-missing", "update-stop", "update-stop-failed", "uninstall", "uninstall-again", "uninstall-unrelated", "uninstall-stop", "data-default", "legacy-data", "systemd", "update-systemd", "uninstall-systemd", "repair", "repair-stopped", "repair-failed", "repair-download-failed", "repair-stop-failed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "tools")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			program := "#!/bin/sh\nprintf 'CFPanel v0.2.0\\n'\n"
			if strings.HasPrefix(mode, "repair") {
				program = `#!/bin/sh
[ "$1" = --data-dir ] && [ "$3/$4" = update-backups/archive ] || exit 9
printf 'archive\n' >> "$FIXTURE_CONTROL_LOG"
[ "$FIXTURE_MODE" != repair-failed ] || exit 1
printf 'Archived 1 old update backup\n'
`
			}
			if strings.Contains(mode, "systemd") {
				program = `#!/bin/sh
if [ "$1" = version ]; then printf 'CFPanel v0.2.0\n'; exit; fi
[ "$1" = --data-dir ] || exit 9
case "$3/$4" in
  service/install) printf 'register\n' >> "$FIXTURE_CONTROL_LOG"; printf '{}' > "$2/panel-service.json" ;;
  service/uninstall) printf 'unregister\n' >> "$FIXTURE_CONTROL_LOG"; rm -f "$2/panel-service.json" "$2/instance.json" ;;
  stop/) printf 'stop\n' >> "$FIXTURE_CONTROL_LOG"; rm -f "$2/instance.json" ;;
  start/) printf 'start\n' >> "$FIXTURE_CONTROL_LOG" ;;
  *) exit 9 ;;
esac
`
			}
			var buffer bytes.Buffer
			archive := zip.NewWriter(&buffer)
			for _, name := range []string{"bin/cfpanel", "LICENSE", "README.md", "THIRD_PARTY_NOTICES.md", "VERSION"} {
				w, err := archive.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				content := program
				if name == "VERSION" {
					content = "v0.2.0\n"
				}
				if _, err := w.Write([]byte(content)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "bad-contents" {
				w, _ := archive.Create("unexpected.txt")
				_, _ = w.Write([]byte("unexpected"))
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			fixture := filepath.Join(dir, "fixture.zip")
			if err := os.WriteFile(fixture, buffer.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256(buffer.Bytes()))
			target := "linux-amd64"
			if mode == "termux" {
				target = "android-arm64"
			}
			asset := map[string]any{"name": "cfpanel-" + target + ".zip", "digest": "sha256:" + digest, "size": buffer.Len()}
			assets := []any{asset}
			if mode == "missing-digest" {
				delete(asset, "digest")
			}
			if mode == "duplicate-asset" {
				assets = append(assets, asset)
			}
			metadata, _ := json.Marshal(map[string]any{"tag_name": "v0.2.0", "draft": false, "prerelease": false, "assets": assets})
			writeFixture(t, filepath.Join(dir, "release.json"), metadata, 0600)
			curl := `#!/bin/sh
set -eu
output=''
url=''
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) output=$2; shift 2 ;;
    https://*) url=$1; shift ;;
    *) shift ;;
  esac
done
printf '%s\n' "$url" >> "$FIXTURE_NETWORK_LOG"
case "$url" in
  https://api.github.com/repos/liyw0205/cfpanel/releases/*) cp "$FIXTURE_METADATA" "$output"; exit ;;
esac
case "$url" in
  https://ghfast.top/https://github.com/*) source=ghfast; seconds=0.010 ;;
  https://gh-proxy.com/https://github.com/*) source=gh-proxy; seconds=0.020 ;;
  https://github.com/*) source=direct; seconds=0.030 ;;
  https://ghproxy.net/https://github.com/*) source=ghproxy-net; seconds=0.040 ;;
  https://ghproxy.icu/https://github.com/*) source=ghproxy-icu; seconds=0.050 ;;
  https://ghproxy.imciel.com/https://github.com/*) source=ghproxy-imciel; seconds=0.060 ;;
  *) exit 9 ;;
esac
case "$url" in
  */releases/download/v0.2.0/*.zip.sha256)
    [ "$FIXTURE_MODE" != no-probes ] || exit 22
    if [ "$FIXTURE_MODE/$source" = html-probe/ghfast ]; then
      printf '<html>unavailable</html>\n' > "$output"
    else
      filename=${url##*/}
      printf '%s  %s\n' "$FIXTURE_DIGEST" "${filename%.sha256}" > "$output"
    fi
    printf '%s' "$seconds" ;;
  */releases/download/v0.2.0/*.zip)
    printf '%s\n' "$url" >> "$FIXTURE_LOG"
    case "$FIXTURE_MODE/$source" in
      all-failed/*|update-failed/*|repair-download-failed/*|fallback/ghfast) printf partial > "$output"; exit 22 ;;
      bad-digest/ghfast) printf corrupt > "$output" ;;
      *) cp "$FIXTURE_ZIP" "$output" ;;
    esac ;;
  *) exit 9 ;;
esac
`
			if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0700); err != nil {
				t.Fatal(err)
			}
			uname := "#!/bin/sh\ncase \"$1\" in -s) printf Linux;; -m) printf x86_64;; *) exit 9;; esac\n"
			if mode == "termux" {
				uname = strings.ReplaceAll(uname, "x86_64", "aarch64")
			}
			if err := os.WriteFile(filepath.Join(bin, "uname"), []byte(uname), 0700); err != nil {
				t.Fatal(err)
			}
			writeFixture(t, filepath.Join(bin, "id"), []byte("#!/bin/sh\n[ \"$1\" = -u ] || exit 9\nprintf '1000\\n'\n"), 0700)
			writeFixture(t, filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 99\n"), 0700)
			// Use real jq when present; otherwise a structured, isolated CLI fixture.
			if _, err := exec.LookPath("jq"); err != nil {
				binary, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				writeFixture(t, filepath.Join(bin, "jq"), []byte("#!/bin/sh\nexec \"$FIXTURE_TEST_BINARY\" -test.run=TestJQFixture -- \"$@\"\n"), 0700)
				t.Setenv("FIXTURE_TEST_BINARY", binary)
				t.Setenv("FIXTURE_JQ_HELPER", "1")
			}
			prefix := ""
			if mode == "termux" {
				prefix = filepath.Join(dir, "termux")
				if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(prefix, "bin", "pkg"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			home := filepath.Join(dir, "home")
			installDir := filepath.Join(dir, "installed files")
			commandDir := filepath.Join(home, ".local", "bin")
			binOverride := ""
			if mode == "termux" {
				commandDir = filepath.Join(prefix, "bin")
			}
			if mode == "custom-bin" {
				commandDir = filepath.Join(dir, "custom commands")
				binOverride = commandDir
			}
			if mode == "direct-bin" {
				commandDir = filepath.Join(installDir, "bin")
				binOverride = commandDir
			}
			commandPath := filepath.Join(commandDir, "cfpanel")
			if mode != "data-default" {
				if err := os.MkdirAll(filepath.Join(installDir, "data"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(installDir, "data", "sentinel"), []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "legacy-data" {
				writeFixture(t, filepath.Join(installDir, "data", "config.json"), []byte("{}"), 0600)
			}
			if err := os.MkdirAll(installDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(installDir, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			oldProgram := "old program"
			if strings.HasPrefix(mode, "repair") {
				oldProgram = `#!/bin/sh
[ "$1" = --data-dir ] || exit 9
case "$3" in
  stop) printf 'stop\n' >> "$FIXTURE_CONTROL_LOG"
        [ "$FIXTURE_MODE" != repair-stop-failed ] || exit 1
        rm -f "$2/instance.json" ;;
  start) printf 'start\n' >> "$FIXTURE_CONTROL_LOG"
         printf fixture > "$2/instance.json" ;;
  *) exit 9 ;;
esac
`
				if mode != "repair-stopped" {
					writeFixture(t, filepath.Join(installDir, "data", "instance.json"), []byte("fixture instance"), 0600)
				}
			}
			if strings.Contains(mode, "systemd") {
				oldProgram = program
				if mode != "systemd" {
					writeFixture(t, filepath.Join(installDir, "data", "panel-service.json"), []byte("{}"), 0600)
					writeFixture(t, filepath.Join(installDir, "data", "instance.json"), []byte("fixture"), 0600)
				}
			}
			if mode == "update-stop" || mode == "update-stop-failed" || mode == "uninstall-stop" || mode == "update-failed" {
				oldProgram = "#!/bin/sh\n[ \"$1\" = --data-dir ] && [ \"$3\" = stop ] || exit 9\nprintf 'stop\\n' >> \"$FIXTURE_CONTROL_LOG\"\n[ \"$FIXTURE_MODE\" != update-stop-failed ] || exit 1\nrm -f \"$2/instance.json\"\n"
				writeFixture(t, filepath.Join(installDir, "data", "instance.json"), []byte("fixture instance"), 0600)
			}
			if mode != "update-missing" {
				writeFixture(t, filepath.Join(installDir, "bin", "cfpanel"), []byte(oldProgram), 0700)
			}
			if mode == "linked-command" || mode == "command-conflict" || strings.HasPrefix(mode, "uninstall") {
				if err := os.MkdirAll(commandDir, 0700); err != nil {
					t.Fatal(err)
				}
				if mode != "command-conflict" && mode != "uninstall-unrelated" {
					if err := os.Symlink(filepath.Join(installDir, "bin", "cfpanel"), commandPath); err != nil {
						t.Fatal(err)
					}
				} else {
					writeFixture(t, commandPath, []byte("unrelated program"), 0700)
				}
			}
			log := filepath.Join(dir, "downloads.log")
			networkLog := filepath.Join(dir, "network.log")
			controlLog := filepath.Join(dir, "control.log")
			action := "install"
			if strings.HasPrefix(mode, "update") {
				action = "update"
			} else if strings.HasPrefix(mode, "uninstall") {
				action = "uninstall"
			} else if strings.HasPrefix(mode, "repair") {
				action = "repair-updates"
			}
			cmd := exec.Command("sh", "../install.sh", action)
			version := ""
			if mode == "pinned" {
				version = "v0.2.0"
			}
			if mode == "invalid-version" {
				version = "v0.2.0\nunsafe"
			}
			dataOverride := filepath.Join(installDir, "data")
			if mode == "data-default" || mode == "legacy-data" {
				dataOverride = ""
			}
			xdgData := filepath.Join(dir, "xdg-data")
			cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME="+xdgData, "PATH="+bin+string(os.PathListSeparator)+commandDir+string(os.PathListSeparator)+os.Getenv("PATH"), "PREFIX="+prefix, "CFPANEL_INSTALL_DIR="+installDir, "CFPANEL_BIN_DIR="+binOverride, "CFPANEL_DATA_DIR="+dataOverride, "CFPANEL_VERSION="+version, "FIXTURE_ZIP="+fixture, "FIXTURE_DIGEST="+digest, "FIXTURE_LOG="+log, "FIXTURE_NETWORK_LOG="+networkLog, "FIXTURE_CONTROL_LOG="+controlLog, "FIXTURE_MODE="+mode, "FIXTURE_METADATA="+filepath.Join(dir, "release.json"))
			output, err := cmd.CombinedOutput()
			wantSuccess := mode == "linux" || mode == "termux" || mode == "pinned" || mode == "fallback" || mode == "bad-digest" || mode == "html-probe" || mode == "custom-bin" || mode == "linked-command" || mode == "direct-bin" || mode == "update" || mode == "update-stop" || mode == "data-default" || mode == "legacy-data" || strings.Contains(mode, "systemd") || action == "uninstall" || mode == "repair" || mode == "repair-stopped"
			if (err == nil) != wantSuccess {
				t.Fatalf("installer result: %v\n%s", err, output)
			}
			data, readErr := os.ReadFile(filepath.Join(installDir, "bin", "cfpanel"))
			if wantSuccess && action != "uninstall" && action != "repair-updates" && (readErr != nil || string(data) != program) {
				t.Fatalf("program not installed: %v", readErr)
			}
			if !wantSuccess && mode != "update-missing" && (readErr != nil || string(data) != oldProgram) {
				t.Fatal("failed validation changed the existing binary")
			}
			if mode != "data-default" {
				if data, err := os.ReadFile(filepath.Join(installDir, "data", "sentinel")); err != nil || string(data) != "preserve" {
					t.Fatal("installer changed existing data")
				}
			}
			if action == "repair-updates" {
				if readErr != nil || string(data) != oldProgram {
					t.Fatal("repair replaced the old binary")
				}
				want := "stop\narchive\nstart\n"
				switch mode {
				case "repair-stopped":
					want = "archive\n"
				case "repair-download-failed":
					want = ""
				case "repair-stop-failed":
					want = "stop\n"
				}
				lifecycle, _ := os.ReadFile(controlLog)
				if string(lifecycle) != want {
					t.Fatalf("repair lifecycle: %q, want %q", lifecycle, want)
				}
				_, instanceErr := os.Stat(filepath.Join(installDir, "data", "instance.json"))
				if (instanceErr == nil) != (mode != "repair-stopped") {
					t.Fatal("repair did not preserve the old panel running state")
				}
				if _, err := os.Lstat(commandPath); !os.IsNotExist(err) {
					t.Fatal("repair changed command installation")
				}
				if _, err := os.Stat(filepath.Join(installDir, "VERSION")); !os.IsNotExist(err) {
					t.Fatal("repair changed installed version metadata")
				}
				if wantSuccess && !strings.Contains(string(output), "旧版本未替换") {
					t.Fatalf("repair did not report preserved installation: %s", output)
				}
				return
			}
			if wantSuccess && (mode == "data-default" || mode == "legacy-data") {
				wantDir := filepath.Join(xdgData, "cfpanel")
				if mode == "legacy-data" {
					wantDir = filepath.Join(installDir, "data")
				}
				if data, err := os.ReadFile(filepath.Join(installDir, "DATA_DIR")); err != nil || strings.TrimSpace(string(data)) != wantDir {
					t.Fatalf("installer recorded data path %q, want %q (%v)", data, wantDir, err)
				}
				if mode == "legacy-data" && !strings.Contains(string(output), "保留旧数据目录") {
					t.Fatalf("legacy data was not reported: %s", output)
				}
			}
			if mode == "update-missing" && !os.IsNotExist(readErr) {
				t.Fatal("update silently became a first installation")
			}
			if mode == "update-stop" || mode == "uninstall-stop" || mode == "update-stop-failed" {
				if data, err := os.ReadFile(controlLog); err != nil || string(data) != "stop\n" {
					t.Fatal("running panel was not stopped through its own CLI")
				}
			}
			if mode == "update-failed" {
				if _, err := os.Stat(controlLog); !os.IsNotExist(err) {
					t.Fatal("download failure stopped the old panel")
				}
			}
			if strings.Contains(mode, "systemd") {
				want := "register\n"
				if mode == "update-systemd" {
					want = "stop\nregister\nstart\n"
				}
				if mode == "uninstall-systemd" {
					want = "unregister\n"
				}
				if data, err := os.ReadFile(controlLog); err != nil || string(data) != want {
					t.Fatalf("systemd installer lifecycle: %q, want %q (%v)", data, want, err)
				}
			}
			if action == "uninstall" {
				if !os.IsNotExist(readErr) {
					t.Fatal("uninstall did not remove the binary")
				}
				if _, err := os.Stat(networkLog); !os.IsNotExist(err) {
					t.Fatal("uninstall accessed the network")
				}
				if mode == "uninstall-unrelated" {
					if data, err := os.ReadFile(commandPath); err != nil || string(data) != "unrelated program" {
						t.Fatal("uninstall removed an unrelated command")
					}
				} else if _, err := os.Lstat(commandPath); !os.IsNotExist(err) {
					t.Fatal("uninstall left its command entry")
				}
				if mode == "uninstall-again" {
					again := exec.Command("sh", "../install.sh", action)
					again.Env = cmd.Env
					if output, err := again.CombinedOutput(); err != nil {
						t.Fatalf("repeated uninstall: %v, %s", err, output)
					}
				}
			} else if wantSuccess {
				if !strings.Contains(string(output), "0.0.0.0:19119") || strings.Contains(string(output), "127.0.0.1:19119") {
					t.Fatalf("wrong default listen hint: %s", output)
				}
				if mode != "direct-bin" {
					link, err := os.Readlink(commandPath)
					if err != nil || link != filepath.Join(installDir, "bin", "cfpanel") {
						t.Fatalf("wrong system command: %q, %v", link, err)
					}
				}
				command := exec.Command("sh", "-c", "cfpanel version")
				command.Env = cmd.Env
				command.Dir = dir
				if output, err := command.CombinedOutput(); err != nil || string(output) != "CFPanel v0.2.0\n" {
					t.Fatalf("installed PATH command is not executable: %v, %s", err, output)
				}
				downloads, _ := os.ReadFile(log)
				if !strings.Contains(string(downloads), "cfpanel-"+target+".zip") {
					t.Fatalf("wrong package: %s", downloads)
				}
				lines := strings.Fields(string(downloads))
				want := []string{"https://ghfast.top/"}
				if mode == "fallback" || mode == "bad-digest" {
					want = append(want, "https://gh-proxy.com/")
				}
				if mode == "html-probe" {
					want = []string{"https://gh-proxy.com/"}
				}
				if len(lines) != len(want) {
					t.Fatalf("unexpected downloads: %s", downloads)
				}
				for i, prefix := range want {
					if !strings.HasPrefix(lines[i], prefix) {
						t.Fatalf("wrong download order: %s", downloads)
					}
				}
			} else if mode == "command-conflict" {
				if data, err := os.ReadFile(commandPath); err != nil || string(data) != "unrelated program" {
					t.Fatal("installer replaced an unrelated command")
				}
			} else if _, err := os.Lstat(commandPath); !os.IsNotExist(err) {
				t.Fatalf("failed install left a command entry: %v", err)
			}
		})
	}
}

func writeFixture(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsCommandPath(t *testing.T) {
	for _, name := range []string{"pwsh", "powershell"} {
		if binary, err := exec.LookPath(name); err == nil {
			cmd := exec.Command(binary, "-NoProfile", "-NonInteractive", "-File", "path_test.ps1")
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("PowerShell parser/PATH regression: %v\n%s", err, output)
			}
			return
		}
	}
	t.Skip("PowerShell unavailable; Windows parser/PATH regression not run")
}

func TestUninstallRejectsFilesystemRoot(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires POSIX shell")
	}
	for _, root := range []string{"/", "/./"} {
		cmd := exec.Command("sh", "../install.sh", "uninstall")
		cmd.Env = append(os.Environ(), "CFPANEL_INSTALL_DIR="+root)
		if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "Refusing to install into /") {
			t.Fatalf("filesystem root %q was not rejected before any file operation: %v, %s", root, err, output)
		}
	}
}

func TestJQFixture(t *testing.T) {
	if os.Getenv("FIXTURE_JQ_HELPER") != "1" {
		return
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
			Size   int    `json:"size"`
		} `json:"assets"`
	}
	data, err := os.ReadFile(os.Args[len(os.Args)-1])
	if err != nil || json.Unmarshal(data, &release) != nil || release.Draft {
		os.Exit(1)
	}
	assetName := ""
	for i, arg := range os.Args {
		if arg == "--arg" && i+2 < len(os.Args) {
			assetName = os.Args[i+2]
		}
	}
	count := 0
	digest := ""
	size := 0
	for _, asset := range release.Assets {
		if asset.Name == assetName {
			count++
			digest = asset.Digest
			size = asset.Size
		}
	}
	if count != 1 || digest == "" {
		os.Exit(1)
	}
	fmt.Printf("%s\t%s\t%d\t%t\n", release.Tag, digest, size, release.Prerelease)
	os.Exit(0)
}
