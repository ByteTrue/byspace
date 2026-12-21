//go:build windows

package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	openCodeTreeHelperModeEnv = "BYSPACE_OPENCODE_TREE_HELPER_MODE"
	openCodeTreeHelperLockEnv = "BYSPACE_OPENCODE_TREE_HELPER_LOCK"
	openCodeTreeHelperPIDEnv  = "BYSPACE_OPENCODE_TREE_HELPER_PID"
)

// TestOpenCodePoolShutdownCleansDescendantFileLock exercises the provider seam where a pooled
// OpenCode root has already exited while a helper it spawned still owns state below opencode-home.
func TestOpenCodePoolShutdownCleansDescendantFileLock(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	homeDir := t.TempDir()
	lockPath := filepath.Join(homeDir, openCodeHomeDirName, "descendant.lock")
	pidPath := filepath.Join(homeDir, "descendant.pid")
	helperArgs := []string{"-test.run=^TestOpenCodeTreeHelper$", "--"}

	pool := sharedOpenCodePool(homeDir, exe, helperArgs, map[string]string{
		openCodeTreeHelperModeEnv: "root",
		openCodeTreeHelperLockEnv: lockPath,
		openCodeTreeHelperPIDEnv:  pidPath,
	})
	pool.probeVersion = func(context.Context) (int, error) { return 2, nil }
	pool.probe = func(*OpenCodeServer) bool { return true }

	server, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ShutdownOpenCodePool()
		killOpenCodeTreeHelpersFromPIDFile(t, pidPath)
	})
	childPIDs := []int{waitForOpenCodeTreeHelper(t, pidPath)}

	select {
	case <-server.done:
	case <-time.After(3 * time.Second):
		t.Fatal("OpenCode root helper did not exit")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !server.exitedAlready() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !server.exitedAlready() {
		t.Fatal("OpenCode root exit was not observed by the pool")
	}

	if waitWindowsTestProcess(t, childPIDs[0], 100*time.Millisecond) {
		t.Fatalf("OpenCode descendant %d exited before pool shutdown", childPIDs[0])
	}
	if err := os.Remove(lockPath); err == nil {
		t.Fatal("descendant lock was removable while helper was alive")
	}

	replacement, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire after root exit: %v", err)
	}
	childPIDs = waitForOpenCodeTreeHelpers(t, pidPath, 2)
	if replacement == server {
		t.Fatal("pool returned the exited OpenCode server")
	}
	if !waitWindowsTestProcess(t, childPIDs[0], 3*time.Second) {
		t.Fatalf("descendant %d survived replacement of its exited root", childPIDs[0])
	}

	ShutdownOpenCodePool()
	for _, childPID := range childPIDs {
		if !waitWindowsTestProcess(t, childPID, 3*time.Second) {
			t.Fatalf("OpenCode descendant %d survived pool shutdown", childPID)
		}
	}
	if err := os.RemoveAll(homeDir); err != nil {
		t.Fatalf("opencode-home remained locked after pool shutdown: %v", err)
	}
}

// TestOpenCodeTreeHelper is a subprocess entrypoint for the provider cleanup regression.
func TestOpenCodeTreeHelper(t *testing.T) {
	switch os.Getenv(openCodeTreeHelperModeEnv) {
	case "root":
		lockPath := os.Getenv(openCodeTreeHelperLockEnv)
		pidPath := os.Getenv(openCodeTreeHelperPIDEnv)
		child := exec.Command(os.Args[0], "-test.run=^TestOpenCodeTreeHelper$", "--")
		child.Env = helperEnvironment(
			openCodeTreeHelperModeEnv+"=child",
			openCodeTreeHelperLockEnv+"="+lockPath,
			openCodeTreeHelperPIDEnv+"="+pidPath,
		)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		pidFile, err := os.OpenFile(pidPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			_ = child.Process.Kill()
			t.Fatal(err)
		}
		_, writeErr := pidFile.WriteString(strconv.Itoa(child.Process.Pid) + "\n")
		closeErr := pidFile.Close()
		if writeErr != nil || closeErr != nil {
			_ = child.Process.Kill()
			t.Fatalf("write helper PID: write %v, close %v", writeErr, closeErr)
		}
		// The root exits immediately after creating the child. Shutdown therefore has to use
		// the captured root identity and process ancestry rather than waiting on the root alone.
		return
	case "child":
		lockPath := os.Getenv(openCodeTreeHelperLockEnv)
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
			t.Fatal(err)
		}
		handle, err := windows.CreateFile(
			windows.StringToUTF16Ptr(lockPath),
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.CREATE_ALWAYS,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(handle)
		for {
			time.Sleep(time.Hour)
		}
	}
}

func helperEnvironment(values ...string) []string {
	keys := make(map[string]struct{}, len(values))
	for _, value := range values {
		key, _, _ := strings.Cut(value, "=")
		keys[key] = struct{}{}
	}
	env := make([]string, 0, len(os.Environ())+len(values))
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if _, exists := keys[key]; !exists {
			env = append(env, value)
		}
	}
	return append(env, values...)
}

func waitForOpenCodeTreeHelper(t *testing.T, pidPath string) int {
	t.Helper()
	return waitForOpenCodeTreeHelpers(t, pidPath, 1)[0]
}

func waitForOpenCodeTreeHelpers(t *testing.T, pidPath string, count int) []int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidPath); err == nil {
			lines := strings.Fields(string(raw))
			if len(lines) >= count {
				pids := make([]int, 0, len(lines))
				for _, line := range lines {
					pid, parseErr := strconv.Atoi(line)
					if parseErr != nil || pid <= 0 {
						t.Fatalf("invalid descendant PID %q: %v", line, parseErr)
					}
					pids = append(pids, pid)
				}
				return pids
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected %d descendant PIDs in %s", count, pidPath)
	return nil
}

func waitWindowsTestProcess(t *testing.T, pid int, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return true
		}
		var code uint32
		err = windows.GetExitCodeProcess(handle, &code)
		_ = windows.CloseHandle(handle)
		if err != nil || code != 259 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func killOpenCodeTreeHelpersFromPIDFile(t *testing.T, pidPath string) {
	t.Helper()
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	for _, line := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(line)
		if err != nil || pid <= 0 {
			t.Errorf("invalid descendant PID %q during cleanup: %v", line, err)
			continue
		}
		killWindowsTestProcess(t, pid)
	}
}

func killWindowsTestProcess(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	_ = windows.TerminateProcess(handle, 1)
	_ = windows.CloseHandle(handle)
	if !waitWindowsTestProcess(t, pid, 3*time.Second) {
		t.Errorf("Windows test process %d did not exit after termination", pid)
	}
}
