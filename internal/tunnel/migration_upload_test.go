package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func uploadedFixture(path string) map[string][]byte {
	return map[string][]byte{"cert.pem": legacyCertFixture(), testID + ".json": credentialFixture(), "site.yml": []byte("tunnel: " + testID + "\ncredentials-file: " + path + "\nurl: http://localhost:8080\nprotocol: http2\n")}
}

func TestUploadedFolderRelocatesLinuxAndWindowsCredentialsAndKeepsOriginalConfig(t *testing.T) {
	for _, path := range []string{"/home/old/.cloudflared/" + testID + ".json", `C:\Users\old\.cloudflared\` + testID + ".json"} {
		t.Run(path[:1], func(t *testing.T) {
			f := newFixture(t)
			f.created = true
			f.manager.systemd.run = func(context.Context, ...string) ([]byte, error) {
				t.Fatal("uploaded source must not inspect this host's systemd")
				return nil, nil
			}
			files := uploadedFixture(path)
			id, preview, err := f.manager.StageLegacyUpload(files)
			if err != nil || len(preview.Items) != 1 || !preview.Items[0].Adoptable || preview.Items[0].UnitState != "not_applicable" {
				t.Fatalf("upload preview failed: %v", err)
			}
			stage, _ := f.manager.legacyUploadPath(id)
			info, err := os.Stat(f.store.Path(filepath.Join(stage, "cert.pem")))
			if err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("uploaded credentials are not private")
			}
			withoutConfirm := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.ImportUploadedLegacy(ctx, run, id, testID, preview.Items[0].Fingerprint, false)
			})
			if withoutConfirm.State != "failed" || f.listReads != 0 {
				t.Fatal("unconfirmed import reached remote account")
			}
			result := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
				return f.manager.ImportUploadedLegacy(ctx, run, id, testID, preview.Items[0].Fingerprint, true)
			})
			if result.State != "succeeded" || f.listReads == 0 {
				t.Fatalf("uploaded import failed: %s", result.Error)
			}
			item, err := f.manager.Get(testID)
			if err != nil || item.Ownership != "managed" || item.RuntimeState != "stopped" || item.AutoStart || item.Protocol != "http2" {
				t.Fatal("uploaded import changed runtime unexpectedly")
			}
			backup, err := f.store.Read(filepath.Join("backups", "migrations", result.ID, "config.yml"), legacyConfigLimit)
			if err != nil || string(backup) != string(files["site.yml"]) {
				t.Fatal("original uploaded config was not preserved")
			}
			if err := f.manager.DiscardLegacyUpload(id); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(f.store.Path(stage)); !os.IsNotExist(err) {
				t.Fatal("discard retained uploaded secrets")
			}
		})
	}
}

func TestUploadedFolderRejectsInvalidNamesOversizeAndMismatchedCredentials(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"../cert.pem", `C:\secret.json`, "script.sh", "account.json"} {
		if _, _, err := f.manager.StageLegacyUpload(map[string][]byte{name: []byte("test")}); err == nil {
			t.Fatalf("unsafe upload accepted: %s", name)
		}
	}
	if _, _, err := f.manager.StageLegacyUpload(map[string][]byte{"cert.pem": []byte(strings.Repeat("x", 65537))}); err == nil {
		t.Fatal("oversized cert accepted")
	}
	if err := f.manager.DiscardLegacyUpload("../../tmp"); err == nil {
		t.Fatal("discard traversal accepted")
	}
	_, preview, err := f.manager.StageLegacyUpload(uploadedFixture("another-tunnel.json"))
	if err != nil || preview.Items[0].Adoptable {
		t.Fatal("mismatched credential reference accepted")
	}
}

func TestUploadedFolderAcceptsCloudflaredHTTPHostPortWithoutScheme(t *testing.T) {
	f := newFixture(t)
	for _, raw := range []string{"localhost:8080", "127.0.0.1:5208", "[::1]:80"} {
		files := uploadedFixture(testID + ".json")
		files["site.yml"] = []byte(strings.Replace(string(files["site.yml"]), "url: http://localhost:8080", "url: \""+raw+"\"", 1))
		_, preview, err := f.manager.StageLegacyUpload(files)
		if err != nil || !preview.Items[0].Adoptable || preview.Items[0].OriginURL != "http://"+raw {
			t.Fatalf("HTTP host:port not recognized: %q %v", raw, err)
		}
	}
	for _, raw := range []string{"ssh://localhost:22", "tcp://localhost:22", "user:pass@localhost:80", "http://localhost/#fragment", "localhost:invalid"} {
		files := uploadedFixture(testID + ".json")
		files["site.yml"] = []byte(strings.Replace(string(files["site.yml"]), "url: http://localhost:8080", "url: \""+raw+"\"", 1))
		_, preview, err := f.manager.StageLegacyUpload(files)
		if err != nil || preview.Items[0].Adoptable {
			t.Fatalf("unsafe or unsupported origin accepted: %q", raw)
		}
	}
}
