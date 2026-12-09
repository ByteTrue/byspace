package chief

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// commitDreamMemory commits the memory as it stands under a Dream subject and returns its sha.
func commitDreamMemory(t *testing.T, workspace string) string {
	t.Helper()
	sha, changed, err := CommitMemory(workspace, dreamCommitManual)
	if err != nil || !changed {
		t.Fatalf("CommitMemory changed=%v err=%v", changed, err)
	}
	return sha
}

// Undoing a Dream commit undoes that commit and nothing else: what the Dream commits before and
// after it wrote stays, a memory file it still had that a later commit deleted comes back, and the
// revert commit touches only what the undone commit touched.
func TestRevertDreamCommitUndoesOnlyThatCommit(t *testing.T) {
	workspace := newMemoryRepo(t)
	soulBefore := readWorkspaceFile(t, workspace, "SOUL.md")

	// A teaches one fact.
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "alpha\n")
	shaA := commitDreamMemory(t, workspace)

	// B teaches a second fact, rewrites SOUL and adds a wiki page.
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "alpha\nbeta\n")
	writeWorkspaceFile(t, workspace, "SOUL.md", "soul after B\n")
	writeWorkspaceFile(t, workspace, "memory/wiki/b.md", "b page\n")
	shaB := commitDreamMemory(t, workspace)

	// C teaches a third fact, drops the wiki page B added, deletes SOUL and adds its own page.
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "gamma\nalpha\nbeta\n")
	if err := os.Remove(filepath.Join(workspace, "SOUL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workspace, "memory", "wiki", "b.md")); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, workspace, "memory/wiki/c.md", "c page\n")
	shaC := commitDreamMemory(t, workspace)

	revertSHA, err := RevertDreamCommit(workspace, shaB)
	if err != nil || revertSHA == "" {
		t.Fatalf("RevertDreamCommit sha=%q err=%v", revertSHA, err)
	}
	if got := runWorkspaceGit(t, workspace, "log", "-1", "--format=%s", "HEAD"); got != "revert: undo "+shaB {
		t.Fatalf("revert commit subject = %q, want revert: undo %s", got, shaB)
	}

	// A's and C's memory stay; B's line is gone.
	if got := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); got != "gamma\nalpha\n" {
		t.Fatalf("memory after the undo = %q, want A and C without B", got)
	}
	// SOUL was deleted after B changed it: undoing B brings back what was there before B.
	if got := readWorkspaceFile(t, workspace, "SOUL.md"); got != soulBefore {
		t.Fatalf("SOUL after the undo = %q, want the state before %s", got, shaB)
	}
	// C's page stays, and the page B added stays gone because C already deleted it.
	if got := readWorkspaceFile(t, workspace, "memory/wiki/c.md"); got != "c page\n" {
		t.Fatalf("C's wiki page = %q", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "memory", "wiki", "b.md")); !os.IsNotExist(err) {
		t.Fatalf("the wiki page B added is still there: %v", err)
	}

	touched := strings.Fields(runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"))
	sort.Strings(touched)
	if strings.Join(touched, " ") != "SOUL.md memory/MEMORY.md" {
		t.Fatalf("the revert touched %v, want only what %s changed", touched, shaB)
	}

	// The commits before and after the undone one are still in the history.
	commits, err := ListDreamCommits(workspace, 0)
	if err != nil || len(commits) != 4 {
		t.Fatalf("history = %#v err=%v, want A, B, C and the revert", commits, err)
	}
	if commits[0].SHA != revertSHA || commits[1].SHA != shaC || commits[2].SHA != shaB || commits[3].SHA != shaA {
		t.Fatalf("history order = %#v", commits)
	}
}

// Undoing a Dream commit never moves the Dream cursor back: the next run must not read journal
// records that were already consolidated again, and the revert commit does not touch the cursor.
func TestRevertDreamCommitKeepsTheDreamCursor(t *testing.T) {
	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/.dream_cursor", "12\n")
	writeWorkspaceFile(t, workspace, "memory/wiki/a.md", "a page\n")
	shaA := commitDreamMemory(t, workspace)

	writeWorkspaceFile(t, workspace, "memory/.dream_cursor", "34\n")
	writeWorkspaceFile(t, workspace, "memory/wiki/b.md", "b page\n")
	shaB := commitDreamMemory(t, workspace)

	before := readWorkspaceFile(t, workspace, "memory/.dream_cursor")
	if _, err := RevertDreamCommit(workspace, shaA); err != nil {
		t.Fatalf("RevertDreamCommit: %v", err)
	}

	if after := readWorkspaceFile(t, workspace, "memory/.dream_cursor"); after != before {
		t.Fatalf("cursor after the undo = %q, want %q", after, before)
	}
	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, "memory/.dream_cursor") {
		t.Fatalf("the revert commit touched the cursor: %q", files)
	}
	if _, err := os.Stat(filepath.Join(workspace, "memory", "wiki", "a.md")); !os.IsNotExist(err) {
		t.Fatalf("the page A added is still there: %v", err)
	}
	if got := readWorkspaceFile(t, workspace, "memory/wiki/b.md"); got != "b page\n" {
		t.Fatalf("the page B added = %q", got)
	}
	if _, err := ShowMemoryCommit(workspace, shaB); err != nil {
		t.Fatalf("ShowMemoryCommit: %v", err)
	}
}

// A restore is refused while a Dream run holds the memory lock, and a second restore is refused
// while the first one holds it. Nothing is touched in either case.
func TestRevertDreamCommitRefusesWhileTheMemoryLockIsHeld(t *testing.T) {
	workspace := newMemoryRepo(t)
	memoryBefore := readWorkspaceFile(t, workspace, "memory/MEMORY.md")
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "consolidated\n")
	sha := commitDreamMemory(t, workspace)
	head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")

	release, err := AcquireDreamLock(workspace)
	if err != nil {
		t.Fatalf("AcquireDreamLock: %v", err)
	}
	if _, err := AcquireDreamLock(workspace); !errors.Is(err, ErrDreamBusy) {
		t.Fatalf("second AcquireDreamLock err = %v, want ErrDreamBusy", err)
	}
	if _, err := RevertDreamCommit(workspace, sha); !errors.Is(err, ErrDreamBusy) {
		t.Fatalf("RevertDreamCommit while the lock is held err = %v, want ErrDreamBusy", err)
	}
	if _, err := RestoreDreamCommit(workspace, sha); !errors.Is(err, ErrDreamBusy) {
		t.Fatalf("RestoreDreamCommit while the lock is held err = %v, want ErrDreamBusy", err)
	}
	if now := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); now != head {
		t.Fatalf("a refused restore moved HEAD to %s", now)
	}
	if got := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); got != "consolidated\n" {
		t.Fatalf("a refused restore changed memory: %q", got)
	}
	release()

	if _, err := RevertDreamCommit(workspace, sha); err != nil {
		t.Fatalf("RevertDreamCommit after the lock was released: %v", err)
	}
	if got := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); got != memoryBefore {
		t.Fatalf("memory after the restore = %q, want %q", got, memoryBefore)
	}
}

// A Dream run is refused while a restore holds the memory lock, so a run and a restore never
// write the memory at the same time.
func TestDreamRunRefusesWhileTheMemoryLockIsHeld(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "remember this", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		t.Error("the Dream runner ran while a restore held the memory lock")
		return "consolidated", nil
	})

	release, err := AcquireDreamLock(workspace)
	if err != nil {
		t.Fatalf("AcquireDreamLock: %v", err)
	}
	defer release()

	if _, err := ds.Run(true); !errors.Is(err, ErrDreamBusy) {
		t.Fatalf("Dream run while the lock is held err = %v, want ErrDreamBusy", err)
	}
}

// A revert that cannot be recorded leaves the memory, the index and HEAD exactly as they were:
// there is no half-applied undo to refuse every later restore.
func TestRevertDreamCommitRollsBackWhenTheCommitCannotBeRecorded(t *testing.T) {
	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "consolidated\n")
	sha := commitDreamMemory(t, workspace)

	head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	memory := readWorkspaceFile(t, workspace, "memory/MEMORY.md")
	hook := filepath.Join(workspace, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := RevertDreamCommit(workspace, sha); err == nil {
		t.Fatal("RevertDreamCommit recorded a revert the hook refused")
	}

	if now := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); now != head {
		t.Fatalf("HEAD moved to %s", now)
	}
	if now := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); now != memory {
		t.Fatalf("memory after the failed revert = %q, want %q", now, memory)
	}
	if status := runWorkspaceGit(t, workspace, "status", "--porcelain", "-uno"); status != "" {
		t.Fatalf("the failed revert left the tree dirty: %q", status)
	}
	if staged := runWorkspaceGit(t, workspace, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("the failed revert left %q staged", staged)
	}
}

// A machine whose git converts line endings on checkout still gets back exactly the bytes the
// undo took, and a revert that cannot be recorded puts the same bytes back: git must not rewrite
// the memory behind the daemon's back.
func TestRevertDreamCommitKeepsLineEndingsWhenGitConvertsThem(t *testing.T) {
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "alpha\n")
	commitDreamMemory(t, workspace)
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "alpha\nbeta\n")
	shaB := commitDreamMemory(t, workspace)

	if _, err := RevertDreamCommit(workspace, shaB); err != nil {
		t.Fatalf("RevertDreamCommit: %v", err)
	}
	if got := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); got != "alpha\n" {
		t.Fatalf("memory after the undo = %q, want the bytes the earlier commit had", got)
	}

	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "alpha\ngamma\n")
	shaC := commitDreamMemory(t, workspace)
	hook := filepath.Join(workspace, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RevertDreamCommit(workspace, shaC); err == nil {
		t.Fatal("RevertDreamCommit recorded a revert the hook refused")
	}
	if got := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); got != "alpha\ngamma\n" {
		t.Fatalf("memory after the failed revert = %q, want the bytes it had", got)
	}
}

// An id that names no commit is not the same as git failing: the first is "no memory commit
// matches", the second is a failure that says why.
func TestRevertDreamCommitTellsAnUnknownIdFromAGitFailure(t *testing.T) {
	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "consolidated\n")
	sha := commitDreamMemory(t, workspace)

	if _, err := RevertDreamCommit(workspace, "deadbeef"); !errors.Is(err, ErrMemoryCommitNotFound) {
		t.Fatalf("unknown id err = %v, want ErrMemoryCommitNotFound", err)
	}
	if _, err := ShowMemoryCommit(workspace, "deadbeef"); !errors.Is(err, ErrMemoryCommitNotFound) {
		t.Fatalf("ShowMemoryCommit unknown id err = %v, want ErrMemoryCommitNotFound", err)
	}
	if !DreamRestoreRefused(ErrMemoryCommitNotFound) {
		t.Fatal("an unknown id is not reported as a refusal")
	}

	// A directory that is not a repository makes git fail for a reason of its own.
	broken := t.TempDir()
	if _, err := RevertDreamCommit(broken, "deadbeef"); err == nil || errors.Is(err, ErrMemoryCommitNotFound) {
		t.Fatalf("git failure err = %v, want a failure that is not ErrMemoryCommitNotFound", err)
	}
	if DreamRestoreRefused(errors.New("chief: git rev-parse deadbeef: not a git repository")) {
		t.Fatal("a git failure is not a refusal")
	}
	if _, err := RevertDreamCommit(workspace, sha); err != nil {
		t.Fatalf("the workspace was left unusable: %v", err)
	}
}

// An id that starts with a dash is never handed to git.
func TestRevertDreamCommitRejectsADashPrefixedId(t *testing.T) {
	workspace := newMemoryRepo(t)
	writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "consolidated\n")
	commitDreamMemory(t, workspace)

	if _, err := RevertDreamCommit(workspace, "--upload-pack=touch"); !errors.Is(err, ErrMemoryCommitNotFound) {
		t.Fatalf("RevertDreamCommit err = %v, want ErrMemoryCommitNotFound", err)
	}
	if _, err := ShowMemoryCommit(workspace, "--upload-pack=touch"); !errors.Is(err, ErrMemoryCommitNotFound) {
		t.Fatalf("ShowMemoryCommit err = %v, want ErrMemoryCommitNotFound", err)
	}
}

// An override file that cannot be read is an error, not "this workspace already has a prompt":
// writing the bundled prompt over it would destroy whatever is there.
func TestInitializeDreamPromptOverrideReportsAnUnreadableOverride(t *testing.T) {
	workspace := t.TempDir()
	if err := os.MkdirAll(DreamPromptOverridePath(workspace), 0o755); err != nil {
		t.Fatal(err)
	}

	created, err := InitializeDreamPromptOverride(workspace)
	if err == nil || created {
		t.Fatalf("InitializeDreamPromptOverride created=%v err=%v, want an error", created, err)
	}
}
