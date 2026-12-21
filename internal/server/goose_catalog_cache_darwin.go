package server

import (
	"os"
	"syscall"
)

func gooseFileChangeIdentity(_ string, info os.FileInfo) any {
	stat := info.Sys().(*syscall.Stat_t)
	return []any{stat.Ino, stat.Ctimespec}
}
