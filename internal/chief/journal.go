package chief

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// JournalEntry is one archiver checkpoint. Every record carries its own cursor so a record is
// self-describing: the cursor file only says which cursor the next checkpoint will take.
type JournalEntry struct {
	Cursor     int    `json:"cursor"`
	Timestamp  string `json:"timestamp"`
	Content    string `json:"content"`
	SessionKey string `json:"session_key,omitempty"`
	// Line is the 1-based physical line the record occupies in the journal. It is derived from
	// the file and never persisted, so Dream can name the exact range an agent has to read.
	Line int `json:"-"`
}

// journalTimestampLayout matches nanobot's history timestamp.
const journalTimestampLayout = "2006-01-02 15:04"

// journalEntryMaxChars caps one checkpoint. A checkpoint is always one entry, so an oversized
// one is cut down to the cap instead of being split across two cursors.
const journalEntryMaxChars = 64_000

// journalTruncatedMarker makes the cut visible to whoever reads the journal.
const journalTruncatedMarker = "\n... (truncated)"

// journalRetainedEntries is how many entries retention keeps at most.
const journalRetainedEntries = 1_000

// truncateEntryContent cuts content to the entry cap, marker included.
func truncateEntryContent(content string) string {
	runes := []rune(content)
	if len(runes) <= journalEntryMaxChars {
		return content
	}
	return string(runes[:journalEntryMaxChars-len([]rune(journalTruncatedMarker))]) + journalTruncatedMarker
}

// journalMu serializes cursor allocation and the appends that consume it.
var journalMu sync.Mutex

// JournalPath is the checkpoint journal, one JSON object per line.
func JournalPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", "history.jsonl")
}

// ScratchpadPath is where a session keeps temporary notes for itself. The scratchpad belongs to
// the running sessions: it is never committed to the memory repository, never archived into the
// journal, and never part of the workspace context.
func ScratchpadPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", "scratchpad.md")
}

// CursorPath holds the cursor the next checkpoint will take.
func CursorPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", ".cursor")
}

// DreamCursorPath holds the last cursor Dream has processed.
func DreamCursorPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", ".dream_cursor")
}

// AppendCheckpoint writes one checkpoint and returns the cursor it was given. The cursor is
// derived from both the cursor file and the journal, so losing the cursor file can never hand
// out a cursor that history already used.
func AppendCheckpoint(workspaceDir, sessionKey, content string, now time.Time) (int, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return 0, fmt.Errorf("chief: refusing to journal an empty checkpoint")
	}
	jpath := JournalPath(workspaceDir)
	if err := os.MkdirAll(filepath.Dir(jpath), 0o755); err != nil {
		return 0, err
	}

	journalMu.Lock()
	defer journalMu.Unlock()

	cursor, err := nextCursorLocked(workspaceDir)
	if err != nil {
		return 0, err
	}
	if err := appendCheckpointLocked(workspaceDir, sessionKey, content, now, cursor); err != nil {
		return 0, err
	}
	return cursor, nil
}

// appendCheckpointLocked writes one entry with the cursor it was given, advances the cursor
// file and applies retention. The caller holds journalMu and chose the cursor.
func appendCheckpointLocked(workspaceDir, sessionKey, content string, now time.Time, cursor int) error {
	entry := JournalEntry{
		Cursor:     cursor,
		Timestamp:  now.Format(journalTimestampLayout),
		Content:    truncateEntryContent(content),
		SessionKey: sessionKey,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(JournalPath(workspaceDir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := writeCursorFile(workspaceDir, cursor+1); err != nil {
		return err
	}
	pruneJournalLocked(workspaceDir)
	return nil
}

// pruneJournalLocked applies retention: the newest journalRetainedEntries entries stay, while the
// Dream cursor and the slowest registered Chief session are floors — unprocessed entries are never
// dropped, even when that leaves more than the limit. Trimming is best effort: the checkpoint that
// was just journalled is safe either way, and the next append trims again.
// dreamReads counts the Dream runs that currently hold a line range open in the journal.
// Retention rewrites the file in place, so it must not run underneath them: a Dream prompt names
// physical lines, and trimming processed records would move the range the agent was told to read.
var dreamReads atomic.Int32

// beginDreamRead opens a Dream read window. The returned function closes it.
func beginDreamRead() func() {
	dreamReads.Add(1)
	return func() { dreamReads.Add(-1) }
}

func pruneJournalLocked(workspaceDir string) {
	if dreamReads.Load() > 0 {
		// A Dream prompt names physical lines; trimming now would move the range the agent reads.
		return
	}
	entries, err := readJournalLocked(workspaceDir)
	if err != nil {
		slog.Warn("chief: journal retention skipped", "err", err)
		return
	}
	if len(entries) <= journalRetainedEntries {
		return
	}
	dream, err := ReadDreamCursor(workspaceDir)
	if err != nil {
		slog.Warn("chief: journal retention skipped", "err", err)
		return
	}
	firstUnprocessed := len(entries)
	for i, entry := range entries {
		if entry.Cursor > dream {
			firstUnprocessed = i
			break
		}
	}
	firstUndelivered := len(entries)
	floor, hasDeliveryFloor, err := checkpointDeliveryFloor(workspaceDir)
	if err != nil {
		slog.Warn("chief: journal retention skipped", "err", err)
		return
	}
	if hasDeliveryFloor {
		for i, entry := range entries {
			if entry.Cursor > floor {
				firstUndelivered = i
				break
			}
		}
	}
	keepFrom := min(len(entries)-journalRetainedEntries, firstUnprocessed, firstUndelivered)
	if keepFrom <= 0 {
		return
	}
	var buf bytes.Buffer
	for _, entry := range entries[keepFrom:] {
		line, err := json.Marshal(entry)
		if err != nil {
			slog.Warn("chief: journal retention skipped", "err", err)
			return
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := AtomicWriteFile(JournalPath(workspaceDir), buf.Bytes(), 0o644); err != nil {
		slog.Warn("chief: journal retention failed", "err", err)
	}
}

// NextCursor is the cursor the next checkpoint will take.
func NextCursor(workspaceDir string) (int, error) {
	journalMu.Lock()
	defer journalMu.Unlock()
	return nextCursorLocked(workspaceDir)
}

func nextCursorLocked(workspaceDir string) (int, error) {
	// The cursor file already holds the next cursor; the journal is the safety net for a lost
	// or stale cursor file.
	next := 1
	if raw, err := os.ReadFile(CursorPath(workspaceDir)); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n > next {
			next = n
		}
	}
	entries, err := readJournalLocked(workspaceDir)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if entry.Cursor+1 > next {
			next = entry.Cursor + 1
		}
	}
	return next, nil
}

func writeCursorFile(workspaceDir string, cursor int) error {
	return AtomicWriteFile(CursorPath(workspaceDir), []byte(strconv.Itoa(cursor)+"\n"), 0o644)
}

// ReadJournal returns every checkpoint in the order it was written. Malformed lines are skipped
// so one bad line cannot hide the rest of the history.
func ReadJournal(workspaceDir string) ([]JournalEntry, error) {
	journalMu.Lock()
	defer journalMu.Unlock()
	return readJournalLocked(workspaceDir)
}

func readJournalLocked(workspaceDir string) ([]JournalEntry, error) {
	f, err := os.Open(JournalPath(workspaceDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []JournalEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry JournalEntry
		if err := json.Unmarshal([]byte(line), &entry); err == nil {
			entry.Line = lineNo
			entries = append(entries, entry)
		}
	}
	return entries, scanner.Err()
}

// ReadJournalSinceCursor returns the checkpoints Dream has not processed yet.
func ReadJournalSinceCursor(workspaceDir string, since int) ([]JournalEntry, error) {
	entries, err := ReadJournal(workspaceDir)
	if err != nil {
		return nil, err
	}
	var pending []JournalEntry
	for _, entry := range entries {
		if entry.Cursor > since {
			pending = append(pending, entry)
		}
	}
	return pending, nil
}

// ReadDreamCursor is the last cursor Dream processed; zero when Dream has never run.
func ReadDreamCursor(workspaceDir string) (int, error) {
	raw, err := os.ReadFile(DreamCursorPath(workspaceDir))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 {
		return 0, nil
	}
	return n, nil
}

// SaveDreamCursor records the last cursor Dream processed. It never touches the cursor that
// hands out new checkpoints.
func SaveDreamCursor(workspaceDir string, cursor int) error {
	if err := os.MkdirAll(filepath.Dir(DreamCursorPath(workspaceDir)), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(DreamCursorPath(workspaceDir), []byte(strconv.Itoa(cursor)+"\n"), 0o644)
}
