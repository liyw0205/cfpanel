//go:build windows

package tunnel

import (
	"os"
	"os/exec"
)

func configureProcess(cmd *exec.Cmd) {}
func terminateProcess(process *os.Process, identity processIdentity, kill bool) error {
	return process.Kill()
}
