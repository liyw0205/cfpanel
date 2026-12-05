package panelupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/store"
)

const maxCriticalFiles = 1024

var criticalFiles = []string{"config.json", "control.key", "auth.json", "cloudflare/cert.pem"}

func persistentIdentity(s *store.Store) (map[string]string, error) {
	return persistentIdentityContext(context.Background(), s)
}

func persistentIdentityContext(ctx context.Context, s *store.Store) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths := append([]string(nil), criticalFiles...)
	for _, name := range optionalDataFiles {
		if _, err := s.Stat(name); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		paths = append(paths, name)
	}
	tunnelsRoot := s.Path("tunnels")
	info, err := os.Lstat(tunnelsRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("unsafe critical tunnel directory")
		}
		dir, err := os.Open(tunnelsRoot)
		if err != nil {
			return nil, err
		}
		entries, readErr := dir.ReadDir(maxCriticalFiles + 1)
		closeErr := dir.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) || closeErr != nil {
			return nil, errors.Join(readErr, closeErr)
		}
		if len(entries) > maxCriticalFiles {
			return nil, errors.New("critical tunnel directory exceeds entry limit")
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink != 0 {
				return nil, errors.New("symbolic link in critical tunnel directory")
			}
			if !entry.IsDir() || !cloudflared.ValidUUID(entry.Name()) {
				continue
			}
			for _, name := range []string{"credentials.json", "config.yml", "state.json"} {
				paths = append(paths, filepath.Join("tunnels", entry.Name(), name))
			}
			if len(paths) > maxCriticalFiles {
				return nil, errors.New("critical persistence file count exceeds limit")
			}
		}
	}
	result := make(map[string]string, len(paths))
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.Contains(name, "..") || filepath.IsAbs(name) {
			return nil, errors.New("invalid critical persistence path")
		}
		info, err := os.Lstat(s.Path(name))
		if errors.Is(err, os.ErrNotExist) {
			if filepath.Base(name) == "state.json" {
				return nil, fmt.Errorf("missing critical tunnel state: %s", name)
			}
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
	return result, ctx.Err()
}

func criticalMatches(before map[string]string, s *store.Store) error {
	return criticalMatchesContext(context.Background(), before, s)
}

func criticalMatchesContext(ctx context.Context, before map[string]string, s *store.Store) error {
	after, err := persistentIdentityContext(ctx, s)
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
	return ctx.Err()
}
