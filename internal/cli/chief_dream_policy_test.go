package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// The CLI acts on the Chief workspace the daemon is configured with, not on a path it guesses
// from the home directory.
func TestChiefDreamLogUsesTheConfiguredChiefWorkspace(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "configured-chief")
	if _, err := chief.EnsureWorkspace(workspace); err != nil {
		t.Fatalf("EnsureWorkspace: %v", err)
	}
	store.New(home).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"workspace": workspace},
	})
	sha := commitDreamMemory(t, workspace, "dream: manual run", "- configured workspace note")

	code, stdout, stderr := runChiefCLI(t, "dream", "log", "--home", home)
	if code != 0 {
		t.Fatalf("dream log failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, sha) || !strings.Contains(stdout, "dream: manual run") {
		t.Fatalf("dream log did not read the configured workspace: %s", stdout)
	}
	if _, err := os.Stat(filepath.Join(home, store.HomeWorkspaceDirName)); !os.IsNotExist(err) {
		t.Fatalf("dream log created the default workspace: %v", err)
	}
}

// Reading the Dream history or the Dream prompt never creates a workspace or its first commit.
func TestChiefDreamReadOnlyCommandsDoNotCreateAWorkspace(t *testing.T) {
	home := t.TempDir()

	code, stdout, stderr := runChiefCLI(t, "dream", "log", "--home", home)
	if code != 0 {
		t.Fatalf("dream log failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "No Dream commits yet.") {
		t.Fatalf("dream log on a missing workspace = %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "dream", "prompt", "--home", home)
	if code != 0 {
		t.Fatalf("dream prompt failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "bundled default") {
		t.Fatalf("dream prompt on a missing workspace = %s", stdout)
	}

	if _, err := os.Stat(filepath.Join(home, store.HomeWorkspaceDirName)); !os.IsNotExist(err) {
		t.Fatalf("a read-only Dream command created a workspace: %v", err)
	}
}

// A restore is refused while a Dream run holds the memory lock, and nothing is touched.
func TestChiefDreamRestoreRefusesWhileTheDreamLockIsHeld(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	sha := commitDreamMemory(t, workspace, "dream: manual run", "- note to keep for now")
	memory := readWorkspaceFile(t, workspace, "memory/MEMORY.md")

	release, err := chief.AcquireDreamLock(workspace)
	if err != nil {
		t.Fatalf("AcquireDreamLock: %v", err)
	}
	defer release()

	code, stdout, stderr := runChiefCLI(t, "dream", "restore", sha, "--home", home, "--addr", unusedDaemonAddr(t))
	if code != 0 {
		t.Fatalf("a refused restore failed: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "a Dream run is in progress") {
		t.Fatalf("refusal = %s", stdout)
	}
	if now := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); now != memory {
		t.Fatalf("a refused restore changed memory: %q", now)
	}
}

// The CLI prints the text the shared Dream policy builds, so both surfaces read the same.
func TestChiefDreamLogShowsTheSharedPolicyText(t *testing.T) {
	home, workspace := newDreamCommandHome(t)
	sha := commitDreamMemory(t, workspace, "dream: manual run", "- shared text note")
	detail, err := chief.ShowMemoryCommit(workspace, sha)
	if err != nil {
		t.Fatalf("ShowMemoryCommit: %v", err)
	}

	code, stdout, stderr := runChiefCLI(t, "dream", "log", sha, "--home", home)
	if code != 0 {
		t.Fatalf("dream log failed: code=%d stderr=%s", code, stderr)
	}
	if stdout != chief.DreamCommitText(detail) {
		t.Fatalf("dream log text = %q, want %q", stdout, chief.DreamCommitText(detail))
	}
}
