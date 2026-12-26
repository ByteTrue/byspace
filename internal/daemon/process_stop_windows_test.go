//go:build windows

package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

// A real Windows process is terminated in the force phase when the graceful request leaves it
// running, and the lock is released only after the process has exited.
func TestStopRunningForceStopsProcessAfterGracefulSignalIgnored(t *testing.T) {
	name := standInFileName("byspace")
	_, cmd := startDaemonStandIn(t, name)
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}
	var signaledTerminate, signaledKill bool
	pid, stopped, err := stopRunningWithTimeout(home, 100*time.Millisecond, stopSignals{
		terminate: func(int) error { signaledTerminate = true; return nil },
		kill:      func(pid int) error { signaledKill = true; return proc.Kill(pid) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || pid != cmd.Process.Pid {
		t.Fatalf("stop = (%d, %v), want process %d stopped", pid, stopped, cmd.Process.Pid)
	}
	if !signaledTerminate || !signaledKill {
		t.Fatalf("signals terminate=%v kill=%v, want graceful then forced", signaledTerminate, signaledKill)
	}
	if ProcessAlive(cmd.Process.Pid) {
		t.Fatalf("process %d is still running", cmd.Process.Pid)
	}
	if _, ok := ReadPIDLock(home); ok {
		t.Fatal("lock still present after the process exited")
	}
}

// Stop must not report success or remove the lock while the recorded process is still alive.
func TestStopRunningKeepsLockWhenProcessDoesNotExit(t *testing.T) {
	name := standInFileName("byspace")
	_, cmd := startDaemonStandIn(t, name)
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	noSignal := func(kind string) func(int) error {
		return func(int) error {
			calls = append(calls, kind)
			return nil
		}
	}
	pid, stopped, err := stopRunningWithTimeout(home, 100*time.Millisecond, stopSignals{
		terminate: noSignal("terminate"),
		kill:      noSignal("kill"),
	})
	if err == nil || !strings.Contains(err.Error(), "did not exit after forced stop") {
		t.Fatalf("stop error = %v, want still-running timeout", err)
	}
	if stopped || pid != cmd.Process.Pid {
		t.Fatalf("stop = (%d, %v), want process %d not stopped", pid, stopped, cmd.Process.Pid)
	}
	if len(calls) != 2 || calls[0] != "terminate" || calls[1] != "kill" {
		t.Fatalf("signals = %v, want terminate then kill", calls)
	}
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("the stand-in process is no longer alive")
	}
	if _, ok := ReadPIDLock(home); !ok {
		t.Fatal("the lock was removed while the process was still running")
	}
}
