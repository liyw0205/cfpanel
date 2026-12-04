//go:build windows

package panelupdate

import (
	"syscall"

	"golang.org/x/sys/windows"
)

func detachedAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}
