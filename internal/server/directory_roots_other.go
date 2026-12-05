//go:build !windows

package server

import "path/filepath"

func localDriveRoots() []directoryEntry {
	return []directoryEntry{{Name: "根目录", Path: string(filepath.Separator)}}
}
