package server

import "golang.org/x/sys/windows"

func localDriveRoots() []directoryEntry {
	roots := []directoryEntry{}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return roots
	}
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		path := string(rune('A'+i)) + `:\`
		ptr, err := windows.UTF16PtrFromString(path)
		if err != nil {
			continue
		}
		kind := windows.GetDriveType(ptr)
		if kind == windows.DRIVE_FIXED || kind == windows.DRIVE_REMOVABLE || kind == windows.DRIVE_RAMDISK {
			roots = append(roots, directoryEntry{Name: path, Path: path})
		}
	}
	return roots
}
