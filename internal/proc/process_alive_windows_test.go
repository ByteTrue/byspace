//go:build windows

package proc

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

const processAliveExit259Env = "BYSPACE_PROC_ALIVE_EXIT_259"

func TestProcessAliveExitCode259StandIn(t *testing.T) {
	if os.Getenv(processAliveExit259Env) != "1" {
		t.Skip("runs only as the exit-259 stand-in child")
	}
	os.Exit(259)
}

// STILL_ACTIVE is also a valid exit code. A process that exited with 259 must be reported dead;
// reading GetExitCodeProcess and comparing to STILL_ACTIVE misreads it forever, while waiting on
// a SYNCHRONIZE handle signals as soon as the process exits.
func TestProcessAliveWindowsUsesWaitForSingleObjectNotExitCode(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessAliveExitCode259StandIn$")
	cmd.Env = append(os.Environ(), processAliveExit259Env+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	// Hold our own process handle before the child exits so its process object (and pid) stays
	// valid while we inspect it after exit.
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(handle)
	})
	if err := cmd.Wait(); err == nil {
		t.Fatal("exit-259 stand-in exited successfully")
	}
	event, err := windows.WaitForSingleObject(handle, 5000)
	if err != nil || event != 0 {
		t.Fatalf("waiting for exited child: event=%d err=%v", event, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		t.Fatal(err)
	}
	if code != 259 {
		t.Fatalf("child exit code = %d, want 259", code)
	}
	// The pid still opens while our handle keeps the process object alive; an implementation
	// that compares GetExitCodeProcess to STILL_ACTIVE returns true here.
	probe, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatalf("process %d could not be opened by pid after exit: %v", pid, err)
	}
	var probeCode uint32
	if err := windows.GetExitCodeProcess(probe, &probeCode); err != nil {
		_ = windows.CloseHandle(probe)
		t.Fatal(err)
	}
	_ = windows.CloseHandle(probe)
	if probeCode != 259 {
		t.Fatalf("probe exit code = %d, want 259", probeCode)
	}
	if ProcessAlive(pid) {
		t.Fatalf("exited process %d with exit code 259 was reported alive", pid)
	}
}

func TestProcessAliveWindowsAccessDeniedIsNotProofOfExit(t *testing.T) {
	denied := func(uint32, bool, uint32) (windows.Handle, error) {
		return 0, windows.ERROR_ACCESS_DENIED
	}
	if !processAliveWindows(os.Getpid(), denied, windows.WaitForSingleObject) {
		t.Fatal("could not open a process handle, but reported the process exited")
	}
}

func TestProcessAliveWindowsReportsRunningProcess(t *testing.T) {
	cmd := startProcessAliveStandIn(t, "TestProcessAliveSleepStandIn")
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatalf("running child %d was reported dead", cmd.Process.Pid)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-exited
	waitForProcessGone(t, cmd.Process.Pid)
}
