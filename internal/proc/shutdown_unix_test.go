//go:build !windows

package proc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProcessIdentityRejectsLiveReplacement(t *testing.T) {
	pid := os.Getpid()
	if CaptureProcessIdentity(pid) == "" {
		t.Skip("process start identity is unavailable")
	}
	if processIdentityMatches(pid, "different-start-time") {
		t.Fatal("a live process matched a different original identity")
	}
}

func cleanupOwnedProcessTreeForTest(pid int, identity string) {
	if pid <= 0 || identity == "" {
		return
	}
	if processTreeAlivePlatform(pid, true, identity) {
		signalOwnedProcessTree(pid, true, identity)
	}
}

func TestShutdownProcessTreeKillsDescendantAfterRootExits(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", fmt.Sprintf("cat >/dev/null; trap '' TERM; sleep 300 </dev/null >/dev/null 2>&1 & echo $! > %q; exit 0", pidPath))
	cmd.Stdin = stdinReader
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		_ = stdinReader.Close()
		_ = stdinWriter.Close()
		t.Skipf("cannot spawn shell: %v", err)
	}
	_ = stdinReader.Close()
	identity := CaptureProcessIdentity(cmd.Process.Pid)
	if identity == "" {
		_ = stdinWriter.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("could not capture root process identity")
	}
	t.Cleanup(func() { cleanupOwnedProcessTreeForTest(cmd.Process.Pid, identity) })
	_ = stdinWriter.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	var pid int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidPath); err == nil {
			pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("descendant PID was not written")
	}
	descendantIdentity := CaptureProcessIdentity(pid)
	if descendantIdentity == "" {
		t.Fatal("could not capture descendant process identity")
	}
	done := make(chan struct{})
	close(done)
	ShutdownProcessTree(cmd.Process.Pid, done, identity)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !ProcessStillMatches(pid, descendantIdentity) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("descendant %d survived after root exited", pid)
}

func TestShutdownProcessTreeReapsLiveRootAndDescendant(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	script := fmt.Sprintf("trap '' TERM; sleep 300 </dev/null >/dev/null 2>&1 & echo $! > %q; while :; do sleep 1; done", pidPath)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot spawn shell: %v", err)
	}
	identity := CaptureProcessIdentity(cmd.Process.Pid)
	if identity == "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("could not capture root process identity")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cleanupOwnedProcessTreeForTest(cmd.Process.Pid, identity)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidPath); err == nil {
			childPID, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID <= 0 {
		t.Fatal("descendant PID was not written")
	}
	childIdentity := CaptureProcessIdentity(childPID)
	if childIdentity == "" {
		t.Fatal("could not capture descendant process identity")
	}

	ops := processTreeOps{
		phase:  500 * time.Millisecond,
		alive:  processTreeAlivePlatform,
		signal: signalOwnedProcessTree,
	}
	if err := shutdownProcessTree(ops, cmd.Process.Pid, done, identity); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("root shell was not reaped")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rootGone := !ProcessStillMatches(cmd.Process.Pid, identity)
		childGone := !ProcessStillMatches(childPID, childIdentity)
		if rootGone && childGone {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("controlled process tree survived shutdown: root=%d child=%d", cmd.Process.Pid, childPID)
}
