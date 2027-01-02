package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// MkdirPrivate sets the owner at creation. An elevated process can otherwise
// default to the Administrators group. Never take ownership of an existing path.
func MkdirPrivate(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	var attr windows.SecurityAttributes
	attr.Length = uint32(unsafe.Sizeof(attr))
	attr.SecurityDescriptor = sd
	if err := windows.CreateDirectory(name, &attr); err != nil {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return nil
}

func checkPrivate(dir string) error {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !owner.Equals(user.User.Sid) {
		return fmt.Errorf("BySpace home must belong to the current user: %s", dir)
	}
	return nil
}

func lock(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

func pipe(home string) (string, string, error) {
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := token.User.Sid.String()
	name := fmt.Sprintf("\\\\.\\pipe\\byspace-%s-%x", sid, sha256.Sum256([]byte(strings.ToLower(home))))
	return name, "D:P(A;;GA;;;" + sid + ")", nil
}
func Listen(home string) (net.Listener, error) {
	name, acl, err := pipe(home)
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: acl})
}
func Dial(ctx context.Context, home string) (net.Conn, error) {
	name, _, err := pipe(home)
	if err != nil {
		return nil, err
	}
	return dial(ctx, name)
}
func dial(ctx context.Context, name string) (net.Conn, error) {
	connection, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := verifyPipeServer(connection); err != nil {
		connection.Close()
		return nil, err
	}
	return connection, nil
}

// The user-only pipe DACL authenticates the caller. Check the other direction
// before sending a private request: knowing a pipe name proves no identity.
func verifyPipeServer(c net.Conn) error {
	file, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("local owner pipe handle unavailable")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(file.Fd()), &pid); err != nil {
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err = windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	peer, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !peer.User.Sid.Equals(current.User.Sid) {
		return fmt.Errorf("untrusted local owner pipe")
	}
	return nil
}

func DesktopPath(home string) string {
	name, _, _ := pipe(home)
	return strings.Replace(name, "byspace-", "byspace-owner-", 1)
}
func ListenDesktop(home string) (net.Listener, error) {
	_, acl, err := pipe(home)
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(DesktopPath(home), &winio.PipeConfig{SecurityDescriptor: acl})
}
func DialDesktop(ctx context.Context, home string) (net.Conn, error) {
	name := DesktopPath(home)
	if name == "" {
		return nil, fmt.Errorf("missing user identity")
	}
	return dial(ctx, name)
}
