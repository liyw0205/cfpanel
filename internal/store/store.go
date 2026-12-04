package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gofrs/flock"
)

var ErrLocked = errors.New("data directory is owned by another CFPanel instance")

type Store struct {
	Dir  string
	lock *flock.Flock
}

func Open(dir string) (*Store, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("data directory must be a real directory")
	}
	if err = os.Chmod(absolute, 0700); err != nil {
		return nil, err
	}
	l := flock.New(filepath.Join(absolute, "instance.lock"))
	if info, err := os.Lstat(filepath.Join(absolute, "instance.lock")); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("instance lock must not be a symbolic link")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ok, err := l.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock data directory: %w", err)
	}
	if !ok {
		return nil, ErrLocked
	}
	return &Store{Dir: absolute, lock: l}, nil
}

func (s *Store) Close() error { return s.lock.Close() }

func (s *Store) Path(name string) string { return filepath.Join(s.Dir, name) }

func (s *Store) Stat(name string) (os.FileInfo, error) {
	if err := s.checkPath(name, true); err != nil {
		return nil, err
	}
	return os.Lstat(s.Path(name))
}

func (s *Store) Read(name string, limit int64) ([]byte, error) {
	if err := s.checkPath(name, true); err != nil {
		return nil, err
	}
	f, err := os.Open(s.Path(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("file exceeds size limit")
	}
	return b, err
}

func (s *Store) Mkdir(name string) (string, error) {
	if err := s.checkPath(name, true); err != nil {
		return "", err
	}
	dir := s.Path(name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *Store) Remove(name string) error {
	if err := s.checkPath(name, true); err != nil {
		return err
	}
	err := os.Remove(s.Path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) RemoveTree(name string) error {
	if err := s.checkPath(name, true); err != nil {
		return err
	}
	return os.RemoveAll(s.Path(name))
}

func SyncDirectory(dir string) error { return syncDir(dir) }

func safeName(name string) bool {
	return name != "" && !filepath.IsAbs(name) && name != "." &&
		name != ".." && !strings.HasPrefix(filepath.Clean(name), ".."+string(filepath.Separator))
}

func (s *Store) checkPath(name string, includeTarget bool) error {
	if !safeName(name) {
		return errors.New("invalid storage path")
	}
	parts := strings.Split(filepath.Clean(name), string(filepath.Separator))
	current, limit := s.Dir, len(parts)
	if !includeTarget {
		limit--
	}
	for i := 0; i < limit; i++ {
		current = filepath.Join(current, parts[i])
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("symbolic link in storage path")
		}
		if i < limit-1 && !info.IsDir() {
			return errors.New("non-directory storage parent")
		}
	}
	return nil
}

func (s *Store) ReadJSON(name string, dst any) error {
	if err := s.checkPath(name, true); err != nil {
		return err
	}
	f, err := os.Open(s.Path(name))
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 64<<20 {
		return errors.New("stored document exceeds size limit")
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func (s *Store) WriteJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > 64<<20 {
		return errors.New("stored document exceeds size limit")
	}
	return s.Write(name, append(data, '\n'))
}

func (s *Store) Write(name string, data []byte) error {
	if err := s.checkPath(name, true); err != nil {
		return err
	}
	target := s.Path(name)
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("refusing to overwrite a symbolic link")
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(parent, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = replace(f.Name(), target); err != nil {
		return err
	}
	return syncDir(parent)
}

func Secret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
