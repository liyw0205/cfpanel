package install

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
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
	for _, mode := range []string{"linux", "termux", "bad-digest", "bad-contents"} {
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
			if mode == "bad-digest" {
				digest = strings.Repeat("0", 64)
			}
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
  https://github.com/liyw0205/cfpanel/releases/latest) printf '%s' https://github.com/liyw0205/cfpanel/releases/tag/v0.2.0 ;;
  https://github.com/liyw0205/cfpanel/releases/download/v0.2.0/*.zip.sha256) printf '%s  %s\n' "$FIXTURE_DIGEST" "${url##*/}" | sed 's/\.zip\.sha256$/.zip/' > "$output" ;;
  https://github.com/liyw0205/cfpanel/releases/download/v0.2.0/*.zip) cp "$FIXTURE_ZIP" "$output"; printf '%s\n' "$url" >> "$FIXTURE_LOG" ;;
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
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "PREFIX="+prefix, "CFPANEL_INSTALL_DIR="+installDir, "CFPANEL_VERSION=", "FIXTURE_ZIP="+fixture, "FIXTURE_DIGEST="+digest, "FIXTURE_LOG="+log)
			output, err := cmd.CombinedOutput()
			wantSuccess := mode == "linux" || mode == "termux"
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
				target := "linux-amd64"
				if mode == "termux" {
					target = "android-arm64"
				}
				if !strings.Contains(string(downloads), "cfpanel-"+target+".zip") {
					t.Fatalf("wrong package: %s", downloads)
				}
			}
		})
	}
}
