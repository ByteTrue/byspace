//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

func previewIdentity(_ *os.File, st os.FileInfo) (uint64, uint64, error) {
	info, ok := st.Sys().(*syscall.Stat_t)
	if !ok || info.Ino == 0 {
		return 0, 0, changedFile
	}
	return uint64(info.Dev), uint64(info.Ino), nil
}

func singleFileLink(f *os.File, st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Stat_t)
	return ok && info.Nlink == 1
}
