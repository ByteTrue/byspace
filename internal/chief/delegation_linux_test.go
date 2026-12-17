package chief

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestChiefDelegationWriteFailure(t *testing.T) {
	// Limit writes in a child process so other tests keep their normal file limits.
	if os.Getenv("CHIEF_TEST_SHORT_WRITE") == "1" {
		signal.Ignore(syscall.SIGXFSZ)
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 16, Max: 16}); err != nil {
			t.Fatal(err)
		}
		// Rewriting AGENTS.md may hit the limit too.
		_, _ = EnsureWorkspace(".")
		return
	}
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const ref = "references/delegation.md"
	complete := readWorkspaceFile(t, ws, ref)
	path := filepath.Join(ws, ref)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestChiefDelegationWriteFailure$")
	cmd.Dir = ws
	cmd.Env = append(os.Environ(), "CHIEF_TEST_SHORT_WRITE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("short write: %v: %s", err, out)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Error("published a partial delegation reference")
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if readWorkspaceFile(t, ws, ref) != complete || !strings.Contains(readContextRegion(t, ws), ref) {
		t.Error("reopening did not recover delegation")
	}
}
