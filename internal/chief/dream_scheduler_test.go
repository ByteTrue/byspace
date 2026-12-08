package chief

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func appendJournalLine(t *testing.T, workspace, raw string) {
	t.Helper()
	f, err := os.OpenFile(JournalPath(workspace), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(raw + "\n"); err != nil {
		t.Fatal(err)
	}
}

func TestDreamFailureDoesNotAdvanceCursorOrSummary(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, "main", "remember this decision", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		return "", errors.New("provider failed")
	})
	if _, err := ds.Run(true); err == nil {
		t.Fatal("Dream unexpectedly succeeded")
	}
	status := ds.Status()
	if status.LastRun != "" || status.LastSummary != "" {
		t.Fatalf("failed Dream advanced durable status: %#v", status)
	}
	if _, err := os.Stat(DreamCursorPath(workspace)); !os.IsNotExist(err) {
		t.Fatalf("failed Dream wrote a cursor: %v", err)
	}
	if status.PendingEntries != 1 {
		t.Fatalf("pending entries = %d, want the failed run's entry retained", status.PendingEntries)
	}

	ds.runner = func(string) (string, error) { return "consolidated", nil }
	if summary, err := ds.Run(true); err != nil || summary != "consolidated" {
		t.Fatalf("retry summary=%q err=%v", summary, err)
	}
	if status := ds.Status(); status.LastSummary != "consolidated" {
		t.Fatalf("successful retry did not record its summary: %#v", status)
	}
	cursor, err := os.ReadFile(DreamCursorPath(workspace))
	if err != nil || strings.TrimSpace(string(cursor)) != "1" {
		t.Fatalf("successful retry cursor=%q err=%v", cursor, err)
	}
}

// Dream reads only the records after the cursor it last processed: it points the agent at the
// physical line range of the pending records and at the cursor range, and the cursor moves to the
// last pending record once the run completes.
func TestDreamPromptDescribesPendingRangeAndAdvancesCursor(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for _, content := range []string{"first checkpoint", "second checkpoint"} {
		if _, err := AppendCheckpoint(workspace, "main", content, at); err != nil {
			t.Fatal(err)
		}
	}
	appendJournalLine(t, workspace, "{not json")
	if _, err := AppendCheckpoint(workspace, "main", "third checkpoint", at); err != nil {
		t.Fatal(err)
	}
	if err := SaveDreamCursor(workspace, 1); err != nil {
		t.Fatal(err)
	}

	var prompts []string
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "consolidated", nil
	})
	summary, err := ds.Run(true)
	if err != nil || summary != "consolidated" {
		t.Fatalf("Run summary=%q err=%v", summary, err)
	}
	if len(prompts) != 1 {
		t.Fatalf("Dream ran the agent %d times, want 1", len(prompts))
	}
	prompt := prompts[0]

	journal, err := filepath.Abs(JournalPath(workspace))
	if err != nil {
		t.Fatal(err)
	}
	wantHistory := fmt.Sprintf("## Conversation History\n\nHistory file: %s\nRead lines 2-4 (inclusive): 2 pending records, with 1 < cursor <= 3.\n\nRead and consolidate the full content of these records, oldest first.", journal)
	if !strings.Contains(prompt, wantHistory) {
		t.Fatalf("prompt does not describe the pending range:\n%s", prompt)
	}
	if !strings.HasPrefix(prompt, "You are running Dream.") {
		t.Fatalf("prompt does not open with the bundled Dream prompt:\n%s", prompt)
	}
	skillCreator := filepath.Join(workspace, ".agents", "skills", "skill-creator", "SKILL.md")
	if !strings.Contains(prompt, skillCreator) {
		t.Fatalf("prompt does not name the workspace skill creator path:\n%s", prompt)
	}
	for _, content := range []string{"first checkpoint", "second checkpoint", "third checkpoint"} {
		if strings.Contains(prompt, content) {
			t.Fatalf("prompt inlined journal content %q instead of pointing at the range", content)
		}
	}
	if cursor, err := ReadDreamCursor(workspace); err != nil || cursor != 3 {
		t.Fatalf("dream cursor = %d, %v; want 3", cursor, err)
	}
	if status := ds.Status(); status.PendingEntries != 0 || status.LastSummary != "consolidated" {
		t.Fatalf("status after a completed run = %#v", status)
	}
}

// Nothing pending means Dream has nothing to consolidate: it does not spend an agent run and the
// cursor stays where it is.
func TestDreamWithoutPendingRecordsDoesNotRunTheAgent(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for _, content := range []string{"first checkpoint", "second checkpoint"} {
		if _, err := AppendCheckpoint(workspace, "main", content, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveDreamCursor(workspace, 2); err != nil {
		t.Fatal(err)
	}

	called := false
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		called = true
		return "should not run", nil
	})
	out, err := ds.Run(true)
	if err != nil {
		t.Fatalf("Run with nothing pending: %v", err)
	}
	if called {
		t.Fatal("Dream ran the agent with no pending journal records")
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("Run with nothing pending returned no explanation")
	}
	if cursor, err := ReadDreamCursor(workspace); err != nil || cursor != 2 {
		t.Fatalf("dream cursor = %d, %v; want 2", cursor, err)
	}
	if status := ds.Status(); status.LastRun != "" || status.LastSummary != "" || status.PendingEntries != 0 {
		t.Fatalf("status after a run with nothing pending = %#v", status)
	}
}
