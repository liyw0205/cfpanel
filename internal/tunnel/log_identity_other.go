//go:build !linux && !android

package tunnel

import "os"

func logFileIdentity(os.FileInfo) (string, string, error) {
	return "0000000000000000", "0000000000000000", nil
}
