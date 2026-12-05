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
	for _, mode := range []string{"linux", "termux", "pinned", "fallback", "bad-digest", "html-probe", "all-failed", "no-probes", "missing-digest", "duplicate-asset", "invalid-version", "bad-contents"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "tools")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			var buffer bytes.Buffer
			archive := zip.NewWriter(&buffer)
			for _, name := range []string{"bin/cfpanel", "LICENSE", "README.md", "THIRD_PARTY_NOTICES.md", "VERSION"} {
				w, err := archive.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				content := "fixture program"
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
      all-failed/*|fallback/ghfast) printf partial > "$output"; exit 22 ;;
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
			installDir := filepath.Join(dir, "installed")
			if err := os.MkdirAll(filepath.Join(installDir, "data"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(installDir, "data", "sentinel"), []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(installDir, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(installDir, "bin", "cfpanel"), []byte("old program"), 0700); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "downloads.log")
			cmd := exec.Command("sh", "../install.sh")
			version := ""
			if mode == "pinned" {
				version = "v0.2.0"
			}
			if mode == "invalid-version" {
				version = "v0.2.0\nunsafe"
			}
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "PREFIX="+prefix, "CFPANEL_INSTALL_DIR="+installDir, "CFPANEL_VERSION="+version, "FIXTURE_ZIP="+fixture, "FIXTURE_DIGEST="+digest, "FIXTURE_LOG="+log, "FIXTURE_MODE="+mode, "FIXTURE_METADATA="+filepath.Join(dir, "release.json"))
			output, err := cmd.CombinedOutput()
			wantSuccess := mode == "linux" || mode == "termux" || mode == "pinned" || mode == "fallback" || mode == "bad-digest" || mode == "html-probe"
			if (err == nil) != wantSuccess {
				t.Fatalf("installer result: %v\n%s", err, output)
			}
			data, readErr := os.ReadFile(filepath.Join(installDir, "bin", "cfpanel"))
			if wantSuccess && (readErr != nil || string(data) != "fixture program") {
				t.Fatalf("program not installed: %v", readErr)
			}
			if !wantSuccess && (readErr != nil || string(data) != "old program") {
				t.Fatal("failed validation changed the existing binary")
			}
			if data, err := os.ReadFile(filepath.Join(installDir, "data", "sentinel")); err != nil || string(data) != "preserve" {
				t.Fatal("installer changed existing data")
			}
			if wantSuccess {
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
