//go:build !linux && !android && !windows

package tunnel

import (
	"os"
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func terminateProcess(process *os.Process, identity processIdentity, kill bool) error {
	signal := syscall.SIGTERM
	if kill {
		signal = syscall.SIGKILL
	}
	err := syscall.Kill(-process.Pid, signal)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}
