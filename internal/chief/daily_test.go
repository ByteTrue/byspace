package chief

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDreamKeepsConcurrentArchiveWithoutReplayingDailyNotes(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const path = "memory/daily/2026-12-08.md"
	const edited = "# 2026-12-08\n\n## 15:24 <!-- checkpoint 1 -->\n\nMy own revision.\n"
	if err := os.MkdirAll(filepath.Join(ws, "memory", "daily"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, path, edited)
	const memory = "Keep reviews on Fridays.\n"
	writeWorkspaceFile(t, ws, "memory/MEMORY.md", memory)
	const routine = "[decision] Friday every week."
	const exception = "[exception] This week only, move to Thursday."
	if _, err := AppendCheckpoint(ws, "main", routine, fixedClock()); err != nil {
		t.Fatal(err)
	}
	timeline := []TranscriptMessage{{Seq: 1, Role: "user", Text: "Thursday this time."}}
	dream := NewDreamScheduler(ws, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, ws, path, "Dream rewrote the day.")
		writeWorkspaceFile(t, ws, "memory/MEMORY.md", "Friday every week.")
		a := NewArchiver(ws, func(string) (string, error) { return exception, nil })
		a.now = fixedClock
		if _, err := a.Archive("agent", "main", timeline); err != nil {
			return "", err
		}
		return "", context.Canceled
	})
	if _, err := dream.Run(true); !errors.Is(err, context.Canceled) {
		t.Fatalf("failed Dream: %v", err)
	}
	if got := readWorkspaceFile(t, ws, path); got != edited {
		t.Errorf("rollback changed the edited note: %q", got)
	}
	if got := readWorkspaceFile(t, ws, "memory/MEMORY.md"); got != memory {
		t.Errorf("rollback lost the user's edit: %q", got)
	}
	if cursor, err := ReadDreamCursor(ws); err != nil || cursor != 0 {
		t.Fatalf("failed Dream advanced to %d: %v", cursor, err)
	}
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if pending := NewArchiver(ws, nil).Pending("agent", timeline); len(pending) != 0 {
		t.Errorf("lost archive progress: %v", pending)
	}
	entries, err := ReadJournal(ws)
	if err != nil || len(entries) != 2 || entries[0].Content != routine || entries[1].Content != exception {
		t.Fatalf("checkpoints after rollback: %+v, %v", entries, err)
	}
	retry := NewDreamScheduler(ws, DefaultConfig().Dream, time.UTC, func(string) (string, error) {
		writeWorkspaceFile(t, ws, path, "Dream rewrote the day.")
		return "Reviewed Friday.", nil
	})
	if _, err := retry.Run(true); err != nil {
		t.Fatal(err)
	}
	if cursor, err := ReadDreamCursor(ws); err != nil || cursor != 2 {
		t.Errorf("retried Dream advanced to %d: %v", cursor, err)
	}
	if got := readWorkspaceFile(t, ws, path); got != edited {
		t.Errorf("successful Dream changed the edited note: %q", got)
	}
}

func TestArchiveKeepsDatedDecisionsOnlyInJournal(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const path = "memory/daily/2026-12-08.md"
	const edited = "# 2026-12-08\n\nHandwritten note.\n"
	if err := os.MkdirAll(filepath.Join(ws, "memory", "daily"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, path, edited)
	steps := []struct{ message, checkpoint, archived string }{
		{"例行周五，12 月 11 日先选第一个。", "- [decision] Egret reviews on Fridays. 2026-12-11: 09:00.\n- [ephemeral] Preparing slides.", "2026-12-08 15:24"},
		{"这次照第二个办，下次照旧。", "- [exception] 2026-12-11 only: switch to 11:00; later Fridays unchanged.", "2026-12-08 15:24"},
		{"以后改成每周一。", "- [correction] Future Egret reviews on Mondays instead of Fridays.", "2026-12-09 15:24"},
	}
	var timeline []TranscriptMessage
	for i, step := range steps {
		timeline = append(timeline, TranscriptMessage{Seq: i + 1, Role: "user", Text: step.message})
		for range 2 {
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			a := NewArchiver(ws, func(string) (string, error) { return step.checkpoint, nil })
			a.now = fixedClock
			if i == 2 {
				a.now = func() time.Time { return fixedClock().Add(24 * time.Hour) }
			}
			if _, err := a.Archive("agent", "main", timeline); err != nil {
				t.Fatal(err)
			}
		}
	}
	entries, err := ReadJournal(ws)
	if err != nil || len(entries) != len(steps) {
		t.Fatalf("checkpoints after reopening: %+v, %v", entries, err)
	}
	for i, entry := range entries {
		if entry.Cursor != i+1 || entry.Timestamp != steps[i].archived || entry.Content != steps[i].checkpoint || entry.SessionKey != "main" {
			t.Errorf("checkpoint %d: %+v", i+1, entry)
		}
	}
	if got := readWorkspaceFile(t, ws, path); got != edited {
		t.Errorf("archive changed the handwritten note: %q", got)
	}
	if files, err := os.ReadDir(filepath.Join(ws, "memory", "daily")); err != nil || len(files) != 1 {
		t.Errorf("daily files after archive: %v, %v", files, err)
	}
}
