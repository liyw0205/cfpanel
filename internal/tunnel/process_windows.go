//go:build windows

package tunnel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func ensureRuntimePlatform() error { return nil }

func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

func handleIdentity(handle windows.Handle, pid int) (processIdentity, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return processIdentity{}, err
	}
	return processIdentity{PID: pid, Group: pid, StartTicks: uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), Platform: "windows"}, nil
}

func captureIdentity(pid int) (processIdentity, byte, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return processIdentity{}, 0, err
	}
	defer windows.CloseHandle(handle)
	identity, err := handleIdentity(handle, pid)
	return identity, 0, err
}

func terminateProcess(process *os.Process, identity processIdentity, kill bool) error {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(process.Pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return terminateHandle(handle, identity, kill)
}

func terminateHandle(handle windows.Handle, identity processIdentity, kill bool) error {
	current, err := handleIdentity(handle, identity.PID)
	if err != nil {
		return err
	}
	if current != identity || !validProcessIdentity(identity) {
		return errors.New("tunnel process identity changed; no termination sent")
	}
	if state, err := windows.WaitForSingleObject(handle, 0); err != nil {
		return err
	} else if state == windows.WAIT_OBJECT_0 {
		return nil
	}
	// A detached service has no console. In that case use the verified handle,
	// never taskkill by name or an unverified PID.
	if !kill && windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(identity.Group)) == nil {
		return nil
	}
	return windows.TerminateProcess(handle, 1)
}

func waitForProcessExit(process *os.Process) error {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	_, err = windows.WaitForSingleObject(handle, windows.INFINITE)
	return err
}

func reclaimProcess(ctx context.Context, record processRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(record.Identity.PID))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	identity, err := handleIdentity(handle, record.Identity.PID)
	if err != nil {
		return err
	}
	if identity != record.Identity {
		return nil
	}
	if state, err := windows.WaitForSingleObject(handle, 0); err != nil {
		return err
	} else if state == windows.WAIT_OBJECT_0 {
		return nil
	}
	image := make([]uint16, 32768)
	size := uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &size); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(image[:size])), filepath.Clean(record.Snapshot.Binary)) {
		return errors.New("recorded tunnel executable changed; no termination sent")
	}
	if err := terminateHandle(handle, record.Identity, false); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := windows.WaitForSingleObject(handle, 50)
		if err != nil || state == windows.WAIT_OBJECT_0 {
			return err
		}
		if time.Now().After(deadline) {
			break
		}
	}
	if err := terminateHandle(handle, record.Identity, true); err != nil {
		return err
	}
	state, err := windows.WaitForSingleObject(handle, 3000)
	if err != nil {
		return err
	}
	if state != windows.WAIT_OBJECT_0 {
		return errors.New("recorded tunnel did not stop")
	}
	return nil
}
