package terminal

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

func principal() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

func workerPeer(c net.Conn, pid int, client bool) bool {
	file, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	query := windows.GetNamedPipeServerProcessId
	if client {
		query = windows.GetNamedPipeClientProcessId
	}
	var actual uint32
	return query(windows.Handle(file.Fd()), &actual) == nil && int(actual) == pid
}

func pipe(nonce string) string { return `\\.\pipe\byspace-pty-` + nonce }
func workerListen(id identity) (net.Listener, error) {
	return winio.ListenPipe(pipe(id.Nonce), &winio.PipeConfig{
		SecurityDescriptor: fmt.Sprintf("O:%sD:P(A;;GRGW;;;%s)", id.Principal, id.Principal),
		InputBufferSize:    65536, OutputBufferSize: 65536,
	})
}

func workerDial(ctx context.Context, id identity) (net.Conn, error) {
	return winio.DialPipeContext(ctx, pipe(id.Nonce))
}

func detachWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// The handoff directory may inherit a permissive Windows ACL. Only the
// current user's logon can open a grant, including the cleanup capability.
func protect(data []byte, seal bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errFence
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func contain(cmd *pty.Cmd) (func() error, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	cmd.Job = uintptr(job)
	return func() error {
		defer windows.CloseHandle(job)
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return err
		}
		// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION includes all descendants,
		// including processes whose immediate parent has already gone away.
		var accounting struct {
			Times                             [4]int64
			Faults, Total, Active, Terminated uint32
		}
		for end := time.Now().Add(3 * time.Second); ; {
			if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil); err != nil {
				return err
			}
			if accounting.Active == 0 {
				return nil
			}
			if time.Now().After(end) {
				return fmt.Errorf("terminal job still has %d processes", accounting.Active)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}, nil
}
