package terminal

import (
	"os"

	"golang.org/x/sys/unix"
)

func peerCredentials(fd, pid int) bool {
	actual, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	cred, e := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	return err == nil && e == nil && actual == pid && cred.Uid == uint32(os.Geteuid())
}
