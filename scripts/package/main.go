package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

var publicFiles = []string{"README.md", "LICENSE", "THIRD_PARTY_NOTICES.md"}
var packageTargets = map[string]bool{
	"linux-amd64": true, "linux-arm64": true, "linux-armv7": true, "linux-386": true,
	"android-arm64": true, "windows-amd64": true, "windows-arm64": true,
	"darwin-amd64": true, "darwin-arm64": true,
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	binary := flag.String("binary", "", "built CFPanel executable")
	version := flag.String("version", "", "release version")
	target := flag.String("target", "", "package target, for example linux-amd64")
	output := flag.String("output", "", "output zip archive")
	flag.Parse()
	if *binary == "" || *version == "" || *target == "" || *output == "" {
		return errors.New("usage: package -binary FILE -version VERSION -target TARGET -output FILE")
	}
	if !validPackageVersion(*version) || strings.ContainsAny(*target, "/\\") || len(*target) > 64 {
		return errors.New("invalid version or target")
	}
	return packageRelease(*binary, *version, *target, *output)
}

func packageRelease(binary, version, target, output string) error {
	if !validPackageVersion(version) || !packageTargets[target] {
		return errors.New("invalid package version or target")
	}
	binaryEntry := "bin/cfpanel"
	if strings.HasPrefix(target, "windows-") {
		binaryEntry += ".exe"
	}
	info, err := os.Lstat(binary)
	if err != nil {
		return err
	}
	requiresUnixExecutableBit := !strings.HasPrefix(target, "windows-")
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || (requiresUnixExecutableBit && info.Mode().Perm()&0111 == 0) {
		return errors.New("binary must be a regular executable file")
	}
	for _, name := range publicFiles {
		item, err := os.Lstat(name)
		if err != nil {
			return fmt.Errorf("required package file %s: %w", name, err)
		}
		if !item.Mode().IsRegular() || item.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("required package file %s is not regular", name)
		}
	}
	if existing, err := os.Lstat(output); err == nil {
		if !existing.Mode().IsRegular() || existing.Mode()&os.ModeSymlink != 0 {
			return errors.New("output must be a regular file")
		}
		return errors.New("output already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".cfpanel-package-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	zipWriter := zip.NewWriter(tmp)
	files := []struct{ archive, local string }{{binaryEntry, binary}, {"VERSION", ""}}
	for _, name := range publicFiles {
		files = append(files, struct{ archive, local string }{name, name})
	}
	for _, file := range files {
		var data []byte
		mode := os.FileMode(0644)
		if file.local == "" {
			data = []byte(version + "\n")
		} else {
			data, err = readRegular(file.local, 64<<20)
			if err != nil {
				zipWriter.Close()
				tmp.Close()
				return err
			}
			if file.archive == "bin/cfpanel" {
				mode = 0755
			}
		}
		header := &zip.FileHeader{Name: file.archive, Method: zip.Deflate}
		header.SetMode(mode)
		header.SetModTime(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC))
		writer, err := zipWriter.CreateHeader(header)
		if err == nil {
			_, err = writer.Write(data)
		}
		if err != nil {
			zipWriter.Close()
			tmp.Close()
			return err
		}
	}
	if err := zipWriter.Close(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	archive, err := os.ReadFile(tmpName)
	if err != nil {
		return err
	}
	if err := validatePackageArchive(archive, version, target); err != nil {
		return err
	}
	dst, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	src, err := os.Open(tmpName)
	if err == nil {
		_, err = io.Copy(dst, src)
		closeSrcErr := src.Close()
		if err == nil {
			err = closeSrcErr
		}
	}
	if err == nil {
		err = dst.Sync()
	}
	closeDstErr := dst.Close()
	if err == nil {
		err = closeDstErr
	}
	if err != nil {
		_ = os.Remove(output)
		return err
	}
	if err := os.Remove(tmpName); err != nil {
		_ = os.Remove(output)
		return err
	}
	if err := syncDirectory(filepath.Dir(output)); err != nil {
		return err
	}
	hash := sha256.Sum256(archive)
	fmt.Printf("%s  %s\n", hex.EncodeToString(hash[:]), filepath.Base(output))
	return nil
}

func readRegular(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > limit {
		return nil, fmt.Errorf("%s is not a regular file or exceeds its limit", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds its size limit", name)
	}
	return data, err
}

func validPackageVersion(version string) bool {
	if version == "" || len(version) > 64 || strings.ContainsAny(version, "/\\") {
		return false
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	return semver.IsValid(version) && semver.Canonical(version) != ""
}

func validateArchive(data []byte, version string) error {
	return validatePackageArchive(data, version, "linux-amd64")
}

func validatePackageArchive(data []byte, version, target string) error {
	if !packageTargets[target] {
		return errors.New("unsupported package target")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	binaryEntry := "bin/cfpanel"
	if strings.HasPrefix(target, "windows-") {
		binaryEntry += ".exe"
	}
	want := map[string]bool{binaryEntry: true, "VERSION": true, "README.md": true, "LICENSE": true, "THIRD_PARTY_NOTICES.md": true}
	seen := map[string]bool{}
	for _, file := range reader.File {
		if file.Name == "" || filepath.IsAbs(file.Name) || strings.Contains(file.Name, "\\") || filepath.Clean(file.Name) != file.Name || strings.HasPrefix(file.Name, "../") || !want[file.Name] || seen[file.Name] {
			return fmt.Errorf("package archive contains a forbidden entry %q", file.Name)
		}
		if file.Mode()&os.ModeSymlink != 0 || file.FileInfo().IsDir() {
			return errors.New("package archive cannot contain links or directories")
		}
		seen[file.Name] = true
		if file.Name == "VERSION" {
			rc, err := file.Open()
			if err != nil {
				return err
			}
			content, readErr := io.ReadAll(io.LimitReader(rc, 256))
			closeErr := rc.Close()
			if readErr != nil || closeErr != nil || string(content) != version+"\n" {
				return errors.New("archive VERSION does not match release version")
			}
		}
	}
	if len(seen) != len(want) {
		missing := []string{}
		for name := range want {
			if !seen[name] {
				missing = append(missing, name)
			}
		}
		sort.Strings(missing)
		return fmt.Errorf("package is missing required entries: %s", strings.Join(missing, ", "))
	}
	return nil
}

func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
