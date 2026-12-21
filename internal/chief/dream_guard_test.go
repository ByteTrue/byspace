package chief

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeWorkspaceFile(t *testing.T, workspace, rel, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(workspace, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readWorkspaceFile(t *testing.T, workspace, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

// A Dream run may change the memory and nothing else. Whatever else it touched is reported in the
// result and put back, and a run that completed still advances the cursor and records its memory.
func TestDreamRunRevertsChangesOutsideTheMemory(t *testing.T) {
	workspace := newMemoryRepo(t)
	position, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now())
	if err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	journalBefore := readWorkspaceFile(t, workspace, "memory/history.jsonl")
	heartbeatBefore := readWorkspaceFile(t, workspace, "HEARTBEAT.md")
	cursorBefore := readWorkspaceFile(t, workspace, "memory/.cursor")
	if err := AcknowledgeCheckpoints(workspace, "agent-1", position); err != nil {
		t.Fatalf("acknowledge checkpoint: %v", err)
	}
	deliveryBefore := readWorkspaceFile(t, workspace, "memory/.checkpoint_delivery.json")

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, workspace, "notes.md", "scratch\n")
		writeWorkspaceFile(t, workspace, "AGENTS.md", "rewritten by the run\n")
		writeWorkspaceFile(t, workspace, "memory/history.jsonl", "")
		writeWorkspaceFile(t, workspace, "memory/.cursor", "0\n")
		writeWorkspaceFile(t, workspace, "memory/.checkpoint_delivery.json", `{"cursors":{"agent-1":999}}`+"\n")
		if err := os.Remove(filepath.Join(workspace, "HEARTBEAT.md")); err != nil {
			return "", err
		}
		writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "consolidated\n")
		writeWorkspaceFile(t, workspace, "memory/wiki/page.md", "page\n")
		return "consolidated", nil
	})

	summary, err := ds.Run(true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, rel := range []string{"notes.md"} {
		if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("%s survived the run: %v", rel, err)
		}
	}
	if now := readWorkspaceFile(t, workspace, "memory/history.jsonl"); now != journalBefore {
		t.Fatalf("journal = %q, want the records the run erased", now)
	}
	if now := readWorkspaceFile(t, workspace, "HEARTBEAT.md"); now != heartbeatBefore {
		t.Fatalf("HEARTBEAT.md = %q, want the file the run deleted", now)
	}
	if now := readWorkspaceFile(t, workspace, "memory/.cursor"); now != cursorBefore {
		t.Fatalf("journal cursor = %q, want %q", now, cursorBefore)
	}
	if now := readWorkspaceFile(t, workspace, "memory/.checkpoint_delivery.json"); now != deliveryBefore {
		t.Fatalf("checkpoint delivery cursor = %q, want %q", now, deliveryBefore)
	}
	if agents := readWorkspaceFile(t, workspace, "AGENTS.md"); strings.Contains(agents, "rewritten by the run") {
		t.Fatalf("the run's rewrite of AGENTS.md survived:\n%s", agents)
	}
	for _, rel := range []string{"notes.md", "AGENTS.md", "memory/history.jsonl", "memory/.cursor", "memory/.checkpoint_delivery.json", "HEARTBEAT.md"} {
		if !strings.Contains(summary, rel) {
			t.Fatalf("the result does not report %s:\n%s", rel, summary)
		}
	}

	if now := readWorkspaceFile(t, workspace, "memory/MEMORY.md"); now != "consolidated\n" {
		t.Fatalf("memory = %q, want the run's consolidation", now)
	}
	if now := readWorkspaceFile(t, workspace, "memory/wiki/page.md"); now != "page\n" {
		t.Fatalf("wiki page = %q, want the run's page", now)
	}
	cursor, err := ReadDreamCursor(workspace)
	if err != nil || cursor != position {
		t.Fatalf("dream cursor = %d err=%v, want %d", cursor, err, position)
	}
	if subject := runWorkspaceGit(t, workspace, "log", "-1", "--format=%s", "HEAD"); subject != dreamCommitManual {
		t.Fatalf("commit subject = %q, want %q", subject, dreamCommitManual)
	}
	files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD")
	for _, rel := range []string{"memory/MEMORY.md", "memory/wiki/page.md", "memory/.dream_cursor"} {
		if !strings.Contains(files, rel) {
			t.Fatalf("commit %q does not record %s", files, rel)
		}
	}
	if strings.Contains(files, "AGENTS.md") || strings.Contains(files, "notes.md") {
		t.Fatalf("commit recorded a path outside the memory: %q", files)
	}
}

// The scratchpad belongs to the running sessions, not to Dream: notes written there while a
// run is in flight stay, the result names them as left alone, and the memory commit never
// records them.
func TestDreamRunLeavesTheScratchpadAlone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before string
		after  string
	}{
		{name: "changed during the run", before: "before\n", after: "before\nnote taken during the run\n"},
		{name: "created during the run", before: "", after: "note taken during the run\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := newMemoryRepo(t)
			if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
				t.Fatalf("append checkpoint: %v", err)
			}
			if tc.before != "" {
				writeWorkspaceFile(t, workspace, "memory/scratchpad.md", tc.before)
			}

			ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
				writeWorkspaceFile(t, workspace, "memory/scratchpad.md", tc.after)
				writeWorkspaceFile(t, workspace, "notes.md", "scratch\n")
				return "consolidated", nil
			})

			summary, err := ds.Run(true)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}

			if now := readWorkspaceFile(t, workspace, "memory/scratchpad.md"); now != tc.after {
				t.Fatalf("scratchpad = %q, want the session's notes %q", now, tc.after)
			}
			if !strings.Contains(summary, "left alone") || !strings.Contains(summary, "memory/scratchpad.md") {
				t.Fatalf("the result does not report the scratchpad as left alone:\n%s", summary)
			}
			if !strings.Contains(summary, "Reverted changes outside the memory: notes.md") {
				t.Fatalf("the result does not report notes.md as reverted:\n%s", summary)
			}
			if _, err := os.Stat(filepath.Join(workspace, "notes.md")); !os.IsNotExist(err) {
				t.Fatalf("notes.md survived the run: %v", err)
			}
			files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD")
			if strings.Contains(files, "scratchpad") {
				t.Fatalf("the memory commit recorded the scratchpad: %q", files)
			}
			if tracked := runWorkspaceGit(t, workspace, "ls-files", "memory/scratchpad.md"); strings.TrimSpace(tracked) != "" {
				t.Fatalf("the scratchpad is tracked: %q", tracked)
			}
		})
	}
}

// Another session can checkpoint while a Dream run is in flight. Those records are that
// session's work, not the run's, so they stay.
func TestDreamRunKeepsCheckpointsAppendedDuringTheRun(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "first", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	headBefore := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		if _, err := AppendCheckpoint(workspace, "other", "arrived mid-run", time.Now()); err != nil {
			return "", err
		}
		return "consolidated", nil
	})

	summary, err := ds.Run(true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summary != "consolidated" {
		t.Fatalf("summary = %q, want the run's own summary", summary)
	}
	entries, err := ReadJournal(workspace)
	if err != nil || len(entries) != 2 || entries[1].Content != "arrived mid-run" {
		t.Fatalf("journal entries = %#v err=%v", entries, err)
	}
	want := strconv.Itoa(entries[1].Cursor+1) + "\n"
	if now := readWorkspaceFile(t, workspace, "memory/.cursor"); now != want {
		t.Fatalf("journal cursor = %q, want %q", now, want)
	}
	// The run changed no memory, so the only thing it records is the cursor it advanced.
	if files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD"); files != "memory/.dream_cursor" {
		t.Fatalf("commit recorded %q, want the Dream cursor only", files)
	}
	if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head == headBefore {
		t.Fatal("the run did not record the cursor it advanced")
	}
	if status := runWorkspaceGit(t, workspace, "status", "--porcelain", "-uall"); !strings.Contains(status, "?? memory/history.jsonl") {
		t.Fatalf("the journal is no longer left untracked: %s", status)
	}
}

// The commit subject says whether the run was scheduled or asked for, and the body is the
// machine-generated summary of what the run staged.
func TestDreamCommitSubjectTellsScheduledFromManual(t *testing.T) {
	workspace := newMemoryRepo(t)
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		memory := filepath.Join(workspace, "memory", "MEMORY.md")
		data, err := os.ReadFile(memory)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(memory, append(data, []byte("note\n")...), 0o644); err != nil {
			return "", err
		}
		return "consolidated", nil
	})

	for _, tc := range []struct {
		manual     bool
		subject    string
		cursorLine string
	}{
		{manual: true, subject: "dream: manual run", cursorLine: "memory/.dream_cursor: +1 -0"},
		{manual: false, subject: "dream: periodic memory consolidation", cursorLine: "memory/.dream_cursor: +1 -1"},
	} {
		if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
			t.Fatalf("append checkpoint: %v", err)
		}
		if _, err := ds.Run(tc.manual); err != nil {
			t.Fatalf("Run(manual=%v): %v", tc.manual, err)
		}
		message := runWorkspaceGit(t, workspace, "log", "-1", "--format=%B", "HEAD")
		if !strings.HasPrefix(message, tc.subject+"\n\n") {
			t.Fatalf("commit message = %q, want it to start with %q", message, tc.subject)
		}
		for _, line := range []string{tc.cursorLine, "memory/MEMORY.md: +1 -0", "2 files changed, 2 insertions(+)"} {
			if !strings.Contains(message, line) {
				t.Fatalf("commit message = %q, want it to carry %q", message, line)
			}
		}
	}
}

// A run that fails puts back what it touched outside the memory too, and records nothing.
func TestDreamFailedRunRevertsChangesOutsideTheMemory(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	headBefore := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	journalBefore := readWorkspaceFile(t, workspace, "memory/history.jsonl")

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, workspace, "notes.md", "scratch\n")
		writeWorkspaceFile(t, workspace, "memory/scratchpad.md", "temporary\n")
		return "", errors.New("provider failed")
	})

	if _, err := ds.Run(true); err == nil {
		t.Fatal("expected the run to fail")
	}
	if _, err := os.Stat(filepath.Join(workspace, "notes.md")); !os.IsNotExist(err) {
		t.Fatalf("notes.md survived the failed run: %v", err)
	}
	if now := readWorkspaceFile(t, workspace, "memory/scratchpad.md"); now != "temporary\n" {
		t.Fatalf("scratchpad = %q, want the notes written during the run", now)
	}
	if now := readWorkspaceFile(t, workspace, "memory/history.jsonl"); now != journalBefore {
		t.Fatalf("journal = %q, want %q", now, journalBefore)
	}
	if head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); head != headBefore {
		t.Fatal("a failed run committed")
	}
	if _, err := os.Stat(DreamCursorPath(workspace)); !os.IsNotExist(err) {
		t.Fatalf("a failed run wrote a cursor: %v", err)
	}
}

func TestDreamFailedRunRestoresDirtyMemory(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, workspace, "USER.md", "staged profile\n")
	runWorkspaceGit(t, workspace, "add", "USER.md")
	before := map[string]string{
		"USER.md":                  "unstaged profile\n",
		"SOUL.md":                  "local edits\n",
		"memory/MEMORY.md":         "long-term memory\n",
		"memory/wiki/draft.md":     "untracked draft\n",
		".agents/skills/custom.md": "untracked skill\n",
	}
	for rel, data := range before {
		writeWorkspaceFile(t, workspace, rel, data)
	}
	head := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")
	failure := errors.New("provider failed")
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, workspace, "USER.md", "partial profile\n")
		writeWorkspaceFile(t, workspace, "memory/MEMORY.md", "partial memory\n")
		for _, rel := range []string{"SOUL.md", "memory/wiki/draft.md", ".agents/skills/custom.md"} {
			if err := os.Remove(filepath.Join(workspace, rel)); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(workspace, ".agents/skills/new"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeWorkspaceFile(t, workspace, ".agents/skills/new/SKILL.md", "new skill\n")
		writeWorkspaceFile(t, workspace, "memory/wiki/new.md", "new page\n")
		return "", failure
	})
	if _, err := ds.Run(true); !errors.Is(err, failure) {
		t.Fatalf("Run error = %v, want %v", err, failure)
	}
	for rel, want := range before {
		if data, err := os.ReadFile(filepath.Join(workspace, rel)); err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", rel, data, err, want)
		}
	}
	for _, rel := range []string{"memory/wiki/new.md", ".agents/skills/new", "memory/.dream_cursor"} {
		if _, err := os.Lstat(filepath.Join(workspace, rel)); !os.IsNotExist(err) {
			t.Errorf("%s survived the failed run: %v", rel, err)
		}
	}
	if got := runWorkspaceGit(t, workspace, "show", ":USER.md"); got != "staged profile" {
		t.Errorf("staged profile = %q", got)
	}
	if got := runWorkspaceGit(t, workspace, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s", got)
	}
}

// The archiver rewrites its position file while a Dream run is in flight, and a timeline that
// restarts makes a position go down. That is the archiver's work, not the run's, so it stays.
func TestDreamRunKeepsTheArchiversPositionWrittenDuringTheRun(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	if err := os.WriteFile(ArchivePositionPath(workspace), []byte(`{"committed":{"agent-1":50}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		if err := saveArchivePositionLocked(workspace, "agent-1", 3, 0, true); err != nil {
			return "", err
		}
		return "consolidated", nil
	})

	summary, err := ds.Run(true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(summary, ".archive_position.json") {
		t.Fatalf("the result blames the run for the archiver's write:\n%s", summary)
	}
	positions, _ := readArchivePositionFile(workspace)
	if positions["agent-1"] != 3 {
		t.Fatalf("archive position = %d, want the archiver's 3", positions["agent-1"])
	}
}

// A run with a shell can commit on its own. The memory repository is Dream's to version, so the
// history goes back to what it was and the run's memory is recorded in the Dream commit.
func TestDreamRunPutsBackTheRepositoryHistoryItChanged(t *testing.T) {
	workspace := newMemoryRepo(t)
	if _, err := AppendCheckpoint(workspace, "main", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	headBefore := runWorkspaceGit(t, workspace, "rev-parse", "HEAD")

	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, workspace, "notes.md", "scratch\n")
		writeWorkspaceFile(t, workspace, "SOUL.md", "soul the run rewrote\n")
		runWorkspaceGit(t, workspace, "add", "-A")
		runWorkspaceGit(t, workspace, "-c", "user.name=run", "-c", "user.email=run@local", "commit", "-q", "-m", "run: my own commit")
		return "consolidated", nil
	})

	summary, err := ds.Run(true)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(summary, ".git/HEAD") {
		t.Fatalf("the result does not report the history the run changed:\n%s", summary)
	}
	if log := runWorkspaceGit(t, workspace, "log", "--format=%s"); strings.Contains(log, "run: my own commit") {
		t.Fatalf("the run's own commit is still in the history:\n%s", log)
	}
	if now := runWorkspaceGit(t, workspace, "rev-parse", "HEAD~1"); now != headBefore {
		t.Fatalf("commit before the Dream commit = %s, want %s", now, headBefore)
	}
	if _, err := os.Stat(filepath.Join(workspace, "notes.md")); !os.IsNotExist(err) {
		t.Fatalf("notes.md survived the run: %v", err)
	}
	if now := readWorkspaceFile(t, workspace, "SOUL.md"); now != "soul the run rewrote\n" {
		t.Fatalf("SOUL.md = %q, want the run's rewrite", now)
	}
	files := runWorkspaceGit(t, workspace, "show", "--name-only", "--format=", "HEAD")
	if !strings.Contains(files, "SOUL.md") || strings.Contains(files, "notes.md") {
		t.Fatalf("Dream commit recorded %q", files)
	}
}
