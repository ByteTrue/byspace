//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

func singleFileLink(f *os.File, st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Stat_t)
	return ok && info.Nlink == 1
}
