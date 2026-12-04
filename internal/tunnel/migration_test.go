package tunnel

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func legacyCertFixture() []byte {
	data, _ := json.Marshal(map[string]string{"zoneID": "fixture-zone", "accountID": strings.Repeat("a", 32), "apiToken": "fixture-secret"})
	return pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: data})
}

func noLegacyUnit(context.Context, ...string) ([]byte, error) {
	return []byte("LoadState=not-found\n"), nil
}

func TestLegacyPreviewRecognizesSafeSingleOriginAndNeverReturnsSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), legacyCertFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, testID+".json"), credentialFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	config := "tunnel: " + testID + "\ncredentials-file: " + testID + ".json\nurl: http://localhost:8080\nprotocol: quic\n"
	if err := os.WriteFile(filepath.Join(dir, "site.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := (&Manager{systemd: &systemdDriver{run: noLegacyUnit}}).PreviewLegacy(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.CertificateValid || preview.CertificateAccount != strings.Repeat("a", 32) || len(preview.Items) != 1 {
		t.Fatalf("legacy preview: %+v", preview)
	}
	item := preview.Items[0]
	if !item.Adoptable || !item.CredentialsValid || item.OriginURL != "http://localhost:8080" || item.Protocol != "quic" || item.Fingerprint == "" {
		t.Fatalf("safe legacy tunnel not recognized: %+v", item)
	}
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "fixture-secret") || strings.Contains(string(encoded), string(credentialFixture())) {
		t.Fatal("migration preview exposed credential material")
	}
}

func TestLegacyPreviewRejectsIngressTraversalAndSymlinks(t *testing.T) {
	for _, tc := range []struct {
		name, config string
	}{
		{name: "ingress", config: "tunnel: " + testID + "\ncredentials-file: " + testID + ".json\ningress:\n  - hostname: x.example\n    service: http://localhost:80\n"},
		{name: "path traversal", config: "tunnel: " + testID + "\ncredentials-file: ../outside.json\nurl: http://localhost:80\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_ = os.WriteFile(filepath.Join(dir, "cert.pem"), legacyCertFixture(), 0600)
			_ = os.WriteFile(filepath.Join(dir, testID+".json"), credentialFixture(), 0600)
			_ = os.WriteFile(filepath.Join(dir, "site.yml"), []byte(tc.config), 0600)
			preview, err := (&Manager{}).PreviewLegacy(dir)
			if err != nil || len(preview.Items) != 1 || preview.Items[0].Adoptable {
				t.Fatalf("unsafe legacy tunnel accepted: %+v %v", preview, err)
			}
		})
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(outside, credentialFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), legacyCertFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "site.yml"), []byte("tunnel: "+testID+"\ncredentials-file: linked/credentials.json\nurl: http://localhost:80\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := (&Manager{}).PreviewLegacy(dir)
	if err != nil || preview.Items[0].Adoptable {
		t.Fatalf("symlink credentials accepted: %+v %v", preview, err)
	}
	if _, err := cloudflared.ParseTunnelCredentials(credentialFixture(), testID); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyImportRequiresConfirmationAndExplicitlyAdoptsRemoteTunnel(t *testing.T) {
	f := newFixture(t)
	f.manager.systemd.run = noLegacyUnit
	f.created = true
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), legacyCertFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, testID+".json"), credentialFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.yml"), []byte("tunnel: "+testID+"\ncredentials-file: "+testID+".json\nurl: https://localhost:8443\nprotocol: http2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := f.manager.PreviewLegacy(dir)
	if err != nil || len(preview.Items) != 1 || !preview.Items[0].Adoptable {
		t.Fatalf("legacy fixture preview: %+v %v", preview, err)
	}
	withoutConfirm := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportLegacy(ctx, run, dir, testID, preview.Items[0].Fingerprint, false)
	})
	if withoutConfirm.State != "failed" || f.listReads != 0 {
		t.Fatalf("migration without stop confirmation did external work: task=%+v reads=%d", withoutConfirm, f.listReads)
	}
	result := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportLegacy(ctx, run, dir, testID, preview.Items[0].Fingerprint, true)
	})
	if result.State != "succeeded" {
		t.Fatalf("legacy adoption task: %+v", result)
	}
	item, err := f.manager.Get(testID)
	if err != nil || item.Ownership != "managed" || item.OriginURL != "https://localhost:8443" || item.Protocol != "http2" || item.RuntimeState != "stopped" || item.AutoStart {
		t.Fatalf("legacy adoption changed unsafe state: %+v %v", item, err)
	}
	if _, err := f.store.Read(filepath.Join("tunnels", testID, "credentials.json"), cloudflared.CredentialLimit); err != nil {
		t.Fatalf("credentials not imported: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fixture.yml")); err != nil {
		t.Fatalf("legacy config was changed or removed: %v", err)
	}
	if _, err := os.Stat(f.store.Path(filepath.Join("backups", "migrations", result.ID, "config.yml"))); err != nil {
		t.Fatalf("successful migration did not retain a private source backup: %v", err)
	}
	if _, err := os.Stat(f.store.Path(migrationStage(result.ID))); !os.IsNotExist(err) {
		t.Fatalf("successful migration retained a transaction journal: %v", err)
	}
}

func TestLegacyUnitInspectionChecksFragmentExecStartAndPolicy(t *testing.T) {
	config := filepath.Join(t.TempDir(), "fixture.yml")
	unit := "cf-tunnel-fixture.service"
	valid := "LoadState=loaded\nActiveState=inactive\nSubState=dead\nUnitFileState=disabled\nFragmentPath=/etc/systemd/system/" + unit + "\nExecStart={ path=/usr/local/bin/cloudflared ; argv[]=/usr/local/bin/cloudflared tunnel --config " + config + " run }\n"
	info := inspectLegacyUnit(unit, config, func(_ context.Context, args ...string) ([]byte, error) {
		if !slices.Contains(args, unit) || !slices.Contains(args, "--property=FragmentPath") {
			t.Fatalf("unexpected systemctl arguments: %v", args)
		}
		return []byte(valid), nil
	})
	if !info.Present || !info.Verified || info.State != "stopped" || info.Enabled {
		t.Fatalf("valid disabled legacy unit: %+v", info)
	}
	active := strings.Replace(valid, "ActiveState=inactive", "ActiveState=active", 1)
	active = strings.Replace(active, "UnitFileState=disabled", "UnitFileState=enabled", 1)
	info = inspectLegacyUnit(unit, config, func(context.Context, ...string) ([]byte, error) { return []byte(active), nil })
	if info.State != "running" || !info.Enabled || !info.Verified {
		t.Fatalf("active legacy unit not detected: %+v", info)
	}
	foreign := strings.Replace(valid, "/etc/systemd/system/"+unit, "/run/systemd/system/"+unit, 1)
	info = inspectLegacyUnit(unit, config, func(context.Context, ...string) ([]byte, error) { return []byte(foreign), nil })
	if info.Verified {
		t.Fatalf("foreign unit fragment accepted: %+v", info)
	}
	info = inspectLegacyUnit(unit, config, func(context.Context, ...string) ([]byte, error) { return []byte("LoadState=not-found\n"), nil })
	if info.Present || !info.Verified || info.State != "absent" {
		t.Fatalf("absent unit not distinguished: %+v", info)
	}
}

func TestLegacyUnitInspectionRejectsApproximateCommandsAndUnknownPolicy(t *testing.T) {
	path := "/fixture/legacy/site.yml"
	unit := "cf-tunnel-site.service"
	base := "LoadState=loaded\nActiveState=inactive\nUnitFileState=disabled\nFragmentPath=/etc/systemd/system/" + unit + "\nExecStart="
	for _, tc := range []struct{ name, command string }{
		{name: "prefix match", command: "{ path=/usr/local/bin/cloudflared ; argv[]=/usr/local/bin/cloudflared tunnel --config " + path + ".other run }"},
		{name: "shell wrapper", command: "{ path=/bin/sh ; argv[]=/bin/sh -c /usr/local/bin/cloudflared tunnel --config " + path + " run }"},
		{name: "different binary", command: "{ path=/usr/local/bin/not-cloudflared ; argv[]=/usr/local/bin/not-cloudflared tunnel --config " + path + " run }"},
		{name: "additional flags", command: "{ path=/usr/local/bin/cloudflared ; argv[]=/usr/local/bin/cloudflared tunnel --config " + path + " run --token other }"},
		{name: "multiple commands", command: "{ path=/usr/local/bin/cloudflared ; argv[]=/usr/local/bin/cloudflared tunnel --config " + path + " run ; ignore_errors=no } { path=/bin/true ; argv[]=/bin/true }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := inspectLegacyUnit(unit, path, func(context.Context, ...string) ([]byte, error) { return []byte(base + tc.command + "\n"), nil })
			if info.Verified || legacyUnitStopped(info) {
				t.Fatalf("unsafe legacy command was accepted: %+v", info)
			}
		})
	}
	valid := base + "{ path=/usr/local/bin/cloudflared ; argv[]=/usr/local/bin/cloudflared tunnel --config " + path + " run ; ignore_errors=no ; pid=0 }\n"
	for _, policy := range []string{"", "static", "indirect", "generated", "alias"} {
		info := inspectLegacyUnit(unit, path, func(context.Context, ...string) ([]byte, error) {
			return []byte(strings.Replace(valid, "UnitFileState=disabled", "UnitFileState="+policy, 1)), nil
		})
		if info.Verified || legacyUnitStopped(info) {
			t.Fatalf("unverified enable policy was accepted: %q %+v", policy, info)
		}
	}
	calls := 0
	info := inspectLegacyUnit("cf-tunnel-*.service", path, func(context.Context, ...string) ([]byte, error) {
		calls++
		return []byte(valid), nil
	})
	if calls != 0 || info.Verified {
		t.Fatalf("wildcard legacy selector reached systemctl: calls=%d info=%+v", calls, info)
	}
}

func TestLegacyPreviewRejectsUnobservableServiceState(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), legacyCertFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, testID+".json"), credentialFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "site.yml"), []byte("tunnel: "+testID+"\nurl: http://localhost:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, run := range []systemdCommand{nil, func(context.Context, ...string) ([]byte, error) { return nil, errors.New("permission denied") }} {
		preview, err := (&Manager{systemd: &systemdDriver{run: run}}).PreviewLegacy(dir)
		if err != nil || len(preview.Items) != 1 || preview.Items[0].Adoptable || preview.Items[0].UnitVerified || preview.Items[0].UnitState != "unknown" {
			t.Fatalf("unobservable service state was adopted: %+v %v", preview, err)
		}
	}
}

func TestLegacyImportRechecksServiceStateBeforeAccountWork(t *testing.T) {
	f := newFixture(t)
	f.created = true
	dir := t.TempDir()
	files := map[string][]byte{
		"cert.pem":       legacyCertFixture(),
		testID + ".json": credentialFixture(),
		"site.yml":       []byte("tunnel: " + testID + "\nurl: http://localhost:8080\n"),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checks := 0
	f.manager.systemd.run = func(ctx context.Context, args ...string) ([]byte, error) {
		checks++
		if checks >= 3 {
			return nil, errors.New("permission denied after preview")
		}
		return noLegacyUnit(ctx, args...)
	}
	preview, err := f.manager.PreviewLegacy(dir)
	if err != nil || len(preview.Items) != 1 || !preview.Items[0].Adoptable {
		t.Fatalf("initial migration preview: %+v %v", preview, err)
	}
	result := workTask(t, f, "tunnel.migrate", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
		return f.manager.ImportLegacy(ctx, run, dir, testID, preview.Items[0].Fingerprint, true)
	})
	if result.State != "failed" || checks != 3 || f.listReads != 0 {
		t.Fatalf("migration continued after service state became unobservable: %+v checks=%d remoteReads=%d", result, checks, f.listReads)
	}
	if _, err := f.store.Read(filepath.Join("tunnels", testID, "state.json"), 64<<10); !os.IsNotExist(err) {
		t.Fatalf("migration changed local ownership despite failed preflight: %v", err)
	}
	for name, expected := range files {
		actual, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(actual) != string(expected) {
			t.Fatalf("legacy source changed during failed import: %s %v", name, err)
		}
	}
}
