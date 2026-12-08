package chief

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The journal is one checkpoint record per line, each carrying its own monotonic cursor. The
// cursor file names the cursor the next checkpoint will take, so a lost cursor file can never
// hand out a cursor that history already used.
func TestAppendCheckpointAssignsMonotonicCursors(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC)
	for i, content := range []string{"first checkpoint", "second checkpoint", "third checkpoint"} {
		cursor, err := AppendCheckpoint(ws, "main", content, at.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if cursor != i+1 {
			t.Fatalf("checkpoint %d cursor = %d, want %d", i, cursor, i+1)
		}
	}

	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("journal has %d records, want 3", len(entries))
	}
	for i, entry := range entries {
		if entry.Cursor != i+1 {
			t.Fatalf("record %d cursor = %d, want %d", i, entry.Cursor, i+1)
		}
		if entry.SessionKey != "main" {
			t.Fatalf("record %d session key = %q", i, entry.SessionKey)
		}
		if entry.Content != entries[i].Content || strings.TrimSpace(entry.Content) == "" {
			t.Fatalf("record %d content = %q", i, entry.Content)
		}
	}
	if entries[0].Timestamp != "2026-12-08 15:24" || entries[2].Timestamp != "2026-12-08 15:26" {
		t.Fatalf("timestamps = %q / %q", entries[0].Timestamp, entries[2].Timestamp)
	}

	raw, err := os.ReadFile(CursorPath(ws))
	if err != nil {
		t.Fatalf("cursor file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "4" {
		t.Fatalf("cursor file = %q, want the next cursor 4", raw)
	}
	if next, err := NextCursor(ws); err != nil || next != 4 {
		t.Fatalf("NextCursor = %d, %v", next, err)
	}

	if dream, err := ReadDreamCursor(ws); err != nil || dream != 0 {
		t.Fatalf("dream cursor before any Dream run = %d, %v", dream, err)
	}
	if _, err := os.Stat(DreamCursorPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("dream cursor file exists before Dream ran: %v", err)
	}

	pending, err := ReadJournalSinceCursor(ws, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Cursor != 3 {
		t.Fatalf("entries after cursor 2 = %#v", pending)
	}

	// A lost cursor file must not hand out a cursor the journal already holds.
	if err := os.Remove(CursorPath(ws)); err != nil {
		t.Fatal(err)
	}
	cursor, err := AppendCheckpoint(ws, "main", "fourth checkpoint", at)
	if err != nil {
		t.Fatal(err)
	}
	if cursor != 4 {
		t.Fatalf("cursor after losing the cursor file = %d, want 4", cursor)
	}
}

// The session key is optional: a checkpoint written without one carries no session_key field.
func TestAppendCheckpointOmitsEmptySessionKey(t *testing.T) {
	ws := t.TempDir()
	if _, err := AppendCheckpoint(ws, "", "no session", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(JournalPath(ws))
	if err != nil {
		t.Fatal(err)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &line); err != nil {
		t.Fatalf("journal line is not one JSON object: %v (%s)", err, raw)
	}
	if _, present := line["session_key"]; present {
		t.Fatalf("empty session key was written: %s", raw)
	}
	for _, field := range []string{"cursor", "timestamp", "content"} {
		if _, present := line[field]; !present {
			t.Fatalf("journal record is missing %q: %s", field, raw)
		}
	}
}

// Dream's cursor is the last cursor Dream processed, and it is its own file: saving it never
// touches the cursor that hands out new checkpoints.
func TestSaveDreamCursorLeavesWriteCursorAlone(t *testing.T) {
	ws := t.TempDir()
	if _, err := AppendCheckpoint(ws, "main", "checkpoint", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := SaveDreamCursor(ws, 1); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadDreamCursor(ws); err != nil || got != 1 {
		t.Fatalf("dream cursor = %d, %v", got, err)
	}
	if next, err := NextCursor(ws); err != nil || next != 2 {
		t.Fatalf("next cursor = %d, %v", next, err)
	}
	if pending, err := ReadJournalSinceCursor(ws, 1); err != nil || len(pending) != 0 {
		t.Fatalf("entries after dream cursor = %#v, %v", pending, err)
	}
}

// One checkpoint is one cursor. A checkpoint longer than the journal's per-entry cap is cut to
// the cap with a visible marker, never split across two entries.
func TestAppendCheckpointTruncatesOversizedEntry(t *testing.T) {
	const entryCap = 64_000
	ws := t.TempDir()
	at := time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC)
	oversized := strings.Repeat("记", entryCap+5_000)
	cursor, err := AppendCheckpoint(ws, "main", oversized, at)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Cursor != cursor {
		t.Fatalf("an oversized checkpoint became %d entries: %#v", len(entries), entries)
	}
	kept := entries[0].Content
	if got := len([]rune(kept)); got > entryCap {
		t.Fatalf("entry holds %d characters, cap is %d", got, entryCap)
	}
	if !strings.HasSuffix(kept, "(truncated)") {
		t.Fatalf("truncation is not visible in the entry: %q", kept[len(kept)-40:])
	}
	if !strings.HasPrefix(kept, strings.Repeat("记", 1_000)) {
		t.Fatal("the head of the checkpoint was not kept")
	}
}

// Retention trims the journal to the newest entries, but the dream cursor is a floor: an entry
// Dream has not processed yet is never dropped, even when that leaves more than the limit.
func TestJournalRetentionKeepsNewestAndNeverDropsUnprocessed(t *testing.T) {
	const retained = 1_000
	ws := t.TempDir()
	at := time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC)
	seed := func(from, to int) {
		t.Helper()
		var buf strings.Builder
		for i := from; i <= to; i++ {
			line, err := json.Marshal(JournalEntry{Cursor: i, Timestamp: at.Format(journalTimestampLayout), Content: fmt.Sprintf("checkpoint %d", i), SessionKey: "main"})
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(line)
			buf.WriteByte('\n')
		}
		if err := os.MkdirAll(filepath.Dir(JournalPath(ws)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(JournalPath(ws), []byte(buf.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	appendOne := func(i int) {
		t.Helper()
		if _, err := AppendCheckpoint(ws, "main", fmt.Sprintf("checkpoint %d", i), at); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	cursors := func() []int {
		t.Helper()
		entries, err := ReadJournal(ws)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]int, len(entries))
		for i, entry := range entries {
			out[i] = entry.Cursor
		}
		return out
	}
	span := func(got []int) string {
		if len(got) == 0 {
			return "no entries"
		}
		return fmt.Sprintf("%d entries from cursor %d to %d", len(got), got[0], got[len(got)-1])
	}

	// Dream has processed nothing: every entry is still owed to Dream, so nothing may go.
	seed(1, retained+5)
	appendOne(retained + 6)
	if got := cursors(); len(got) != retained+6 {
		t.Fatalf("Dream has processed nothing but the journal holds %s, want all %d entries", span(got), retained+6)
	}

	// Dream processed the first five: the unprocessed floor wins over the entry limit.
	if err := SaveDreamCursor(ws, 5); err != nil {
		t.Fatal(err)
	}
	appendOne(retained + 7)
	if got := cursors(); len(got) != retained+2 || got[0] != 6 || got[len(got)-1] != retained+7 {
		t.Fatalf("after dream cursor 5 the journal holds %s, want %d entries from cursor 6 to %d", span(got), retained+2, retained+7)
	}

	// Dream processed most of it: the limit applies, and the newest entries stay with every
	// unprocessed entry among them.
	if err := SaveDreamCursor(ws, 900); err != nil {
		t.Fatal(err)
	}
	appendOne(retained + 8)
	got := cursors()
	if len(got) != retained || got[0] != 9 || got[len(got)-1] != retained+8 {
		t.Fatalf("after dream cursor 900 the journal holds %s, want %d entries from cursor 9 to %d", span(got), retained, retained+8)
	}
	for i := 1; i < len(got); i++ {
		if got[i] != got[i-1]+1 {
			t.Fatalf("cursors are not contiguous after retention: %d then %d", got[i-1], got[i])
		}
	}
	pending, err := ReadJournalSinceCursor(ws, 900)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != retained+8-900 {
		t.Fatalf("Dream is owed %d entries, want %d", len(pending), retained+8-900)
	}
	if next, err := NextCursor(ws); err != nil || next != retained+9 {
		t.Fatalf("next cursor after retention = %d, %v", next, err)
	}
}

// seedJournalRecords writes records with cursors from..to straight to the journal, bypassing
// append and retention.
func seedJournalRecords(t *testing.T, workspace string, from, to int, at time.Time) {
	t.Helper()
	var buf strings.Builder
	for i := from; i <= to; i++ {
		line, err := json.Marshal(JournalEntry{Cursor: i, Timestamp: at.Format(journalTimestampLayout), Content: fmt.Sprintf("checkpoint %d", i), SessionKey: "main"})
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(JournalPath(workspace)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(JournalPath(workspace), []byte(buf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Retention rewrites the journal in place, which moves every physical line. A Dream prompt names
// the lines its records sit on, so retention waits until the run reading them is done.
func TestJournalRetentionWaitsForAnOpenDreamRead(t *testing.T) {
	ws := t.TempDir()
	at := time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC)
	seedJournalRecords(t, ws, 1, journalRetainedEntries+1, at)
	if err := SaveDreamCursor(ws, journalRetainedEntries); err != nil {
		t.Fatal(err)
	}

	endRead := beginDreamRead()
	if _, err := AppendCheckpoint(ws, "main", "checkpoint 1002", at); err != nil {
		t.Fatalf("append during dream read: %v", err)
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != journalRetainedEntries+2 {
		t.Fatalf("journal holds %d entries while a Dream read is open, want %d", len(entries), journalRetainedEntries+2)
	}
	pending := entries[journalRetainedEntries]
	if pending.Cursor != journalRetainedEntries+1 || pending.Line != journalRetainedEntries+1 {
		t.Fatalf("pending record moved to cursor %d line %d while a Dream read is open", pending.Cursor, pending.Line)
	}

	endRead()
	if _, err := AppendCheckpoint(ws, "main", "checkpoint 1003", at); err != nil {
		t.Fatalf("append after dream read: %v", err)
	}
	entries, err = ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != journalRetainedEntries {
		t.Fatalf("journal holds %d entries after the Dream read closed, want %d", len(entries), journalRetainedEntries)
	}
	if entries[0].Cursor != 4 || entries[len(entries)-1].Cursor != journalRetainedEntries+3 {
		t.Fatalf("retention kept cursors %d..%d, want 4..%d", entries[0].Cursor, entries[len(entries)-1].Cursor, journalRetainedEntries+3)
	}
}
