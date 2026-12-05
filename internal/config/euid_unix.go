//go:build !windows

package config

import "os"

func effectiveUID() int { return os.Geteuid() }
