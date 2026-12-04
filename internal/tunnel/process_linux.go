//go:build linux || android

package tunnel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func ensureRuntimePlatform() error { return nil }
func configureProcess(cmd *exec.Cmd) {
	// Pdeathsig is tied to the creating OS thread, not the Go process lifetime.
	// Graceful shutdown and persisted identity recovery own connector cleanup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func captureIdentity(pid int) (processIdentity, byte, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return processIdentity{}, 0, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return processIdentity{}, 0, errors.New("invalid process stat")
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 || len(fields[0]) != 1 {
		return processIdentity{}, 0, errors.New("invalid process stat fields")
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return processIdentity{}, 0, err
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return processIdentity{}, 0, err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return processIdentity{}, 0, err
	}
	return processIdentity{PID: pid, Group: group, BootID: strings.TrimSpace(string(boot)), StartTicks: start}, fields[0][0], nil
}

func terminateProcess(process *os.Process, identity processIdentity, kill bool) error {
	current, _, err := captureIdentity(process.Pid)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if current != identity || identity.PID != identity.Group {
		return errors.New("tunnel process identity changed; no signal sent")
	}
	signal := syscall.SIGTERM
	if kill {
		signal = syscall.SIGKILL
	}
	// The child has not been reaped: waitid uses WNOWAIT, and Wait runs under r.mu.
	err = syscall.Kill(-identity.Group, signal)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func waitForProcessExit(process *os.Process) error {
	for {
		err := unix.Waitid(unix.P_PID, process.Pid, nil, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

func reclaimProcess(ctx context.Context, record processRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, state, err := captureIdentity(record.Identity.PID)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if current != record.Identity || state == 'Z' || state == 'X' {
		return nil
	}
	fd, err := unix.PidfdOpen(current.PID, 0)
	if err != nil {
		return errors.New("cannot pin recorded tunnel process; recovery requires pidfd support")
	}
	defer unix.Close(fd)
	confirmed, state, err := captureIdentity(current.PID)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if confirmed != record.Identity || state == 'Z' || state == 'X' {
		return nil
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(current.PID), "cmdline"))
	if err != nil {
		return err
	}
	arguments := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	if !slices.Equal(arguments, record.Arguments) {
		return errors.New("recorded tunnel arguments changed; no signal sent")
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		_, err := unix.Poll(fds, 50)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return err
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	if _, err := unix.Poll(fds, 3000); err != nil {
		return err
	}
	if fds[0].Revents&unix.POLLIN == 0 {
		return errors.New("recorded tunnel did not stop")
	}
	return nil
}
