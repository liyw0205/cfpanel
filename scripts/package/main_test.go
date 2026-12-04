package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateArchiveRequiresExactWhitelistAndVersion(t *testing.T) {
	makeArchive := func(entries map[string]string) []byte {
		t.Helper()
		var data bytes.Buffer
		writer := zip.NewWriter(&data)
		for name, content := range entries {
			file, err := writer.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write([]byte(content))
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	valid := map[string]string{"bin/cfpanel": "binary", "VERSION": "v1.2.3\n", "README.md": "readme", "LICENSE": "license", "THIRD_PARTY_NOTICES.md": "notices"}
	if err := validateArchive(makeArchive(valid), "v1.2.3"); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"../config.json": "secret", ".cfpanel/auth.json": "secret", "extra.txt": "extra"} {
		bad := make(map[string]string, len(valid)+1)
		for k, v := range valid {
			bad[k] = v
		}
		bad[name] = content
		if err := validateArchive(makeArchive(bad), "v1.2.3"); err == nil {
			t.Fatalf("accepted forbidden package entry %s", name)
		}
	}
	valid["VERSION"] = "v2.0.0\n"
	if err := validateArchive(makeArchive(valid), "v1.2.3"); err == nil {
		t.Fatal("accepted mismatched package version")
	}
	windows := map[string]string{"bin/cfpanel.exe": "binary", "VERSION": "v1.2.3\n", "README.md": "readme", "LICENSE": "license", "THIRD_PARTY_NOTICES.md": "notices"}
	if err := validatePackageArchive(makeArchive(windows), "v1.2.3", "windows-amd64"); err != nil {
		t.Fatalf("valid Windows package rejected: %v", err)
	}
	if err := validatePackageArchive(makeArchive(windows), "v1.2.3", "linux-amd64"); err == nil {
		t.Fatal("accepted Windows binary path for a Linux package")
	}
}

func TestPackageReleaseUsesPlatformExecutableName(t *testing.T) {
	root := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
	for _, name := range publicFiles {
		if err := os.WriteFile(name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, "cfpanel.exe")
	if err := os.WriteFile(binary, []byte("windows fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(root, "cfpanel-windows-amd64.zip")
	if err := packageRelease(binary, "v1.2.3", "windows-amd64", archivePath); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.Name == "bin/cfpanel.exe" {
			return
		}
	}
	t.Fatal("Windows archive does not contain bin/cfpanel.exe")
}

func TestPackageReleaseCreatesDeterministicWhitelistArchive(t *testing.T) {
	root := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
	for _, name := range publicFiles {
		if err := os.WriteFile(name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, "cfpanel")
	if err := os.WriteFile(binary, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(root, "first.zip"), filepath.Join(root, "second.zip")
	if err := packageRelease(binary, "v1.2.3", "linux-amd64", first); err != nil {
		t.Fatal(err)
	}
	if err := packageRelease(binary, "v1.2.3", "linux-amd64", second); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(first)
	b, _ := os.ReadFile(second)
	if !bytes.Equal(a, b) {
		t.Fatal("same package inputs produced different archive bytes")
	}
	if err := packageRelease(binary, "v1.2.3", "linux-amd64", first); err == nil {
		t.Fatal("overwrote existing archive")
	}
}
