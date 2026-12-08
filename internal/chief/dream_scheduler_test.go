package chief

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDreamFailureDoesNotAdvanceCursorOrSummary(t *testing.T) {
	workspace := t.TempDir()
	if _, err := EnsureWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, "main", "remember this decision", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	ds := NewDreamScheduler(workspace, DefaultConfig().Dream, func(string) (string, error) {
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
