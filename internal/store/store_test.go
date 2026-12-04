package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnershipAtomicWriteAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected exclusive owner, got %v", err)
	}
	for _, value := range []string{"first", "second"} {
		if err = s.Write("nested/file", []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(s.Path("nested/file"))
	if err != nil || string(b) != "second" {
		t.Fatalf("replacement failed: %s %v", b, err)
	}
	for _, name := range []string{"../escape", "/absolute", ".."} {
		if err = s.Write(name, []byte("bad")); err == nil {
			t.Fatalf("accepted unsafe name %q", name)
		}
	}
	info, _ := os.Stat(s.Path("nested/file"))
	if info.Mode().Perm() != 0600 {
		t.Errorf("permissions %v", info.Mode())
	}
	if err = os.Symlink(t.TempDir(), s.Path("redirect")); err == nil {
		if err = s.Write("redirect/escape", []byte("bad")); err == nil {
			t.Fatal("write followed a storage symlink")
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Close()
}
