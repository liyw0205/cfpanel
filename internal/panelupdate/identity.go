package panelupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/store"
)

var criticalFiles = []string{"config.json", "control.key", "auth.json", "cloudflare/cert.pem"}

func persistentIdentity(s *store.Store) (map[string]string, error) {
	paths := append([]string(nil), criticalFiles...)
	tunnelsRoot := s.Path("tunnels")
	entries, err := os.ReadDir(tunnelsRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		for _, name := range []string{"credentials.json", "config.yml"} {
			paths = append(paths, filepath.Join("tunnels", entry.Name(), name))
		}
	}
	result := make(map[string]string, len(paths))
	for _, name := range paths {
		if strings.Contains(name, "..") || filepath.IsAbs(name) {
			return nil, errors.New("invalid critical persistence path")
		}
		info, err := os.Lstat(s.Path(name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 1<<20 {
			return nil, errors.New("critical persistence file is not a safe regular file")
		}
		data, err := s.Read(name, 1<<20)
		if err != nil {
			return nil, err
		}
		hash := sha256.Sum256(data)
		result[name] = hex.EncodeToString(hash[:])
	}
	return result, nil
}

func criticalMatches(before map[string]string, s *store.Store) error {
	after, err := persistentIdentity(s)
	if err != nil {
		return err
	}
	if len(before) != len(after) {
		return errors.New("CFPanel update changed persistent file set")
	}
	for name, digest := range before {
		if after[name] != digest {
			return errors.New("CFPanel update changed persistent file " + name)
		}
	}
	return nil
}
