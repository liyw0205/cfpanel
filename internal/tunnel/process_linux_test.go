//go:build linux || android

package tunnel

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestProcessIdentityHelper(t *testing.T) {
	if os.Getenv("CFPANEL_PROCESS_HELPER") == "1" {
		for {
			time.Sleep(time.Hour)
		}
	}
}

func helperProcess(t *testing.T) (*exec.Cmd, processRecord) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestProcessIdentityHelper$")
	cmd.Env = append(os.Environ(), "CFPANEL_PROCESS_HELPER=1")
	configureProcess(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	identity, _, err := captureIdentity(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	record := processRecord{Schema: 1, Identity: identity, Arguments: cmd.Args}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd, record
}

func TestReclaimRejectsReusedPIDAndChangedArguments(t *testing.T) {
	for _, change := range []string{"start-ticks", "boot-id", "arguments"} {
		t.Run(change, func(t *testing.T) {
			cmd, record := helperProcess(t)
			switch change {
			case "start-ticks":
				record.Identity.StartTicks++
			case "boot-id":
				record.Identity.BootID = "00000000-0000-0000-0000-000000000000"
			case "arguments":
				record.Arguments = append(record.Arguments, "unexpected")
			}
			err := reclaimProcess(context.Background(), record)
			if change == "arguments" && err == nil {
				t.Fatal("changed arguments accepted")
			}
			if change != "arguments" && err != nil {
				t.Fatalf("stale process identity should be ignored: %v", err)
			}
			if err := cmd.Process.Signal(os.Signal(nil)); err == nil {
				t.Fatal("helper exited after rejected recovery")
			}
		})
	}
}

func TestReclaimSignalsOnlyVerifiedProcess(t *testing.T) {
	cmd, record := helperProcess(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := reclaimProcess(ctx, record); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("helper did not receive termination")
	}
}

func TestReclaimHonorsCancelledContextBeforeSignal(t *testing.T) {
	cmd, record := helperProcess(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := reclaimProcess(ctx, record); err == nil {
		t.Fatal("cancelled recovery proceeded")
	}
	if err := cmd.Process.Signal(os.Signal(nil)); err == nil {
		t.Fatal("cancelled recovery signalled the process")
	}
}
