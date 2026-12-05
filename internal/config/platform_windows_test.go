package config

import "testing"

func TestWindowsExternalBinaryAbsolutePath(t *testing.T) {
	for _, path := range []string{`C:\Program Files\cloudflared\cloudflared.exe`, `\\server\share\cloudflared.exe`} {
		c := Default()
		c.Cloudflared.BinaryMode, c.Cloudflared.ExternalPath = "external", path
		if err := c.Validate(); err != nil {
			t.Fatalf("Windows path rejected: %q %v", path, err)
		}
	}
	for _, path := range []string{`cloudflared.exe`, `C:cloudflared.exe`, "C:\\cloudflared.exe\n"} {
		c := Default()
		c.Cloudflared.BinaryMode, c.Cloudflared.ExternalPath = "external", path
		if err := c.Validate(); err == nil {
			t.Fatalf("unsafe Windows path accepted: %q", path)
		}
	}
}
