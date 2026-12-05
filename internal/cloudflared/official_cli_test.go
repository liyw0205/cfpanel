package cloudflared

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Optional, offline compatibility check: supply an official binary and its saved
// GitHub Release JSON. Ordinary local checks neither download nor run this binary.
func TestOfficialCLICompatibility(t *testing.T) {
	binary := os.Getenv("CFPANEL_TEST_CLOUDFLARED_BINARY")
	receipt := os.Getenv("CFPANEL_TEST_CLOUDFLARED_RELEASE")
	if binary == "" && receipt == "" {
		t.Skip("set CFPANEL_TEST_CLOUDFLARED_BINARY and CFPANEL_TEST_CLOUDFLARED_RELEASE to opt in")
	}
	if binary == "" || receipt == "" || NativeAsset() == "" {
		t.Fatal("both inputs and a supported Linux test executable are required")
	}
	f, err := os.Open(receipt)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || len(data) > 1<<20 {
		t.Fatalf("cannot read bounded release receipt: %v, %v", err, closeErr)
	}
	var release Release
	if err := json.Unmarshal(data, &release); err != nil {
		t.Fatal(err)
	}
	if !ValidTag(release.Tag) || release.Draft || release.Prerelease || release.URL != "https://github.com/cloudflare/cloudflared/releases/tag/"+release.Tag {
		t.Fatal("receipt is not an official stable release")
	}
	asset, err := selectAsset(release, NativeAsset())
	if err != nil {
		t.Fatal(err)
	}
	if asset.URL != "https://github.com/cloudflare/cloudflared/releases/download/"+release.Tag+"/"+asset.Name {
		t.Fatal("unexpected official asset URL")
	}
	wantDigest, err := assetDigest(asset)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	verified := filepath.Join(home, "cloudflared")
	if err := copyBinary(binary, verified); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(verified)
	if err != nil || info.Size() != asset.Size {
		t.Fatal("binary size does not match the release receipt")
	}
	digest, err := binaryDigest(verified)
	if err != nil || digest != wantDigest {
		t.Fatal("binary SHA-256 does not match the release receipt")
	}
	if err := os.Chmod(verified, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Chdir(home)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	version, caps, err := InspectBinary(ctx, verified)
	if err != nil || Compare(version, release.Tag) != 0 || !caps.JSON || !caps.Login || !caps.NoAutoUpdate {
		t.Fatalf("official inspection: version=%q capabilities=%+v error=%v", version, caps, err)
	}
	empty, cert := filepath.Join(home, "empty.yml"), filepath.Join(home, "missing-cert.pem")
	if err := os.WriteFile(empty, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"--no-autoupdate", "tunnel", "--config", empty, "--origincert", cert}
	for _, test := range []struct {
		name, command string
		args, flags   []string
	}{
		{"list", "list", []string{"list", "--output", "json", "--help"}, []string{"--output"}},
		{"create", "create", []string{"create", "--output", "json", "--credentials-file", filepath.Join(home, "missing-credentials.json"), "--help", "test-tunnel"}, []string{"--output", "--credentials-file"}},
		{"delete", "delete", []string{"delete", "--help", fixtureID}, nil},
		{"dns", "route dns", []string{"route", "dns", "--help", fixtureID, "tunnel.example.test"}, []string{"--overwrite-dns", "-f"}},
		{"dns-overwrite", "route dns", []string{"route", "dns", "-f", "--help", fixtureID, "tunnel.example.test"}, []string{"--overwrite-dns", "-f"}},
		{"run", "run", []string{"run", "--help", fixtureID}, []string{"--credentials-file"}},
		{"info", "info", []string{"info", "--help", fixtureID}, nil},
		{"login", "login", []string{"login", "--loginURL", "https://dash.cloudflare.com/argotunnel", "--callbackURL", "https://login.cloudflareaccess.org/", "--help"}, []string{"--loginURL", "--callbackURL"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append(append([]string{}, prefix...), test.args...)
			output, err := Execute(ctx, verified, home, args, nil)
			if err != nil {
				t.Fatal(err)
			}
			help := string(output)
			if !strings.Contains(help, "USAGE:") || !strings.Contains(help, "cloudflared tunnel "+test.command) {
				t.Fatal("official CLI did not return the requested subcommand help")
			}
			for _, flag := range test.flags {
				if !strings.Contains(help, flag) {
					t.Fatalf("official CLI help is missing %s", flag)
				}
			}
		})
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 2 {
		t.Fatal("read-only CLI checks created unexpected authorization or tunnel files")
	}
	t.Logf("verified official %s, %s, SHA-256 %s; version/help only, no Cloudflare authorization or resource operations", release.Tag, asset.Name, digest)
}
