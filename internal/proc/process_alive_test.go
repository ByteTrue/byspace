package proc

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

const processAliveSleepEnv = "BYSPACE_PROC_ALIVE_SLEEP"

// TestProcessAliveSleepStandIn is not a test: run as a child with the env marker set, it stays
// alive until the parent ends it.
func TestProcessAliveSleepStandIn(t *testing.T) {
	if os.Getenv(processAliveSleepEnv) != "1" {
		t.Skip("runs only as the sleep stand-in child")
	}
	time.Sleep(time.Minute)
}

func startProcessAliveStandIn(t *testing.T, run string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+run+"$")
	cmd.Env = append(os.Environ(), processAliveSleepEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func waitForProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ProcessAlive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process %d is still reported alive", pid)
}

func TestProcessStillMatchesCapturedIdentity(t *testing.T) {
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
	pid := cmd.Process.Pid
	identity := CaptureProcessIdentity(pid)
	if identity == "" {
		t.Fatal("could not capture child process identity")
	}
	if !ProcessStillMatches(pid, identity) {
		t.Fatal("live child did not match its captured identity")
	}
	if ProcessStillMatches(pid, identity+"-replacement") {
		t.Fatal("child matched a different identity")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-exited
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ProcessStillMatches(pid, identity) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("exited child %d still matched its identity", pid)
}

func TestProcessAliveTracksRealChildProcess(t *testing.T) {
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

	pid := cmd.Process.Pid
	if !ProcessAlive(pid) {
		t.Fatalf("running child %d was reported dead", pid)
	}
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("current process was reported dead")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Fatal("non-positive pid was reported alive")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-exited
	waitForProcessGone(t, pid)
}
