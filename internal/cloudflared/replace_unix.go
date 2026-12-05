//go:build !windows

package cloudflared

import "os"

func replaceBinary(from, to string) error { return os.Rename(from, to) }
