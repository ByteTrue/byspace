package msp

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// os/exec.StdinPipe uses synchronous Windows handles. OpenFile must register
// the parent's overlapped writer with the runtime poller to make deadlines
// and Close interrupt a full pipe; the child keeps a synchronous reader.
func inputPipe() (*os.File, *os.File, error) {
	name := fmt.Sprintf(`\\.\pipe\byspace-msp-%d-%s`, os.Getpid(), rand.Text())
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	reader, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_FIRST_PIPE_INSTANCE, windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 64*1024, 64*1024, 0, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create MSP input pipe: %w", err)
	}
	input := os.NewFile(uintptr(reader), name)
	if err := windows.SetHandleInformation(reader, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = input.Close()
		return nil, nil, err
	}
	writer, err := os.OpenFile(name, os.O_WRONLY|int(windows.FILE_FLAG_OVERLAPPED), 0600)
	if err != nil {
		_ = input.Close()
		return nil, nil, fmt.Errorf("open MSP input pipe: %w", err)
	}
	if err := windows.ConnectNamedPipe(reader, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		_ = input.Close()
		_ = writer.Close()
		return nil, nil, fmt.Errorf("connect MSP input pipe: %w", err)
	}
	return input, writer, nil
}
