package chief

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDreamRollbackKeepsConcurrentArchive(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "first", time.Now()); err != nil {
		t.Fatal(err)
	}
	runWorkspaceGit(t, workspace, "branch", "other")
	runWorkspaceGit(t, workspace, "tag", "existing")
	head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	writeWorkspaceFile(t, workspace, "USER.md", "staged\n")
	runWorkspaceGit(t, workspace, "add", "USER.md")
	writeWorkspaceFile(t, workspace, "USER.md", "local\n")
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		if _, err := AppendCheckpoint(workspace, "other", "mid-run", time.Now()); err != nil {
			return "", err
		}
		if err := saveArchivePositionLocked(workspace, "other", 7, 0, true); err != nil {
			return "", err
		}
		writeWorkspaceFile(t, workspace, "USER.md", "provider edit\n")
		runWorkspaceGit(t, workspace, "add", "USER.md")
		runWorkspaceGit(t, workspace, "-c", "user.name=Dream", "-c", "user.email=dream@example.invalid", "commit", "-qm", "provider commit")
		return "", context.Canceled
	})
	if _, err := ds.Run(true); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if got := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s", got)
	}
	for _, ref := range []string{"other", "existing"} {
		if got := runWorkspaceGit(t, workspace, "rev-parse", ref); got != head {
			t.Errorf("%s moved to %s", ref, got)
		}
	}
	if got := runWorkspaceGit(t, workspace, "show", ":USER.md"); got != "staged" {
		t.Errorf("index = %q", got)
	}
	if got := readWorkspaceFile(t, workspace, "USER.md"); got != "local\n" {
		t.Errorf("working copy = %q", got)
	}
	if entries, err := ReadJournal(workspace); err != nil || len(entries) != 2 || entries[1].Content != "mid-run" {
		t.Errorf("checkpoints = %+v, %v", entries, err)
	}
	if got := readWorkspaceFile(t, workspace, "memory/.cursor"); got != "3\n" {
		t.Errorf("journal cursor = %q", got)
	}
	if positions, _ := readArchivePositionFile(workspace); positions["other"] != 7 {
		t.Errorf("archive position = %v", positions)
	}
}

func TestDreamRollbackRejectsInvalidRepository(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "first", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(workspace, ".git", "index"), filepath.Join(workspace, ".git", "saved-index")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, ".git", "index"), 0700); err != nil {
		t.Fatal(err)
	}
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) { t.Fatal("ran without a snapshot"); return "", nil })
	if _, err := ds.Run(true); err == nil {
		t.Fatal("missing snapshot error")
	}
}

func TestDreamRollbackOnCommitFailure(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "first", time.Now()); err != nil {
		t.Fatal(err)
	}
	before := readWorkspaceFile(t, workspace, "USER.md")
	agents := readWorkspaceFile(t, workspace, "AGENTS.md")
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, workspace, "USER.md", "uncommitted memory\n")
		writeWorkspaceFile(t, workspace, ".git/index.lock", "busy")
		return "result", nil
	})
	if _, err := ds.Run(true); err == nil {
		t.Error("reported success after git refused to commit")
	}
	if got := readWorkspaceFile(t, workspace, "USER.md"); got != before {
		t.Error("uncommitted memory survived")
	}
	if got := readWorkspaceFile(t, workspace, "AGENTS.md"); got != agents {
		t.Error("published uncommitted context")
	}
	if st := ds.Status(); st.LastRun != "" || st.PendingEntries != 1 {
		t.Errorf("status = %+v", st)
	}
}
