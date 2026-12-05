package cloudflared

import (
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsPEAndPlatformSelection(t *testing.T) {
	for _, test := range []struct {
		name, host string
		machine    uint16
		dll, want  bool
	}{
		{"amd64", "amd64", pe.IMAGE_FILE_MACHINE_AMD64, false, true},
		{"arm64-native", "arm64", pe.IMAGE_FILE_MACHINE_ARM64, false, true},
		{"arm64-emulation", "arm64", pe.IMAGE_FILE_MACHINE_AMD64, false, true},
		{"wrong-architecture", "amd64", pe.IMAGE_FILE_MACHINE_ARM64, false, false},
		{"dll", "amd64", pe.IMAGE_FILE_MACHINE_AMD64, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := make([]byte, 0x98)
			copy(data, "MZ")
			binary.LittleEndian.PutUint32(data[60:], 0x80)
			copy(data[0x80:], "PE\x00\x00")
			binary.LittleEndian.PutUint16(data[0x84:], test.machine)
			flags := uint16(pe.IMAGE_FILE_EXECUTABLE_IMAGE)
			if test.dll {
				flags |= pe.IMAGE_FILE_DLL
			}
			binary.LittleEndian.PutUint16(data[0x96:], flags)
			path := filepath.Join(t.TempDir(), "cloudflared.exe")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := validatePlatform(path, "windows", test.host); (err == nil) != test.want {
				t.Fatalf("PE validation: %v", err)
			}
			if err := validatePlatform(path, "android", "arm64"); err == nil {
				t.Fatal("Windows binary accepted on Android")
			}
		})
	}
	for _, test := range []struct{ os, arch, want string }{
		{"windows", "amd64", "cloudflared-windows-amd64.exe"},
		{"windows", "arm64", "cloudflared-windows-amd64.exe"},
		{"linux", "arm", "cloudflared-linux-arm"},
		{"android", "arm64", ""},
		{"darwin", "arm64", ""},
	} {
		if got := nativeAsset(test.os, test.arch); got != test.want {
			t.Fatalf("%s/%s: %q", test.os, test.arch, got)
		}
	}
}
