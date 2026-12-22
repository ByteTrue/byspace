//go:build windows

package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const openCodeTreeMode = "BYSPACE_OPENCODE_TREE_MODE"
const openCodeTreeDir = "BYSPACE_OPENCODE_TREE_DIR"

// The outer job is only a test safety net. It stays open when we kill the pool owner, so
// only the pool's own lifetime mechanism can release the locks before the assertion.
func TestOpenCodePoolForcedOwnerExit(t *testing.T) {
	dir := t.TempDir()
	owner := startOpenCodeTreeScenario(t, dir, "owner")
	waitOpenCodeTreeFile(t, filepath.Join(dir, "acquired"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "root.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "child.lock"))
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = owner.Wait()
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "root.lock"))
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
}

func TestOpenCodePoolOwnerExitDuringStartup(t *testing.T) {
	dir := t.TempDir()
	owner := startOpenCodeTreeScenario(t, dir, "starting-owner")
	waitOpenCodeTreeFile(t, filepath.Join(dir, "starting"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "root.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "child.lock"))
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = owner.Wait()
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "root.lock"))
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
}

func TestOpenCodePoolStartupFailureCleansTree(t *testing.T) {
	for _, mode := range []string{"failure-owner", "cancel-owner"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			owner := startOpenCodeTreeScenario(t, dir, mode)
			waitOpenCodeTreeFile(t, filepath.Join(dir, "failed"))
			waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "root.lock"))
			waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
			assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
			writeOpenCodeTreeFile(t, filepath.Join(dir, "stop-owner"))
			if err := owner.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenCodePoolReplacementAndShutdown(t *testing.T) {
	dir := t.TempDir()
	owner := startOpenCodeTreeScenario(t, dir, "replacement-owner")
	waitOpenCodeTreeFile(t, filepath.Join(dir, "acquired"))
	// Root exit now retires its descendants before a replacement is requested.
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
	writeOpenCodeTreeFile(t, filepath.Join(dir, "replace"))
	waitOpenCodeTreeFile(t, filepath.Join(dir, "replaced"))
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "replacement", "root.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "replacement", "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
	writeOpenCodeTreeFile(t, filepath.Join(dir, "stop-owner"))
	if err := owner.Wait(); err != nil {
		t.Fatal(err)
	}
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "replacement", "root.lock"))
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "replacement", "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
}

func TestOpenCodePoolShutdownWaitsForLocks(t *testing.T) {
	dir := t.TempDir()
	owner := startOpenCodeTreeScenario(t, dir, "shutdown-owner")
	waitOpenCodeTreeFile(t, filepath.Join(dir, "acquired"))
	writeOpenCodeTreeFile(t, filepath.Join(dir, "stop-owner"))
	if err := owner.Wait(); err != nil {
		t.Fatal(err)
	}
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
}

func TestOpenCodePoolAssertionFailureCleanup(t *testing.T) {
	dir := t.TempDir()
	owner := startOpenCodeTreeScenario(t, dir, "assertion-owner")
	waitOpenCodeTreeFile(t, filepath.Join(dir, "acquired"))
	writeOpenCodeTreeFile(t, filepath.Join(dir, "assert"))
	err := owner.Wait()
	output := owner.output.String()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("expected nested test assertion failure, got %v\nhelper output:\n%s", err, output)
	}
	t.Cleanup(func() {
		if t.Failed() && output != "" {
			t.Logf("assertion-owner helper output:\n%s", output)
		}
	})
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "root.lock"))
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "external.lock"))
}

type openCodeTreeScenario struct {
	*exec.Cmd
	output *bytes.Buffer
}

// Each scenario lives inside a job held by the test, not by the pool owner. No process is
// found or killed by name, port, or a PID file, including on t.Fatal.
func startOpenCodeTreeScenario(t *testing.T, dir, mode string) *openCodeTreeScenario {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		// Job termination is asynchronous. Wait for filesystem ownership before TempDir cleanup.
		for _, base := range []string{dir, filepath.Join(dir, "replacement")} {
			for _, name := range []string{"root.lock", "child.lock", "external.lock"} {
				waitOpenCodeTreeUnlocked(t, filepath.Join(base, name))
			}
		}
	})
	exe := verifiedOpenCodeFixtureCommand(t, []string{"-test.run=^TestOpenCodeTreeHelper$", "--"})
	cmd := exec.Command(exe, "-test.run=^TestOpenCodeTreeHelper$", "--")
	cmd.Env = openCodeTreeEnvironment(mode, dir)
	scenario := &openCodeTreeScenario{Cmd: cmd}
	if mode == "assertion-owner" {
		scenario.output = &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = scenario.output, scenario.output
	} else {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The owner waits for go before spawning anything, so assigning this test-only job
	// cannot race its descendants. Hold a verified process handle rather than kill a PID.
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	err = windows.AssignProcessToJobObject(job, handle)
	_ = windows.CloseHandle(handle)
	if err != nil {
		t.Fatal(err)
	}
	writeOpenCodeTreeFile(t, filepath.Join(dir, "go"))
	return scenario
}

func TestOpenCodeTreeHelper(t *testing.T) {
	mode, dir := os.Getenv(openCodeTreeMode), os.Getenv(openCodeTreeDir)
	switch mode {
	case "owner", "starting-owner", "failure-owner", "cancel-owner", "replacement-owner", "assertion-owner", "shutdown-owner":
		runOpenCodeTreeOwner(t, mode, dir)
	case "root", "exiting-root", "replacement-root":
		lock := holdOpenCodeTreeLock(t, filepath.Join(dir, "root.lock"))
		defer windows.CloseHandle(lock)
		childExe := verifiedOpenCodeFixtureCommand(t, []string{"-test.run=^TestOpenCodeTreeHelper$", "--"})
		child := exec.Command(childExe, "-test.run=^TestOpenCodeTreeHelper$", "--")
		child.Env = openCodeTreeEnvironment("child", dir)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		waitOpenCodeTreeFile(t, filepath.Join(dir, "child.lock.ready"))
		if mode == "replacement-root" {
			waitOpenCodeTreeFile(t, filepath.Join(dir, "exit-root"))
			return
		}
		if mode == "exiting-root" {
			return
		}
		waitOpenCodeTreeFile(t, filepath.Join(dir, "stop"))
	case "child", "external":
		lock := holdOpenCodeTreeLock(t, filepath.Join(dir, mode+".lock"))
		defer windows.CloseHandle(lock)
		waitOpenCodeTreeFile(t, filepath.Join(dir, "stop"))
	}
}

func runOpenCodeTreeOwner(t *testing.T, mode, dir string) {
	t.Helper()
	waitOpenCodeTreeFile(t, filepath.Join(dir, "go"))
	exe := verifiedOpenCodeFixtureCommand(t, []string{"-test.run=^TestOpenCodeTreeHelper$", "--"})
	external := exec.Command(exe, "-test.run=^TestOpenCodeTreeHelper$", "--")
	external.Env = openCodeTreeEnvironment("external", dir)
	if err := external.Start(); err != nil {
		t.Fatal(err)
	}
	waitOpenCodeTreeFile(t, filepath.Join(dir, "external.lock.ready"))
	// Deliberately leave this unrelated helper outside the pool. The outer test job owns it.
	pool := NewOpenCodePool(dir, exe, []string{"-test.run=^TestOpenCodeTreeHelper$", "--"})
	t.Cleanup(pool.Shutdown)
	rootMode := "root"
	if mode == "failure-owner" {
		rootMode = "exiting-root"
	} else if mode == "replacement-owner" {
		rootMode = "replacement-root"
	}
	setRoot := func(rootDir, rootMode string) {
		pool.SetEnv(map[string]string{openCodeTreeMode: rootMode, openCodeTreeDir: rootDir})
	}
	setRoot(dir, rootMode)
	// This lock-only wrapper models v1 (no native v2 stdout protocol). The strict
	// v1/v2 startup and owner-death contracts are exercised by the native fixtures.
	pool.probeVersion = func(context.Context) (int, error) { return 1, nil }
	readyDir := dir
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool.probe = func(server *OpenCodeServer) bool {
		if server.URL == "http://external.invalid" {
			return true
		}
		_, rootErr := os.Stat(filepath.Join(readyDir, "root.lock.ready"))
		_, childErr := os.Stat(filepath.Join(readyDir, "child.lock.ready"))
		ready := rootErr == nil && childErr == nil
		if mode == "cancel-owner" {
			if ready {
				cancel()
			}
			return false
		}
		if mode == "starting-owner" {
			if ready {
				writeOpenCodeTreeFile(t, filepath.Join(dir, "starting"))
			}
			return false
		}
		return ready && mode != "failure-owner"
	}
	if adopted := pool.AcquireExisting("http://external.invalid"); adopted == nil {
		t.Fatal("external service was not adopted")
	}
	first, err := pool.Acquire(ctx)
	if mode == "failure-owner" || mode == "cancel-owner" {
		if err == nil {
			t.Fatal("an unready root must fail startup")
		}
		if mode == "cancel-owner" && !errors.Is(err, context.Canceled) {
			t.Fatalf("startup error = %v, want cancellation", err)
		}
		writeOpenCodeTreeFile(t, filepath.Join(dir, "failed"))
		waitOpenCodeTreeFile(t, filepath.Join(dir, "stop-owner"))
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if mode == "replacement-owner" {
		// Establish a ready generation before forcing its unexpected exit.
		writeOpenCodeTreeFile(t, filepath.Join(dir, "exit-root"))
		select {
		case <-first.done:
		case <-time.After(5 * time.Second):
			t.Fatal("root did not exit")
		}
		deadline := time.Now().Add(5 * time.Second)
		for !first.exitedAlready() {
			if time.Now().After(deadline) {
				t.Fatal("root exit was not observed")
			}
			time.Sleep(10 * time.Millisecond)
		}
	} else {
		reused, err := pool.Acquire(context.Background())
		if err != nil || reused != first {
			t.Fatalf("live shared generation was not reused: %v", err)
		}
	}
	writeOpenCodeTreeFile(t, filepath.Join(dir, "acquired"))
	if mode == "assertion-owner" {
		waitOpenCodeTreeFile(t, filepath.Join(dir, "assert"))
		t.Fatal("intentional nested assertion failure")
	}
	if mode == "replacement-owner" {
		waitOpenCodeTreeFile(t, filepath.Join(dir, "replace"))
		readyDir = filepath.Join(dir, "replacement")
		if err := os.MkdirAll(readyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		setRoot(readyDir, "root")
		replacement, err := pool.Acquire(context.Background())
		if err != nil || replacement == first {
			t.Fatalf("exited generation was not replaced: %v", err)
		}
		shared, err := pool.Acquire(context.Background())
		if err != nil || shared != replacement {
			t.Fatalf("replacement was not shared: %v", err)
		}
		writeOpenCodeTreeFile(t, filepath.Join(dir, "replaced"))
	}
	waitOpenCodeTreeFile(t, filepath.Join(dir, "stop-owner"))
	if mode == "shutdown-owner" {
		pool.Shutdown()
		for _, name := range []string{"root.lock", "child.lock"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatalf("Shutdown returned before releasing %s: %v", name, err)
			}
		}
	}
}

func openCodeTreeEnvironment(mode, dir string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if !strings.EqualFold(key, openCodeTreeMode) && !strings.EqualFold(key, openCodeTreeDir) {
			env = append(env, value)
		}
	}
	return append(env, openCodeTreeMode+"="+mode, openCodeTreeDir+"="+dir)
}

func holdOpenCodeTreeLock(t *testing.T, path string) windows.Handle {
	t.Helper()
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeOpenCodeTreeFile(t, path+".ready")
	return handle
}

func writeOpenCodeTreeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitOpenCodeTreeFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("helper did not acknowledge " + path)
}

func assertOpenCodeTreeLocked(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("expected a held lock at %s, got %v", path, err)
	}
}

func waitOpenCodeTreeUnlocked(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatal(fmt.Errorf("remove helper lock: %w", err))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("owned helper lock survived: %s", path)
}
