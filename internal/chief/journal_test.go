package chief

import (
	"encoding/json"
	"os"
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
