package tunnel

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestWindowsProcessHelper(t *testing.T) {
	if os.Getenv("CFPANEL_WINDOWS_PROCESS_FIXTURE") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestWindowsProcessIdentityAndReusedPID(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsProcessHelper$")
	cmd.Env = append(os.Environ(), "CFPANEL_WINDOWS_PROCESS_FIXTURE=1")
	configureProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	identity, _, err := captureIdentity(cmd.Process.Pid)
	if err != nil || !validProcessIdentity(identity) {
		t.Fatalf("Windows identity: %+v %v", identity, err)
	}
	wrong := identity
	wrong.StartTicks++
	if err := terminateProcess(cmd.Process, wrong, true); err == nil {
		t.Fatal("changed process creation time was accepted")
	}
	if err := reclaimProcess(context.Background(), processRecord{Identity: wrong}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := reclaimProcess(ctx, processRecord{Identity: identity}); err == nil {
		t.Fatal("cancelled recovery sent termination")
	}
	if err := terminateProcess(cmd.Process, identity, true); err != nil {
		t.Fatal(err)
	}
	if err := waitForProcessExit(cmd.Process); err != nil {
		t.Fatal(err)
	}
}
