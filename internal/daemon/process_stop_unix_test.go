//go:build !windows

package daemon

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const stopIgnoringTermEnv = "BYSPACE_DAEMON_STOP_IGNORE_TERM"

// TestDaemonStopIgnoringTermStandIn ignores SIGTERM until it is force-killed.
func TestDaemonStopIgnoringTermStandIn(t *testing.T) {
	if os.Getenv(stopIgnoringTermEnv) != "1" {
		t.Skip("runs only as the stop stand-in child")
	}
	signal.Ignore(syscall.SIGTERM)
	if err := os.WriteFile(os.Getenv(standInReadyEnv), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

func startIgnoringTermChild(t *testing.T) (*exec.Cmd, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(exe, "-test.run=^TestDaemonStopIgnoringTermStandIn$")
	cmd.Env = append(os.Environ(), stopIgnoringTermEnv+"=1", standInReadyEnv+"="+ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal("ignoring-term child did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cmd, filepath.Base(exe)
}

// A force-killed child that its parent has not reaped yet still holds a process table entry. Stop
// must keep the lock rather than reporting the daemon stopped before it actually exited.
func TestStopRunningKeepsLockWhenForcedProcessHasNotExited(t *testing.T) {
	cmd, exeName := startIgnoringTermChild(t)
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: exeName}); err != nil {
		t.Fatal(err)
	}
	pid, stopped, err := StopRunningWithTimeout(home, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not exit after forced stop") {
		t.Fatalf("want a timeout after forced stop, got %v", err)
	}
	if stopped {
		t.Fatalf("stop reported stopped=%v pid=%d with error %v", stopped, pid, err)
	}
	if _, ok := ReadPIDLock(home); !ok {
		t.Fatal("the lock was removed before the process actually exited")
	}
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("test expected an unreaped exited child to remain in the process table")
	}
}

// Once the forced child is reaped, stop observes it gone and only then removes the lock.
func TestStopRunningRemovesLockAfterForcedProcessExits(t *testing.T) {
	cmd, exeName := startIgnoringTermChild(t)
	reaped := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		select {
		case <-reaped:
		default:
			_ = cmd.Process.Kill()
			<-reaped
		}
	})
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: exeName}); err != nil {
		t.Fatal(err)
	}
	pid, stopped, err := StopRunningWithTimeout(home, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || pid != cmd.Process.Pid {
		t.Fatalf("stop = (%d, %v), want process %d stopped", pid, stopped, cmd.Process.Pid)
	}
	<-reaped
	if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
		t.Fatalf("expected forced termination, got %v", cmd.ProcessState)
	}
	if _, ok := ReadPIDLock(home); ok {
		t.Fatal("lock was not removed after the process exited")
	}
}
