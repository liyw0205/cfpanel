//go:build !windows

package store

import "os"

func replace(from, to string) error { return os.Rename(from, to) }
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
