package chief

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func fixedClock() time.Time { return time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC) }

func TestArchiverWritesCheckpointAndAdvancesPosition(t *testing.T) {
	ws := t.TempDir()
	var prompts []string
	a := NewArchiver(ws, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "[durable] the database is Postgres", nil
	})
	a.now = fixedClock

	timeline := []TranscriptMessage{
		{Seq: 1, Role: "user", Text: "we decided to use Postgres"},
		{Seq: 2, Role: "assistant", Text: "noted: Postgres it is"},
	}
	checkpoint, err := a.Archive("agent-1", "telegram:1", timeline)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint != "[durable] the database is Postgres" {
		t.Fatalf("checkpoint = %q", checkpoint)
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("journal has %d records, want 1", len(entries))
	}
	if entries[0].Cursor != 1 || entries[0].SessionKey != "telegram:1" || entries[0].Timestamp != "2026-12-08 15:24" {
		t.Fatalf("record = %#v", entries[0])
	}
	if entries[0].Content != "[durable] the database is Postgres" {
		t.Fatalf("record content = %q", entries[0].Content)
	}

	if len(prompts) != 1 {
		t.Fatalf("archiver ran %d times", len(prompts))
	}
	prompt := prompts[0]
	for _, want := range []string{
		"Create a compact replacement checkpoint for this session.",
		"[permanent]",
		"[durable]",
		"[ephemeral]",
		"[correction]",
		NothingCheckpoint,
		"[User] we decided to use Postgres",
		"[Assistant] noted: Postgres it is",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("archiver prompt is missing %q:\n%s", want, prompt)
		}
	}

	// The position advanced: the same transcript is not archived a second time.
	if _, err := a.Archive("agent-1", "telegram:1", timeline); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 {
		t.Fatalf("archiver re-ran on an already archived transcript: %d runs", len(prompts))
	}
	entries, _ = ReadJournal(ws)
	if len(entries) != 1 {
		t.Fatalf("journal grew without new messages: %d records", len(entries))
	}

	// Only what was said after the archived position reaches the next prompt.
	grown := append(append([]TranscriptMessage(nil), timeline...), TranscriptMessage{Seq: 5, Role: "user", Text: "also keep the migration order"})
	if _, err := a.Archive("agent-1", "telegram:1", grown); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 {
		t.Fatalf("archiver ran %d times, want 2", len(prompts))
	}
	if !strings.Contains(prompts[1], "also keep the migration order") || strings.Contains(prompts[1], "we decided to use Postgres") {
		t.Fatalf("second prompt is not the delta:\n%s", prompts[1])
	}
	entries, _ = ReadJournal(ws)
	if len(entries) != 2 || entries[1].Cursor != 2 {
		t.Fatalf("journal after the second checkpoint = %#v", entries)
	}
}

// A checkpoint of "(nothing)" is not a record: nothing is written, but the position still moves
// so the same conversation is not offered to the archiver again.
func TestArchiverSkipsNothingCheckpoint(t *testing.T) {
	ws := t.TempDir()
	runs := 0
	a := NewArchiver(ws, func(string) (string, error) {
		runs++
		return NothingCheckpoint, nil
	})
	a.now = fixedClock
	timeline := []TranscriptMessage{{Seq: 1, Role: "user", Text: "hello"}}

	checkpoint, err := a.Archive("agent-1", "main", timeline)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint != "" {
		t.Fatalf("checkpoint = %q, want none", checkpoint)
	}
	if _, err := os.Stat(JournalPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("a nothing checkpoint was written: %v", err)
	}
	if _, err := os.Stat(CursorPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("a nothing checkpoint took a cursor: %v", err)
	}
	if _, err := a.Archive("agent-1", "main", timeline); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("archiver ran %d times, want 1", runs)
	}
}

// A failed archive keeps the position: the next attempt sees the same conversation again.
func TestArchiverFailureKeepsPosition(t *testing.T) {
	ws := t.TempDir()
	var prompts []string
	failing := true
	a := NewArchiver(ws, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		if failing {
			return "", errors.New("provider failed")
		}
		return "[ephemeral] waiting on the migration", nil
	})
	a.now = fixedClock
	timeline := []TranscriptMessage{{Seq: 3, Role: "user", Text: "run the migration"}}

	if _, err := a.Archive("agent-1", "main", timeline); err == nil {
		t.Fatal("failed archive reported success")
	}
	if _, err := os.Stat(JournalPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("failed archive wrote a record: %v", err)
	}

	// An empty answer is not a checkpoint either.
	failing = false
	a.runner = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "   ", nil
	}
	if _, err := a.Archive("agent-1", "main", timeline); err == nil {
		t.Fatal("empty checkpoint reported success")
	}
	if _, err := os.Stat(JournalPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("empty checkpoint wrote a record: %v", err)
	}

	a.runner = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "[ephemeral] waiting on the migration", nil
	}
	if _, err := a.Archive("agent-1", "main", timeline); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 3 {
		t.Fatalf("archiver ran %d times, want 3", len(prompts))
	}
	for i, prompt := range prompts {
		if !strings.Contains(prompt, "run the migration") {
			t.Fatalf("attempt %d lost the unarchived conversation:\n%s", i, prompt)
		}
	}
	entries, _ := ReadJournal(ws)
	if len(entries) != 1 {
		t.Fatalf("journal has %d records, want 1", len(entries))
	}
}

// The position belongs to one provider timeline. A timeline whose sequence numbers no longer
// reach the stored position is a different conversation: archive it from the start rather than
// silently skipping its opening messages.
func TestArchiverRearchivesWhenTimelineShrank(t *testing.T) {
	ws := t.TempDir()
	var prompts []string
	a := NewArchiver(ws, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "[ephemeral] working state", nil
	})
	a.now = fixedClock

	if _, err := a.Archive("agent-1", "main", []TranscriptMessage{{Seq: 10, Role: "user", Text: "old conversation"}, {Seq: 20, Role: "assistant", Text: "old reply"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Archive("agent-1", "main", []TranscriptMessage{{Seq: 1, Role: "user", Text: "fresh conversation"}}); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "fresh conversation") || strings.Contains(prompts[1], "old conversation") {
		t.Fatalf("reset timeline was not archived from the start:\n%s", prompts[1])
	}
}
