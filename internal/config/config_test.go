package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liyw0205/cfpanel/internal/store"
)

func TestDefaultDataDirectoryByPlatform(t *testing.T) {
	getenv := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	for _, test := range []struct {
		name, platform string
		uid            int
		home           string
		env            map[string]string
		want           string
	}{
		{"linux-root", "linux", 0, "/root", nil, "/var/lib/cfpanel"},
		{"linux-user", "linux", 1000, "/home/test", nil, "/home/test/.local/share/cfpanel"},
		{"xdg", "linux", 1000, "/home/test", map[string]string{"XDG_DATA_HOME": "/srv/user-data"}, "/srv/user-data/cfpanel"},
		{"termux", "android", 1000, "/home/test", map[string]string{"PREFIX": "/data/data/com.termux/files/usr"}, "/home/test/.local/share/cfpanel"},
		{"windows", "windows", 1000, `C:\Users\test`, map[string]string{"LOCALAPPDATA": `C:\Users\test\AppData\Local`}, filepath.Join(`C:\Users\test\AppData\Local`, "CFPanel", "data")},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := defaultDataDir(test.platform, test.uid, test.home, getenv(test.env)); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestResolveInstalledDataDirectoryPreservesLegacyOrDefaults(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "cfpanel")
	cwd := filepath.Join(root, "work")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(root, "xdg", "cfpanel")
	got, legacy, err := resolveInstalledDir(executable, cwd, fallback)
	if err != nil || got != fallback || legacy {
		t.Fatalf("default: %q, %v, %v", got, legacy, err)
	}
	old := filepath.Join(root, "data")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "config.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, legacy, err = resolveInstalledDir(executable, cwd, fallback)
	if err != nil || got != old || !legacy {
		t.Fatalf("legacy: %q, %v, %v", got, legacy, err)
	}
	if err := os.WriteFile(filepath.Join(root, "DATA_DIR"), []byte(fallback+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, legacy, err = resolveInstalledDir(executable, cwd, "/ignored")
	if err != nil || got != fallback || legacy {
		t.Fatalf("installed: %q, %v, %v", got, legacy, err)
	}
}

func TestResolveInstalledDataDirectoryRejectsAmbiguousLegacyState(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "cfpanel")
	cwd := filepath.Join(root, "work")
	for _, dir := range []string{filepath.Join(root, "data"), filepath.Join(cwd, ".cfpanel")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := resolveInstalledDir(executable, cwd, filepath.Join(root, "fallback")); err == nil {
		t.Fatal("ambiguous legacy directories silently selected one")
	}
}

func TestDefaultsPersistenceAndValidation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := Load(s)
	if err != nil || c.Server.Address() != "0.0.0.0:19119" {
		t.Fatal(c, err)
	}
	c.Server.Port = 20119
	c.Server.Bind = "192.0.2.10"
	if err := s.WriteJSON("config.json", c); err != nil {
		t.Fatal(err)
	}
	c, err = Load(s)
	if err != nil || c.Server.Address() != "192.0.2.10:20119" {
		t.Fatal("configuration reset", err)
	}
	for _, raw := range []string{"javascript:alert(1)", "http://user:password@localhost", "http://localhost\ninvalid", "http:///missing"} {
		if ValidOrigin(raw) {
			t.Fatal("invalid URL", raw)
		}
	}
	for _, raw := range []string{"http://localhost:80", "https://[::1]:8443/", "http://192.168.1.1:8080"} {
		if !ValidOrigin(raw) {
			t.Fatal("valid URL rejected", raw)
		}
	}
	c.Server.Port = 0
	if c.Validate() == nil {
		t.Fatal("invalid port accepted")
	}
}

func TestWorkerVersionSnapshotConfigurationSchema48(t *testing.T) {
	c := Default()
	for _, schema := range []int{47, 48} {
		c.SchemaVersion = schema
		if err := c.Validate(); err != nil {
			t.Fatal("supported configuration schema rejected", schema, err)
		}
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("unknown future schema accepted")
	}
}

func TestWorkerVersionUpdateConfigurationSchema49(t *testing.T) {
	c := Default()
	c.SchemaVersion = 49
	if err := c.Validate(); err != nil {
		t.Fatal("fixed-version update protection schema rejected", err)
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("unknown future schema accepted")
	}
}

func TestWorkerStreamingTailConfigurationSchema50(t *testing.T) {
	c := Default()
	c.SchemaVersion = 50
	if err := c.Validate(); err != nil {
		t.Fatal("streaming tail protection schema rejected", err)
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("unknown future schema accepted")
	}
}

func TestWorkerObservabilityConfigurationSchema51(t *testing.T) {
	c := Default()
	for _, schema := range []int{50, 51} {
		c.SchemaVersion = schema
		if err := c.Validate(); err != nil {
			t.Fatal("supported observability configuration rejected", schema, err)
		}
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("future configuration schema accepted")
	}
}

func TestWorkerConfigurationHistorySchema52(t *testing.T) {
	c := Default()
	c.SchemaVersion = 52
	if err := c.Validate(); err != nil {
		t.Fatal("configuration snapshot protection schema rejected", err)
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("future configuration schema accepted")
	}
}

func TestWorkerConfigurationRestoreSchema53(t *testing.T) {
	c := Default()
	for schema := 1; schema <= 53; schema++ {
		c.SchemaVersion = schema
		if err := c.Validate(); err != nil {
			t.Fatal("supported restore configuration schema rejected", schema, err)
		}
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("future restore configuration schema accepted")
	}
}

func TestTunnelOriginConfigurationSchema54(t *testing.T) {
	c := Default()
	c.SchemaVersion = 54
	if err := c.Validate(); err != nil {
		t.Fatal("origin protection schema rejected", err)
	}
	c.SchemaVersion = 55
	if c.Validate() == nil {
		t.Fatal("future origin schema accepted")
	}
}
