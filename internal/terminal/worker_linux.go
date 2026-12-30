package terminal

import (
	"os"

	"golang.org/x/sys/unix"
)

func peerCredentials(fd, pid int) bool {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	return err == nil && int(cred.Pid) == pid && cred.Uid == uint32(os.Geteuid())
}
