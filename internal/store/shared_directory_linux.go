package store

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Include creation time because a deleted directory's inode can be reused.
func directoryIdentity(path string, _ os.FileInfo) (string, error) {
	return filesystemIdentity(path, unix.S_IFDIR)
}

func codexLinkIdentity(path string, _ os.FileInfo) (string, error) {
	return filesystemIdentity(path, unix.S_IFLNK)
}

func filesystemIdentity(path string, kind uint16) (string, error) {
	var st unix.Statx_t
	const required = unix.STATX_INO | unix.STATX_BTIME | unix.STATX_TYPE
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, required, &st)
	if err == unix.ENOSYS || err == unix.EOPNOTSUPP {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if st.Mask&required != required {
		// The run can launch, but without birth time it cannot prove a later Undo is safe.
		return "", nil
	}
	if st.Mode&unix.S_IFMT != kind {
		return "", errSharedDirectoryChanged
	}
	return fmt.Sprintf("%x:%x:%x:%x:%x", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec), nil
}
