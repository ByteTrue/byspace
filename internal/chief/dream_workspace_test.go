package chief

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runWorkspaceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// A run that fails, is aborted or times out leaves the cursor, the workspace and the commit
// history exactly as they were. Only a run that completes commits and advances the cursor.
func TestDreamFailedRunLeavesWorkspaceAndCommitsUntouched(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatalf("ensure workspace: %v", err)
	}
	// EnsureWorkspace may already have created the repository and its first commit; only a
	// workspace without one needs a baseline commit here.
	if _, err := exec.Command("git", "-C", workspace, "rev-parse", "HEAD").Output(); err != nil {
		runWorkspaceGit(t, workspace, "init", "-q")
		runWorkspaceGit(t, workspace, "config", "user.email", "chief@example.invalid")
		runWorkspaceGit(t, workspace, "config", "user.name", "Chief Test")
		runWorkspaceGit(t, workspace, "add", "-A")
		runWorkspaceGit(t, workspace, "commit", "-qm", "baseline")
	}
	baseline := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	if _, err := AppendCheckpoint(workspace, "s1", "checkpoint one", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, nil)
	for name, failure := range map[string]error{
		"failed":    errors.New("provider failed"),
		"aborted":   context.Canceled,
		"timed out": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			ds.runner = func(string) (string, error) { return "", failure }
			if _, err := ds.Run(true); err == nil {
				t.Fatal("expected the run to fail")
			}
			if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head != baseline {
				t.Fatalf("failed run moved HEAD to %s", head)
			}
			if status := runWorkspaceGit(t, workspace, "status", "--porcelain"); !strings.Contains(status, "memory/history.jsonl") {
				t.Fatalf("failed run changed the workspace: %s", status)
			}
			if cursor, err := ReadDreamCursor(workspace); err != nil || cursor != 0 {
				t.Fatalf("failed run left the cursor at %d (err %v)", cursor, err)
			}
			if st := ds.Status(); st.LastRun != "" || st.LastSummary != "" {
				t.Fatalf("failed run recorded a result: %#v", st)
			}
		})
	}

	ds.runner = func(string) (string, error) {
		if err := os.WriteFile(filepath.Join(workspace, "memory", "MEMORY.md"), []byte("consolidated\n"), 0o644); err != nil {
			return "", err
		}
		return "consolidated", nil
	}
	if _, err := ds.Run(true); err != nil {
		t.Fatalf("completed run: %v", err)
	}
	if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head == baseline {
		t.Fatal("completed run did not commit")
	}
	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "memory/MEMORY.md") {
		t.Fatalf("completed run did not commit the memory file: %s", files)
	}
	if cursor, err := ReadDreamCursor(workspace); err != nil || cursor != 1 {
		t.Fatalf("completed run left the cursor at %d (err %v)", cursor, err)
	}
}

// A Dream run holds its line range open from the moment it reads the pending records until the
// agent is done, so an append from another session cannot move the lines the prompt named.
func TestDreamHoldsItsLineRangeWhileTheAgentRuns(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	seedJournalRecords(t, workspace, 1, journalRetainedEntries+1, at)
	if err := SaveDreamCursor(workspace, journalRetainedEntries); err != nil {
		t.Fatal(err)
	}
	var prompt string
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(p string) (string, error) {
		prompt = p
		if _, err := AppendCheckpoint(workspace, "main", "checkpoint 1002", at); err != nil {
			return "", err
		}
		entries, err := ReadJournal(workspace)
		if err != nil {
			return "", err
		}
		if len(entries) <= journalRetainedEntries {
			return "", fmt.Errorf("journal shrank to %d entries while the agent was reading", len(entries))
		}
		pending := entries[journalRetainedEntries]
		if pending.Cursor != journalRetainedEntries+1 || pending.Line != journalRetainedEntries+1 {
			return "", fmt.Errorf("pending record moved to cursor %d line %d while the agent was reading", pending.Cursor, pending.Line)
		}
		return "consolidated", nil
	})
	if _, err := ds.Run(true); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := fmt.Sprintf("Read lines %d-%d (inclusive): 1 pending records, with %d < cursor <= %d.", journalRetainedEntries+1, journalRetainedEntries+1, journalRetainedEntries, journalRetainedEntries+1)
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt did not name the pending range %q:\n%s", want, prompt)
	}
}
