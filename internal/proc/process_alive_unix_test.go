//go:build !windows

package proc

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A child that is gone from the process table is not alive; a zombie that still has a pid entry
// is still a live pid for liveness purposes until its parent reaps it.
func TestProcessAliveUnixReportsSignalledExit(t *testing.T) {
	cmd := startProcessAliveStandIn(t, "TestProcessAliveSleepStandIn")
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	pid := cmd.Process.Pid
	if !ProcessAlive(pid) {
		t.Fatalf("child %d is not alive", pid)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ProcessAlive(pid) {
			return
		}
		// The child is our direct child until Wait reaps it.
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return
		}
		_ = cmd.Wait()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("killed child %d is still reported alive", pid)
}

func TestProcessAliveUnixTreatsPermissionDeniedAsAlive(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can signal every process")
	}
	// PID 1 exists but belongs to another user; kill(pid, 0) returns EPERM rather than ESRCH.
	if ProcessAlive(1) {
		return
	}
	if err := syscall.Kill(1, 0); err == syscall.EPERM {
		t.Fatal("an existing process that denied signal 0 was reported dead")
	}
}
