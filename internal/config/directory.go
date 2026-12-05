package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func DefaultDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return defaultDataDir(runtime.GOOS, effectiveUID(), home, os.Getenv), nil
}

func defaultDataDir(platform string, uid int, home string, getenv func(string) string) string {
	if platform == "windows" {
		base := getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "CFPanel", "data")
	}
	if platform == "linux" && uid == 0 {
		return "/var/lib/cfpanel"
	}
	base := getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "cfpanel")
}

// Existing directories keep their absolute tunnel paths; relocation is never implicit.
func ResolveDataDir(explicit string) (string, bool, error) {
	if explicit != "" {
		dir, err := filepath.Abs(explicit)
		return dir, false, err
	}
	if dir := os.Getenv("CFPANEL_DATA_DIR"); dir != "" {
		absolute, err := filepath.Abs(dir)
		return absolute, false, err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return "", false, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", false, err
	}
	fallback, err := DefaultDataDir()
	if err != nil {
		return "", false, err
	}
	return resolveInstalledDir(executable, cwd, fallback)
}

func resolveInstalledDir(executable, cwd, fallback string) (string, bool, error) {
	root := filepath.Dir(filepath.Dir(executable))
	record := filepath.Join(root, "DATA_DIR")
	info, err := os.Lstat(record)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 4096 {
			return "", false, errors.New("invalid installation DATA_DIR record")
		}
		data, err := os.ReadFile(record)
		dir := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
		if err != nil || !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n\x00") {
			return "", false, errors.New("invalid installation DATA_DIR record")
		}
		return filepath.Clean(dir), false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	var found string
	for _, candidate := range []string{filepath.Join(root, "data"), filepath.Join(cwd, ".cfpanel")} {
		candidate = filepath.Clean(candidate)
		if info, err := os.Lstat(filepath.Join(candidate, "config.json")); err == nil {
			if !info.Mode().IsRegular() {
				return "", false, errors.New("invalid legacy configuration; specify --data-dir")
			}
			if found != "" && found != candidate {
				return "", false, errors.New("multiple legacy data directories found; specify --data-dir")
			}
			found = candidate
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("inspect legacy data directory: %w", err)
		}
	}
	if found != "" {
		return found, true, nil
	}
	return fallback, false, nil
}
