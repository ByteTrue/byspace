//go:build windows

package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestShutdownOwnedRootWithoutTaskkill(t *testing.T) {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/q")
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		<-done
	})
	pid := cmd.Process.Pid
	identity := CaptureProcessIdentity(pid)
	if identity == "" {
		t.Fatal("no root identity")
	}
	// Simulate taskkill failing to start. The owned root must still be stopped,
	// but the same PID with an unrelated creation time must never be signalled.
	t.Setenv("PATH", t.TempDir())
	terminateOwnedRoot(uint32(pid), 1)
	if !ProcessAlive(pid) {
		t.Fatal("terminated a foreign root")
	}
	if err := ShutdownProcessTree(pid, done, identity); err != nil {
		t.Fatal(err)
	}
	if ProcessAlive(pid) {
		t.Fatal("owned root survived force shutdown")
	}
}

func TestProcessIdentityRejectsLiveReplacement(t *testing.T) {
	pid := os.Getpid()
	if CaptureProcessIdentity(pid) == "" {
		t.Skip("process start identity is unavailable")
	}
	if processIdentityMatches(pid, "different-start-time") {
		t.Fatal("a live process matched a different original identity")
	}
}

func TestDescendantsRetriesTransientSnapshotFailure(t *testing.T) {
	oldCreate := createProcessSnapshot
	t.Cleanup(func() { createProcessSnapshot = oldCreate })
	calls := 0
	createProcessSnapshot = func(flags, pid uint32) (windows.Handle, error) {
		calls++
		if calls < 3 {
			return 0, windows.ERROR_BAD_LENGTH
		}
		return oldCreate(flags, pid)
	}
	if _, err := descendants(uint32(os.Getpid()), 0); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("snapshot calls = %d, want 3", calls)
	}
}

func TestDescendantsReturnsTerminalSnapshotFailure(t *testing.T) {
	oldCreate := createProcessSnapshot
	t.Cleanup(func() { createProcessSnapshot = oldCreate })
	calls := 0
	createProcessSnapshot = func(uint32, uint32) (windows.Handle, error) {
		calls++
		return 0, windows.ERROR_BAD_LENGTH
	}
	if _, err := descendants(uint32(os.Getpid()), 0); err == nil {
		t.Fatal("terminal snapshot failure was discarded")
	}
	if calls != 3 {
		t.Fatalf("snapshot calls = %d, want 3", calls)
	}
}

func TestDescendantsReturnsEnumerationFailure(t *testing.T) {
	oldCreate := createProcessSnapshot
	t.Cleanup(func() { createProcessSnapshot = oldCreate })
	createProcessSnapshot = func(uint32, uint32) (windows.Handle, error) { return 0, nil }
	if _, err := descendants(uint32(os.Getpid()), 0); err == nil {
		t.Fatal("process enumeration failure was discarded")
	}
}

func TestKillDescendantsSkipsFailedSnapshot(t *testing.T) {
	oldList, oldTerminate := listDescendants, terminateProcesses
	t.Cleanup(func() { listDescendants, terminateProcesses = oldList, oldTerminate })
	listDescendants = func(uint32, int64) ([]uint32, error) { return nil, errors.New("snapshot failed") }
	terminated := false
	terminateProcesses = func([]uint32) { terminated = true }
	killDescendants(os.Getpid())
	if terminated {
		t.Fatal("processes were terminated from a failed snapshot")
	}
}

func TestForceKillDescendantsRetriesFailedSnapshot(t *testing.T) {
	oldList, oldTerminate := listDescendants, terminateProcesses
	t.Cleanup(func() { listDescendants, terminateProcesses = oldList, oldTerminate })
	pid := os.Getpid()
	calls := 0
	listDescendants = func(uint32, int64) ([]uint32, error) {
		calls++
		if calls < 3 {
			return nil, errors.New("snapshot failed")
		}
		if calls == 3 {
			return []uint32{uint32(pid)}, nil
		}
		return nil, nil
	}
	var terminated []uint32
	terminateProcesses = func(pids []uint32) { terminated = append(terminated, pids...) }
	forceKillDescendants(pid, 0, time.Second)
	if len(terminated) != 1 || terminated[0] != uint32(pid) {
		t.Fatalf("terminated processes = %v, want %d", terminated, pid)
	}
	if calls != 4 {
		t.Fatalf("snapshot calls = %d, want 4", calls)
	}
}

func TestProcessTreeAliveDoesNotTrustFailedDescendantSnapshot(t *testing.T) {
	oldList := listDescendants
	t.Cleanup(func() { listDescendants = oldList })
	listDescendants = func(uint32, int64) ([]uint32, error) { return nil, errors.New("snapshot failed") }
	pid := os.Getpid()
	if !processTreeAlivePlatform(pid, true, CaptureProcessIdentity(pid)) {
		t.Fatal("failed descendant snapshot was treated as an exited tree")
	}
}

func parentProcessIDForTest(pid uint32) (uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if entry.ProcessID == pid {
			return entry.ParentProcessID, nil
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return 0, os.ErrNotExist
	}
	return 0, err
}

// spawnRootWithSurvivingDescendant starts a root that exits as soon as it has spawned a
// long-lived PowerShell descendant, and returns the root PID, the identity captured for it and
// the descendant PID. The descendant is killed when the test ends.
func spawnRootWithSurvivingDescendant(t *testing.T) (rootPID int, identity string, descendantPID int) {
	t.Helper()
	pidPath := filepath.Join(t.TempDir(), "child.pid")
	quoted := "'" + strings.ReplaceAll(pidPath, "'", "''") + "'"
	script := fmt.Sprintf("$p = Start-Process powershell -WindowStyle Hidden -PassThru -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 300'; Set-Content -LiteralPath %s -Value $p.Id; exit 0", quoted)
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot spawn PowerShell: %v", err)
	}
	rootPID = cmd.Process.Pid
	identity = CaptureProcessIdentity(rootPID)
	if identity == "" {
		t.Fatal("could not capture root process identity")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidPath); err == nil {
			descendantPID, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if descendantPID <= 0 {
		t.Fatal("descendant PID was not written")
	}
	t.Cleanup(func() {
		if ProcessAlive(descendantPID) {
			killAll([]uint32{uint32(descendantPID)})
		}
	})
	return rootPID, identity, descendantPID
}

// shutdownExitedRoot runs the shutdown the way a caller does once the root has completed.
func shutdownExitedRoot(rootPID int, identity string) {
	done := make(chan struct{})
	close(done)
	ShutdownProcessTree(rootPID, done, identity)
}

// waitForProcessExit reports whether pid is gone within timeout.
func waitForProcessExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !ProcessAlive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestRootStillOursRejectsAbsentAndForeignHolders(t *testing.T) {
	oldQuery := queryProcessIdentity
	t.Cleanup(func() { queryProcessIdentity = oldQuery })

	queryProcessIdentity = func(int) (string, bool, error) { return "", false, nil }
	if ours, err := rootStillOurs(123, "original"); ours || err != nil {
		t.Fatalf("absent root: ours=%v err=%v", ours, err)
	}
	queryProcessIdentity = func(int) (string, bool, error) { return "replacement", true, nil }
	if ours, err := rootStillOurs(123, "original"); ours || err != nil {
		t.Fatalf("foreign root: ours=%v err=%v", ours, err)
	}
	queryProcessIdentity = func(int) (string, bool, error) { return "", true, errors.New("query failed") }
	if ours, err := rootStillOurs(123, "original"); ours || err == nil {
		t.Fatalf("unreadable root: ours=%v err=%v", ours, err)
	}
	queryProcessIdentity = func(int) (string, bool, error) { return "original", true, nil }
	if ours, err := rootStillOurs(123, "original"); !ours || err != nil {
		t.Fatal("our own root was not recognised")
	}
	if ours, err := rootStillOurs(123, ""); ours || err != nil {
		t.Fatal("a missing identity was trusted")
	}
}

func TestShutdownProcessTreeKillsDescendantAfterRootExits(t *testing.T) {
	rootPID, identity, descendantPID := spawnRootWithSurvivingDescendant(t)
	shutdownExitedRoot(rootPID, identity)
	if waitForProcessExit(descendantPID, 3*time.Second) {
		return
	}
	remaining, descendantsErr := descendants(uint32(rootPID), 0)
	parent, parentErr := parentProcessIDForTest(uint32(descendantPID))
	currentIdentity, rootExists, identityErr := queryProcessIdentityPlatform(rootPID)
	t.Fatalf(
		"descendant %d survived after root %d exited; parent=%d (err=%v), descendants=%v (err=%v), root identity=%q (want %q, exists=%v, err=%v)",
		descendantPID, rootPID, parent, parentErr, remaining, descendantsErr, currentIdentity, identity, rootExists, identityErr,
	)
}

// The root PID can be recycled by an unrelated process while the shutdown is still deciding
// what to kill. The tree then has to stay anchored on the original root's start time: a
// descendant created while our root was alive is still ours, and the new holder of the PID must
// never be signalled.
func TestShutdownProcessTreeKillsDescendantAfterRootPidIsRecycled(t *testing.T) {
	rootPID, identity, descendantPID := spawnRootWithSurvivingDescendant(t)
	rootStart, ok := rootStartFromIdentity(identity)
	if !ok {
		t.Fatalf("identity %q is not a start time", identity)
	}
	oldStart, oldQuery, oldTerminate := processStartTime, queryProcessIdentity, terminateProcesses
	t.Cleanup(func() {
		processStartTime, queryProcessIdentity, terminateProcesses = oldStart, oldQuery, oldTerminate
	})
	// A later process now owns the root PID: it answers with its own start time, and it is newer
	// than every process our root created.
	processStartTime = func(candidate uint32) (int64, bool) {
		if candidate == uint32(rootPID) {
			return rootStart + int64(time.Hour), true
		}
		return oldStart(candidate)
	}
	queryProcessIdentity = func(candidate int) (string, bool, error) {
		if candidate == rootPID {
			return strconv.FormatInt(rootStart+int64(time.Hour), 10), true, nil
		}
		return oldQuery(candidate)
	}
	var terminated []uint32
	terminateProcesses = func(pids []uint32) {
		terminated = append(terminated, pids...)
		oldTerminate(pids)
	}

	shutdownExitedRoot(rootPID, identity)

	if ours, err := rootStillOurs(rootPID, identity); ours || err != nil {
		t.Fatal("a recycled root PID was treated as ours")
	}
	killedDescendant := false
	for _, pid := range terminated {
		if int(pid) == rootPID {
			t.Fatalf("the new holder of root PID %d was terminated", rootPID)
		}
		if int(pid) == descendantPID {
			killedDescendant = true
		}
	}
	if !killedDescendant {
		t.Fatalf("descendant %d was not force-killed after the root PID was recycled; terminated=%v", descendantPID, terminated)
	}
	if !waitForProcessExit(descendantPID, 3*time.Second) {
		t.Fatalf("descendant %d survived a shutdown whose root PID was recycled", descendantPID)
	}
}

func TestQueryProcessIdentityRetriesTransientTeardownAccessDenied(t *testing.T) {
	oldOpen := openProcessForIdentity
	t.Cleanup(func() { openProcessForIdentity = oldOpen })

	calls := 0
	openProcessForIdentity = func(uint32, bool, uint32) (windows.Handle, error) {
		calls++
		if calls < 3 {
			return 0, windows.ERROR_ACCESS_DENIED
		}
		return 0, windows.ERROR_INVALID_PARAMETER
	}
	identity, exists, err := queryProcessIdentityPlatform(12345)
	if err != nil || exists || identity != "" {
		t.Fatalf("transient teardown got (%q, %v, %v), want (\"\", false, nil)", identity, exists, err)
	}
	if calls != 3 {
		t.Fatalf("open calls = %d, want 3", calls)
	}

	calls = 0
	openProcessForIdentity = func(uint32, bool, uint32) (windows.Handle, error) {
		calls++
		return 0, windows.ERROR_ACCESS_DENIED
	}
	identity, exists, err = queryProcessIdentityPlatform(12345)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !exists || identity != "" {
		t.Fatalf("persistent access denied got (%q, %v, %v), want (\"\", true, ERROR_ACCESS_DENIED)", identity, exists, err)
	}
	if calls != 8 {
		t.Fatalf("open calls = %d, want 8", calls)
	}
}
