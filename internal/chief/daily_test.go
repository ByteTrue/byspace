package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDreamPreservesConcurrentDailyDecision(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(ws, "main", "[decision] Friday every week.", fixedClock()); err != nil {
		t.Fatal(err)
	}
	const path = "memory/daily/2026-12-08.md"
	before := readWorkspaceFile(t, ws, path)
	const exception = "[exception] This week only, move to Thursday."
	dream := NewDreamScheduler(ws, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, ws, path, "Dream rewrote the day.")
		_, err := AppendCheckpoint(ws, "main", exception, fixedClock())
		return "Reviewed Friday.", err
	})
	if _, err := dream.Run(true); err != nil {
		t.Fatal(err)
	}
	got := readWorkspaceFile(t, ws, path)
	if !strings.HasPrefix(got, before) || !strings.Contains(got, exception) || strings.Contains(got, "rewrote") {
		t.Fatalf("lost the concurrent decision or kept Dream's edits: %s", got)
	}
}

func TestDailyDecisionsKeepOneTimeChangesInOrder(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const routine = "Egret review: Fridays, first choice 09:00."
	const exception = "This review only: switch to 11:00; next week unchanged."
	const path = "memory/daily/2026-12-08.md"
	if err := os.MkdirAll(filepath.Join(ws, "memory", "daily"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, path, "Handwritten note.\n")
	var timeline []TranscriptMessage
	for i, step := range []struct{ message, checkpoint string }{
		{"白鹭展例行周五，我先选第一个。", "- [decision] " + routine + "\n- [ephemeral] unrelated task progress"},
		{"这次照第二个办，下次照旧。", "- [exception] " + exception},
	} {
		timeline = append(timeline, TranscriptMessage{Seq: i + 1, Role: "user", Text: step.message})
		for range 2 {
			a := NewArchiver(ws, func(string) (string, error) { return step.checkpoint, nil })
			a.now = fixedClock
			if _, err := a.Archive("agent", "main", timeline); err != nil {
				t.Fatal(err)
			}
		}
	}
	notes := readWorkspaceFile(t, ws, path)
	if !strings.HasPrefix(notes, "Handwritten note.") || strings.Count(notes, routine) != 1 || strings.Count(notes, exception) != 1 || strings.Index(notes, routine) > strings.Index(notes, exception) {
		t.Fatalf("missing, duplicate or reversed decisions: %s", notes)
	}
	if strings.Contains(notes, "progress") || strings.Contains(notes, "这次照第二个办") {
		t.Fatalf("daily decisions included unrelated progress or raw transcript: %s", notes)
	}
	if _, err := AppendCheckpoint(ws, "main", "[correction] Future reviews on Mondays.", fixedClock().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if next := readWorkspaceFile(t, ws, "memory/daily/2026-12-09.md"); !strings.Contains(next, "Future reviews on Mondays.") || readWorkspaceFile(t, ws, path) != notes {
		t.Fatalf("next day's correction changed the earlier record: %s", next)
	}
}
