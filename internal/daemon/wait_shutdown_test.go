package daemon

import (
	"net"
	"testing"
	"time"
)

func waitForShutdownDone(home, addr string, timeout time.Duration) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		WaitForShutdown(home, addr, timeout)
		close(done)
	}()
	return done
}

func TestWaitForShutdownWaitsForListenerToStopAccepting(t *testing.T) {
	home := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	done := waitForShutdownDone(home, addr, 3*time.Second)
	select {
	case <-done:
		_ = ln.Close()
		t.Fatal("WaitForShutdown returned while the listener still accepted connections")
	case <-time.After(250 * time.Millisecond):
	}
	_ = ln.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitForShutdown did not return after the listener closed")
	}
}

func TestWaitForShutdownWaitsForLockOwnerAndListener(t *testing.T) {
	_, cmd := startDaemonStandIn(t, standInFileName("byspace"))
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: standInFileName("byspace")}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	done := waitForShutdownDone(home, addr, 3*time.Second)
	select {
	case <-done:
		_ = ln.Close()
		t.Fatal("WaitForShutdown returned while the lock and listener were live")
	case <-time.After(250 * time.Millisecond):
	}
	_ = ln.Close()
	select {
	case <-done:
		t.Fatal("WaitForShutdown returned while the live lock owner remained")
	case <-time.After(250 * time.Millisecond):
	}
	owner, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock disappeared before release")
	}
	RemovePID(home, owner)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitForShutdown did not return after lock and listener were gone")
	}
}

func TestWaitForShutdownReturnsImmediatelyWhenStaleAndClosed(t *testing.T) {
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: 999_999_999}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	done := waitForShutdownDone(home, addr, 3*time.Second)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitForShutdown waited on a stale lock and closed listener")
	}
}
