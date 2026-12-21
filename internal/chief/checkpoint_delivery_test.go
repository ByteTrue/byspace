package chief

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCheckpointDeliveryAdvancesOnlyAcknowledgedSessionCursor(t *testing.T) {
	workspace := t.TempDir()
	first, err := AppendCheckpoint(workspace, MainSessionKey, "first checkpoint", time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	second, err := AppendCheckpoint(workspace, MainSessionKey, "second checkpoint", time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	pending, cursor, err := UndeliveredCheckpoints(workspace, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 || pending[0].Cursor != first || pending[1].Cursor != second || cursor != second {
		t.Fatalf("pending checkpoints = %+v, cursor = %d", pending, cursor)
	}

	if err := AcknowledgeCheckpoints(workspace, "agent-a", first); err != nil {
		t.Fatal(err)
	}
	pending, cursor, err = UndeliveredCheckpoints(workspace, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Cursor != second || cursor != second {
		t.Fatalf("after acknowledgement pending = %+v, cursor = %d", pending, cursor)
	}
	pending, _, err = UndeliveredCheckpoints(workspace, "agent-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("independent session got %d pending checkpoints, want 2", len(pending))
	}
}

func TestCheckpointDeliveryRejectsCursorOutsideJournal(t *testing.T) {
	workspace := t.TempDir()
	if err := InitializeCheckpointDelivery(workspace, "agent-a"); err != nil {
		t.Fatal(err)
	}
	if err := AcknowledgeCheckpoints(workspace, "agent-a", 9); err == nil {
		t.Fatal("acknowledged a checkpoint cursor that was never journalled")
	}
	pending, cursor, err := UndeliveredCheckpoints(workspace, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 || cursor != 0 {
		t.Fatalf("invalid acknowledgement changed state: pending=%+v cursor=%d", pending, cursor)
	}
}

func TestCheckpointDeliveryPrunesInactiveSessions(t *testing.T) {
	workspace := t.TempDir()
	cursor, err := AppendCheckpoint(workspace, MainSessionKey, "checkpoint before pruning", time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := InitializeCheckpointDelivery(workspace, "agent-a"); err != nil {
		t.Fatal(err)
	}
	if err := AcknowledgeCheckpoints(workspace, "agent-a", cursor); err != nil {
		t.Fatal(err)
	}
	if err := InitializeCheckpointDelivery(workspace, "agent-b"); err != nil {
		t.Fatal(err)
	}
	if err := AcknowledgeCheckpoints(workspace, "agent-b", cursor); err != nil {
		t.Fatal(err)
	}
	if err := RetainCheckpointDeliverySessions(workspace, []string{"agent-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, MainSessionKey, "checkpoint after pruning", time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	pending, _, err := UndeliveredCheckpoints(workspace, "agent-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 || pending[0].Content != "checkpoint before pruning" || pending[1].Content != "checkpoint after pruning" {
		t.Fatalf("pruned session did not restart at the beginning of journal history: %+v", pending)
	}
}

func TestJournalRetentionPreservesUndeliveredCheckpoints(t *testing.T) {
	workspace := t.TempDir()
	if err := InitializeCheckpointDelivery(workspace, "agent-a"); err != nil {
		t.Fatal(err)
	}
	if err := SaveDreamCursor(workspace, journalRetainedEntries+1); err != nil {
		t.Fatal(err)
	}
	var history strings.Builder
	for i := 1; i <= journalRetainedEntries+1; i++ {
		line, err := json.Marshal(JournalEntry{Cursor: i, Timestamp: "2026-01-02 03:04", Content: "checkpoint"})
		if err != nil {
			t.Fatal(err)
		}
		history.Write(line)
		history.WriteByte('\n')
	}
	if err := os.WriteFile(JournalPath(workspace), []byte(history.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CursorPath(workspace), []byte(strconv.Itoa(journalRetainedEntries+2)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendCheckpoint(workspace, MainSessionKey, "latest checkpoint", time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadJournal(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != journalRetainedEntries+2 || entries[0].Cursor != 1 {
		t.Fatalf("journal retention dropped undelivered checkpoints: count=%d first=%d", len(entries), entries[0].Cursor)
	}
}

func TestCheckpointDeliveryResetMakesHistoryPendingAgain(t *testing.T) {
	workspace := t.TempDir()
	cursor, err := AppendCheckpoint(workspace, MainSessionKey, "checkpoint", time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := AcknowledgeCheckpoints(workspace, "agent-a", cursor); err != nil {
		t.Fatal(err)
	}
	if err := ResetCheckpointDelivery(workspace, "agent-a"); err != nil {
		t.Fatal(err)
	}
	pending, gotCursor, err := UndeliveredCheckpoints(workspace, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || gotCursor != cursor {
		t.Fatalf("after reset pending = %+v, cursor = %d", pending, gotCursor)
	}
}
