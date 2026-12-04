//go:build !windows

package panelupdate

import "syscall"

func detachedAttributes() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
