package chief

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixedClock() time.Time { return time.Date(2026, 12, 8, 15, 24, 0, 0, time.UTC) }

// Both histories save seq 4: two exchanges with one frame per reply, or
// one exchange with a three-frame reply followed by B before restart. Pi
// restores the same four rows. The journal minute and summary can also match.
func TestArchiveLiveLegacyMultiTurn(t *testing.T) {
	const old = "[ephemeral] Ship Atlas."
	const correction = "[correction] Region B."
	for _, answer := range []string{old, correction} {
		t.Run(answer, func(t *testing.T) {
			ws := t.TempDir()
			var rows []TranscriptMessage
			for i, text := range []string{"Ship Atlas. Region A.", "Noted.", "Correction: Region B.", "OK"} {
				rows = append(rows, TranscriptMessage{Seq: i + 1, TimelineSeq: i + 1, Role: []string{"user", "assistant"}[i%2], Text: text, Timestamp: fixedClock().Format(time.RFC3339Nano)})
			}
			// Produce the legacy files through the stream-sequence archive path.
			before := append([]TranscriptMessage(nil), rows...)
			for i := range before {
				before[i].TimelineSeq = 0
			}
			if answer == correction {
				before = before[:2]
				before[1].Seq = 4
			}
			legacy := NewArchiver(ws, func(prompt string) (string, error) {
				if strings.Contains(prompt, "Correction: Region B.") != (answer == old) {
					t.Fatal("wrong pre-restart snapshot")
				}
				return old, nil
			})
			legacy.now = func() time.Time { return fixedClock().Local() }
			if _, err := legacy.Archive("agent", "main", before); err != nil {
				t.Fatal(err)
			}
			prompts := make(chan string, 3)
			run := func() error {
				a := NewArchiver(ws, func(prompt string) (string, error) {
					prompts <- prompt
					return answer, nil
				})
				_, err := a.ArchiveLive("agent", "main", func() []TranscriptMessage { return rows })
				return err
			}
			done := make(chan error, 2)
			for range 2 {
				go func() { done <- run() }()
			}
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if err := run(); err != nil {
				t.Fatal(err)
			}
			if len(prompts) != 1 {
				t.Fatalf("archive calls: %d", len(prompts))
			}
			if prompt := <-prompts; strings.Contains(prompt, "Region A.") || !strings.Contains(prompt, "Correction: Region B.") {
				t.Fatal("wrong ambiguous suffix")
			}
			entries, err := ReadJournal(ws)
			want := 1
			if answer == correction {
				want = 2
			}
			if err != nil || len(entries) != want || entries[want-1].Content != answer {
				t.Fatalf("journal: %+v (%v)", entries, err)
			}
		})
	}
}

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
	if strings.Contains(prompt, "[Archived Context Summary]") {
		t.Fatal("incremental archive prompt asks for a checkpoint the archiver did not receive")
	}
	for _, want := range []string{
		"new conversation since the last archive",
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

// A checkpoint that reached the journal before the position write failed must not be journalled
// a second time: the retry sees that the pending position's cursor is already in the journal.
func TestArchiverDoesNotDuplicateCheckpointWhenPositionWriteFails(t *testing.T) {
	ws := t.TempDir()
	runs := 0
	a := NewArchiver(ws, func(string) (string, error) {
		runs++
		return "[durable] the database is Postgres", nil
	})
	a.now = fixedClock
	commitFailed := false
	a.savePosition = func(positionKey string, position, cursor int, committed bool) error {
		if committed && !commitFailed {
			commitFailed = true
			return errors.New("position write failed")
		}
		return saveArchivePositionLocked(ws, positionKey, position, cursor, committed)
	}
	timeline := []TranscriptMessage{
		{Seq: 1, Role: "user", Text: "we decided to use Postgres"},
		{Seq: 2, Role: "assistant", Text: "noted: Postgres it is"},
	}

	if _, err := a.Archive("agent-1", "main", timeline); err == nil {
		t.Fatal("archive reported success although the position write failed")
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("journal has %d records after the failed archive, want 1", len(entries))
	}

	checkpoint, err := a.Archive("agent-1", "main", timeline)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint != "" {
		t.Fatalf("retry journalled %q a second time", checkpoint)
	}
	if runs != 1 {
		t.Fatalf("archiver ran %d times, want 1", runs)
	}
	entries, _ = ReadJournal(ws)
	if len(entries) != 1 {
		t.Fatalf("retry duplicated the checkpoint: %#v", entries)
	}

	// The recovered position still moves on: the next message is archived as the delta.
	grown := append(append([]TranscriptMessage(nil), timeline...), TranscriptMessage{Seq: 3, Role: "user", Text: "also keep the migration order"})
	if _, err := a.Archive("agent-1", "main", grown); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("archiver ran %d times, want 2", runs)
	}
	entries, _ = ReadJournal(ws)
	if len(entries) != 2 || entries[0].Cursor != 1 || entries[1].Cursor != 2 {
		t.Fatalf("journal after the delta = %#v", entries)
	}
}

// The other half of the same edge: a pending position whose checkpoint never reached the
// journal is not a position. The next archive offers the conversation again.
func TestArchiverRerunsWhenPendingCheckpointNeverReachedTheJournal(t *testing.T) {
	ws := t.TempDir()
	var prompts []string
	a := NewArchiver(ws, func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "[durable] the database is Postgres", nil
	})
	a.now = fixedClock
	timeline := []TranscriptMessage{{Seq: 1, Role: "user", Text: "we decided to use Postgres"}}

	// A directory where the journal belongs makes the append fail after the position was written.
	if err := os.MkdirAll(JournalPath(ws), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Archive("agent-1", "main", timeline); err == nil {
		t.Fatal("archive reported success although the checkpoint could not be journalled")
	}
	if err := os.Remove(JournalPath(ws)); err != nil {
		t.Fatal(err)
	}

	if _, err := a.Archive("agent-1", "main", timeline); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "we decided to use Postgres") {
		t.Fatalf("archiver ran %d times and the retry lost the conversation", len(prompts))
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("journal has %d records, want 1: %#v", len(entries), entries)
	}
	if got := a.Pending("agent-1", timeline); len(got) != 0 {
		t.Fatalf("still pending after retry: %v", got)
	}
}

func TestArchiverDoesNotClaimAnotherTimelinesCheckpoint(t *testing.T) {
	ws := t.TempDir()
	// The old agent reserved cursor 1, but its journal append never landed.
	if err := os.MkdirAll(filepath.Dir(ArchivePositionPath(ws)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ArchivePositionPath(ws), []byte(`{"pending":{"old":{"position":6,"cursor":1}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var prompt string
	a := NewArchiver(ws, func(input string) (string, error) {
		prompt = input
		return "checkpoint", nil
	})
	a.now = func() time.Time { return fixedClock().Local() }
	// A different agent now owns the same Telegram key and takes cursor 1.
	if _, err := a.Archive("new", "telegram:1", []TranscriptMessage{{Seq: 1, TimelineSeq: 1, Role: "user", Text: "other conversation"}}); err != nil {
		t.Fatal(err)
	}
	old := []TranscriptMessage{{Seq: 1, TimelineSeq: 1, Role: "user", Text: "still unarchived", Timestamp: fixedClock().Format(time.RFC3339)}}
	if _, err := a.Archive("old", "telegram:1", old); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "still unarchived") {
		t.Fatal("another agent's checkpoint consumed the failed archive")
	}
}

// /new, a compaction end and /compact can all archive one session at once. Each archive reads
// the timeline only after the previous one has finished, so no message is offered twice and the
// checkpoints stay in order.
func TestArchiveLiveSerializesConcurrentArchivesOfOneSession(t *testing.T) {
	ws := t.TempDir()
	var promptMu sync.Mutex
	var prompts []string
	a := NewArchiver(ws, func(prompt string) (string, error) {
		promptMu.Lock()
		prompts = append(prompts, prompt)
		promptMu.Unlock()
		return "[ephemeral] working state", nil
	})
	a.now = fixedClock

	var timelineMu sync.Mutex
	timeline := []TranscriptMessage{
		{Seq: 1, Role: "user", Text: "first"},
		{Seq: 2, Role: "assistant", Text: "second"},
	}
	reads := make(chan struct{}, 2)
	release := make(chan struct{})
	provider := func() []TranscriptMessage {
		timelineMu.Lock()
		snapshot := append([]TranscriptMessage(nil), timeline...)
		timelineMu.Unlock()
		reads <- struct{}{}
		<-release
		return snapshot
	}

	done := make(chan error, 2)
	go func() {
		_, err := a.ArchiveLive("agent-1", "main", provider)
		done <- err
	}()
	<-reads
	go func() {
		_, err := a.ArchiveLive("agent-1", "main", provider)
		done <- err
	}()
	select {
	case <-reads:
		t.Fatal("the second archive read the timeline while the first one was still running")
	case <-time.After(100 * time.Millisecond):
	}
	timelineMu.Lock()
	timeline = append(timeline, TranscriptMessage{Seq: 3, Role: "user", Text: "third"})
	timelineMu.Unlock()
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}

	promptMu.Lock()
	defer promptMu.Unlock()
	if len(prompts) != 2 {
		t.Fatalf("archiver ran %d times, want 2", len(prompts))
	}
	if !strings.Contains(prompts[0], "first") || !strings.Contains(prompts[0], "second") || strings.Contains(prompts[0], "third") {
		t.Fatalf("first prompt = %s", prompts[0])
	}
	if !strings.Contains(prompts[1], "third") || strings.Contains(prompts[1], "first") {
		t.Fatalf("second prompt is not the delta: %s", prompts[1])
	}
	entries, err := ReadJournal(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Cursor != 1 || entries[1].Cursor != 2 {
		t.Fatalf("journal = %#v", entries)
	}
}

// The entry cap is a property of the journal, not of one caller: an archiver answer that runs past
// the cap is truncated the same way AppendCheckpoint truncates one.
func TestArchiverRejectsOversizedCheckpoint(t *testing.T) {
	ws := t.TempDir()
	oversized := strings.Repeat("记", journalEntryMaxChars+1)
	a := NewArchiver(ws, func(string) (string, error) { return oversized, nil })
	timeline := []TranscriptMessage{{Seq: 1, Role: "user", Text: "remember this"}}
	if _, err := a.Archive("agent-1", "main", timeline); err == nil {
		t.Fatal("accepted a checkpoint that would be cut short")
	}
	if len(a.Pending("agent-1", timeline)) != 1 {
		t.Fatal("lost pending input after oversized checkpoint")
	}
}

// The per-session archive lock is released with its last holder; the map must not remember every
// session the daemon ever archived.
func TestArchiveLocksDoNotOutliveTheirArchives(t *testing.T) {
	ws := t.TempDir()
	a := NewArchiver(ws, func(string) (string, error) { return "[ephemeral] working state", nil })
	a.now = fixedClock
	timeline := func() []TranscriptMessage {
		return []TranscriptMessage{{Seq: 1, Role: "user", Text: "hello"}}
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := a.ArchiveLive(fmt.Sprintf("agent-%d", i), "main", timeline)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	kept := 0
	archiveLocksMu.Lock()
	for key := range archiveLocks {
		if strings.Contains(key, ExpandPath(ws)) {
			kept++
		}
	}
	archiveLocksMu.Unlock()
	if kept != 0 {
		t.Fatalf("%d archive locks outlived their archives", kept)
	}
}

// The scratchpad never reaches the journal: the archiver builds its prompt from the conversation
// timeline alone, so notes kept in the scratchpad reach neither the prompt nor the record.
func TestArchiverNeverArchivesTheScratchpad(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	const marker = "scratchpad-only-note-7f3a"
	if err := os.WriteFile(ScratchpadPath(ws), []byte(marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
	if _, err := a.Archive("agent-1", "main", timeline); err != nil {
		t.Fatal(err)
	}

	if len(prompts) != 1 {
		t.Fatalf("archiver ran %d times", len(prompts))
	}
	if strings.Contains(prompts[0], marker) {
		t.Fatalf("the archiver prompt carries the scratchpad:\n%s", prompts[0])
	}
	journal, err := os.ReadFile(JournalPath(ws))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(journal), marker) {
		t.Fatalf("the journal carries the scratchpad: %s", journal)
	}
}
