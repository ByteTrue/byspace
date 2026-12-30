package store

import (
	"fmt"
	"os"
	"syscall"
)

func directoryIdentity(_ string, info os.FileInfo) (string, error) {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x:%x:%x", st.Dev, st.Ino, st.Birthtimespec.Sec, st.Birthtimespec.Nsec), nil
}

func codexLinkIdentity(path string, info os.FileInfo) (string, error) {
	return directoryIdentity(path, info)
}
