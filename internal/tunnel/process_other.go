//go:build !linux && !android

package tunnel

import (
	"context"
	"errors"
	"os"
)

func ensureRuntimePlatform() error { return errors.New("managed process runtime requires Linux") }
func captureIdentity(int) (processIdentity, byte, error) {
	return processIdentity{}, 0, ensureRuntimePlatform()
}
func waitForProcessExit(*os.Process) error                { return ensureRuntimePlatform() }
func reclaimProcess(context.Context, processRecord) error { return ensureRuntimePlatform() }
