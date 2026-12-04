package panelupdate

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"golang.org/x/mod/semver"
)

var requiredEntries = map[string]bool{
	"bin/cfpanel": true, "VERSION": true, "README.md": true, "LICENSE": true, "THIRD_PARTY_NOTICES.md": true,
}

func validVersion(value string) bool { return cloudflared.ValidTag(value) }

func normalizeVersion(value string) string {
	return "v" + strings.TrimPrefix(value, "v")
}

func selectAsset(assets []Asset, name string) (Asset, error) {
	var selected *Asset
	for i := range assets {
		if assets[i].Name != name {
			continue
		}
		if selected != nil {
			return Asset{}, errors.New("duplicate CFPanel platform package")
		}
		item := assets[i]
		selected = &item
	}
	if selected == nil {
		return Asset{}, errors.New("CFPanel release has no package for this platform")
	}
	if selected.Size <= 0 || selected.Size > maxPackageSize {
		return Asset{}, errors.New("invalid CFPanel package size")
	}
	return *selected, nil
}

func parseDigest(raw string) (string, error) {
	if !strings.HasPrefix(raw, "sha256:") {
		return "", errors.New("official CFPanel package SHA-256 digest is unavailable")
	}
	digest := strings.TrimPrefix(raw, "sha256:")
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("invalid official CFPanel package digest")
	}
	return strings.ToLower(digest), nil
}

func hashFile(name string, limit int64) (string, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > limit {
		return "", errors.New("binary is not a regular file or exceeds its limit")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, limit+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractPackage(archivePath, dir, version string) (string, error) {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", errors.New("invalid CFPanel release archive")
	}
	defer archive.Close()
	if len(archive.File) != len(requiredEntries) {
		return "", errors.New("CFPanel archive entry count does not match the release whitelist")
	}
	seen := map[string]bool{}
	var binary *zip.File
	var versionFile *zip.File
	for _, file := range archive.File {
		if file.Name == "" || filepath.IsAbs(file.Name) || strings.Contains(file.Name, "\\") || filepath.Clean(file.Name) != file.Name || strings.HasPrefix(file.Name, "../") || !requiredEntries[file.Name] || seen[file.Name] {
			return "", fmt.Errorf("forbidden or duplicate CFPanel archive entry %q", file.Name)
		}
		if file.Mode()&os.ModeSymlink != 0 || file.FileInfo().IsDir() {
			return "", errors.New("CFPanel archive links and directories are not accepted")
		}
		if file.UncompressedSize64 > uint64(maxBinarySize) && file.Name == "bin/cfpanel" || file.UncompressedSize64 > 4<<20 && file.Name != "bin/cfpanel" {
			return "", errors.New("CFPanel archive entry exceeds its size limit")
		}
		seen[file.Name] = true
		if file.Name == "bin/cfpanel" {
			binary = file
		}
		if file.Name == "VERSION" {
			versionFile = file
		}
	}
	for name := range requiredEntries {
		if !seen[name] {
			return "", fmt.Errorf("CFPanel archive is missing %s", name)
		}
	}
	if versionFile == nil || binary == nil {
		return "", errors.New("CFPanel archive is missing its binary or version")
	}
	r, err := versionFile.Open()
	if err != nil {
		return "", err
	}
	versionData, readErr := io.ReadAll(io.LimitReader(r, 257))
	closeErr := r.Close()
	if readErr != nil || closeErr != nil || string(versionData) != version+"\n" {
		return "", errors.New("CFPanel archive VERSION does not match release metadata")
	}
	reader, err := binary.Open()
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "new-cfpanel")
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		reader.Close()
		return "", err
	}
	_, copyErr := io.Copy(out, io.LimitReader(reader, maxBinarySize+1))
	closeReaderErr := reader.Close()
	syncErr := out.Sync()
	closeOutErr := out.Close()
	if err := errors.Join(copyErr, closeReaderErr, syncErr, closeOutErr); err != nil {
		_ = os.Remove(dest)
		return "", err
	}
	if info, err := os.Stat(dest); err != nil || info.Size() == 0 || info.Size() > maxBinarySize {
		_ = os.Remove(dest)
		return "", errors.New("extracted CFPanel binary has an invalid size")
	}
	if err := os.Chmod(dest, 0700); err != nil {
		_ = os.Remove(dest)
		return "", err
	}
	if _, err := hashFile(dest, maxBinarySize); err != nil {
		_ = os.Remove(dest)
		return "", err
	}
	return dest, nil
}

func versionCompare(a, b string) int { return semver.Compare(normalizeVersion(a), normalizeVersion(b)) }
