//go:build windows

package server

import (
	"context"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestOwnerIPCWindowsEndpointIsPerRunNamedPipe(t *testing.T) {
	first, err := resolveOwnerEndpoint(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first.endpoint, `\\.\pipe\byspace-owner-`) {
		t.Fatalf("owner endpoint = %q, want a named pipe under \\\\.\\pipe\\byspace-owner-", first.endpoint)
	}
	second, err := resolveOwnerEndpoint(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if second.endpoint == first.endpoint {
		t.Fatalf("two owner endpoints share the same pipe name %q", first.endpoint)
	}
}

func TestOwnerIPCWindowsPipeHasOwnerOnlyDACL(t *testing.T) {
	home := t.TempDir()
	spec, err := resolveOwnerEndpoint(home)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := StartOwnerListener(home)
	if err != nil {
		t.Fatalf("StartOwnerListener: %v", err)
	}
	defer func() { _ = ln.Close() }()
	if ln.Endpoint() != spec.endpoint {
		t.Fatalf("endpoint = %q, want %q", ln.Endpoint(), spec.endpoint)
	}

	accepted := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}
		_ = conn.Close()
		accepted <- nil
	}()

	name, err := windows.UTF16PtrFromString(spec.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	// The owner must be able to open the pipe for reading and writing. A freshly created
	// listener can report the pipe busy until its accept loop publishes a connectable instance.
	var handle windows.Handle
	deadline := time.Now().Add(2 * time.Second)
	for {
		handle, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			break
		}
		if err != windows.ERROR_PIPE_BUSY || time.Now().After(deadline) {
			t.Fatalf("owner could not open named pipe: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	_ = windows.CloseHandle(handle)
	if err != nil {
		t.Fatalf("read named pipe security info: %v", err)
	}
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatalf("accept owner connection: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not accept the owner connection")
	}

	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	if owner == nil || !owner.Equals(currentUser.User.Sid) {
		t.Fatalf("pipe owner = %v, want current user %s", owner, currentUser.User.Sid)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatalf("pipe DACL: %v (%s)", err, sd.String())
	}
	if dacl == nil || dacl.AceCount != 1 {
		count := uint16(0)
		if dacl != nil {
			count = dacl.AceCount
		}
		t.Fatalf("pipe DACL has %d ACEs, want only the owner ACE: %s", count, sd.String())
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("read pipe ACE: %v", err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		t.Fatalf("pipe ACE type = %d, want access-allowed", ace.Header.AceType)
	}
	aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !aceSID.Equals(currentUser.User.Sid) {
		t.Fatalf("pipe ACE grants SID %s, want only the current user %s", aceSID, currentUser.User.Sid)
	}
	if ace.Mask&windows.FILE_GENERIC_READ == 0 || ace.Mask&windows.FILE_GENERIC_WRITE == 0 {
		t.Fatalf("pipe ACE mask = %#x, want owner read and write access", ace.Mask)
	}

	if err := ln.Close(); err != nil {
		t.Fatalf("close owner listener: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if conn, err := DialOwnerEndpoint(ctx, spec.endpoint); err == nil {
		_ = conn.Close()
		t.Fatal("named pipe still accepts connections after the owner listener closed")
	}
}
