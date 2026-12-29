//go:build !windows

package server

import (
	"os"
	"syscall"
)

func archiveFileID(path string) ([2]uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return [2]uint64{}, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	return [2]uint64{uint64(stat.Dev), uint64(stat.Ino)}, nil
}
