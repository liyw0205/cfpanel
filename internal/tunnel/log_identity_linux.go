//go:build linux || android

package tunnel

import (
	"encoding/hex"
	"errors"
	"os"
	"syscall"
)

func logFileIdentity(info os.FileInfo) (string, string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", "", errors.New("cannot identify tunnel log file")
	}
	device := make([]byte, 8)
	inode := make([]byte, 8)
	for i := range device {
		device[7-i] = byte(uint64(stat.Dev) >> (i * 8))
		inode[7-i] = byte(uint64(stat.Ino) >> (i * 8))
	}
	return hex.EncodeToString(device), hex.EncodeToString(inode), nil
}
