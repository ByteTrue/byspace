package chief

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// NothingCheckpoint is what the archiver answers when nothing in the conversation qualifies for
// a checkpoint. It is not a record: nothing is written to the journal.
const NothingCheckpoint = "(nothing)"

// TranscriptMessage is one thing that was said, as it appears in the provider timeline. Only
// user and assistant text reaches the archiver; tool calls and reasoning are not "what was said".
type TranscriptMessage struct {
	Seq  int
	Role string
	Text string
	// The original provider coordinates are needed only to read pre-text positions.
	TimelineSeq int
	Timestamp   string
}

// ArchiverRunnerFunc runs one tool-less archiver turn and returns its raw answer.
type ArchiverRunnerFunc func(prompt string) (string, error)

// Archiver turns what was said since the last checkpoint into one journal record.
type Archiver struct {
	// LegacyBefore limits old stream positions to messages from before the
	// upgrade. Pending recovery and other sessions can rewrite the shared file.
	LegacyBefore time.Time
	workspaceDir string
	runner       ArchiverRunnerFunc
	now          func() time.Time
	// savePosition persists one position-file write; tests replace it to fail a write.
	savePosition func(positionKey string, position, cursor int, committed bool) error
	mu           sync.Mutex
}

// NewArchiver builds an archiver writing into the workspace's journal.
func NewArchiver(workspaceDir string, runner ArchiverRunnerFunc) *Archiver {
	return &Archiver{workspaceDir: workspaceDir, runner: runner, now: time.Now}
}

// ArchivePositionPath remembers, per provider timeline, the last timeline sequence the archiver
// has consumed. It is a position inside a conversation, not a journal cursor.
func ArchivePositionPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", ".archive_position.json")
}

// Archive writes one checkpoint for everything said since the archived position. It returns the
// checkpoint text, or "" when there was nothing to keep: nothing new was said, or the archiver
// answered NothingCheckpoint. The position only moves on a successful archive.
func (a *Archiver) Archive(positionKey, sessionKey string, timeline []TranscriptMessage) (string, error) {
	if a == nil || a.runner == nil {
		return "", errors.New("chief: archiver has no runner")
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	positionKey, pending := a.pendingLocked(positionKey, timeline)
	if len(pending) == 0 {
		return "", nil
	}
	raw, err := a.runner(buildArchivePrompt(pending))
	if err != nil {
		return "", err
	}
	checkpoint := strings.TrimSpace(raw)
	if checkpoint == "" {
		return "", errors.New("chief: archiver returned an empty checkpoint")
	}
	// Journal clipping would discard part of the checkpoint while consuming all its input.
	if utf8.RuneCountInString(checkpoint) > journalEntryMaxChars {
		return "", fmt.Errorf("chief: checkpoint exceeds the journal limit of %d characters", journalEntryMaxChars)
	}
	position := pending[len(pending)-1].Seq
	cursor := 0
	if checkpoint != NothingCheckpoint {
		cursor, err = a.appendCheckpoint(positionKey, sessionKey, checkpoint, position)
		if err != nil {
			return "", err
		}
	}
	if err := a.writePosition(positionKey, position, cursor, true); err != nil {
		return "", err
	}
	if checkpoint == NothingCheckpoint {
		return "", nil
	}
	return checkpoint, nil
}

// archiveLocks serializes the archives of one timeline. /new, a compaction end and /compact can
// all archive the same session at once, and each of them has to start from what the previous one
// left behind. An entry lives only while somebody holds its lock or waits for it.
type archiveLockEntry struct {
	mu   sync.Mutex
	refs int // guarded by archiveLocksMu
}

var (
	archiveLocks   = map[string]*archiveLockEntry{}
	archiveLocksMu sync.Mutex
)

// lockArchive takes the archive lock of one timeline and returns the function that releases it.
func lockArchive(workspaceDir, positionKey string) func() {
	key := ExpandPath(workspaceDir) + "\x00" + positionKey

	archiveLocksMu.Lock()
	entry := archiveLocks[key]
	if entry == nil {
		entry = &archiveLockEntry{}
		archiveLocks[key] = entry
	}
	entry.refs++
	archiveLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()

		archiveLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(archiveLocks, key)
		}
		archiveLocksMu.Unlock()
	}
}

// ArchiveLive archives a session whose timeline is still growing. The timeline is read inside the
// per-session lock, so an archive that waits for another one sees what that one archived instead
// of a snapshot taken before it.
func (a *Archiver) ArchiveLive(positionKey, sessionKey string, timeline func() []TranscriptMessage) (string, error) {
	if timeline == nil {
		return "", errors.New("chief: archiver has no timeline")
	}
	release := lockArchive(a.workspaceDir, positionKey)
	defer release()
	return a.Archive(positionKey, sessionKey, timeline())
}

// appendCheckpoint journals one checkpoint for the timeline position it covers. The position is
// written as pending first, under the journal lock, so the cursor the checkpoint takes and the
// cursor the position file remembers can never disagree.
func (a *Archiver) appendCheckpoint(positionKey, sessionKey, checkpoint string, position int) (int, error) {
	journalMu.Lock()
	defer journalMu.Unlock()

	cursor, err := nextCursorLocked(a.workspaceDir)
	if err != nil {
		return 0, err
	}
	if err := a.savePositionLocked(positionKey, position, cursor, false); err != nil {
		return 0, err
	}
	if err := appendCheckpointLocked(a.workspaceDir, sessionKey, checkpoint, a.now(), cursor); err != nil {
		return 0, err
	}
	return cursor, nil
}

func (a *Archiver) writePosition(positionKey string, position, cursor int, committed bool) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	return a.savePositionLocked(positionKey, position, cursor, committed)
}

func (a *Archiver) savePositionLocked(positionKey string, position, cursor int, committed bool) error {
	if a.savePosition != nil {
		return a.savePosition(positionKey, position, cursor, committed)
	}
	return saveArchivePositionLocked(a.workspaceDir, positionKey, position, cursor, committed)
}

// Pending is what the next archive would send: the user and assistant text after the archived
// position.
func (a *Archiver) Pending(positionKey string, timeline []TranscriptMessage) []TranscriptMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, pending := a.pendingLocked(positionKey, timeline)
	return pending
}

func (a *Archiver) pendingLocked(positionKey string, timeline []TranscriptMessage) (string, []TranscriptMessage) {
	positions := readArchivePositions(a.workspaceDir)
	position := positions[positionKey]
	if len(timeline) > 0 && timeline[0].TimelineSeq > 0 {
		// Old keys count stream events. Keep them intact, and commit text positions
		// separately so a failed first archive still retries from the old boundary.
		positionKey = "text:" + positionKey
		if count, ok := positions[positionKey]; ok {
			position = count
		} else if position > 0 {
			position = a.legacyTextPosition(position, timeline)
		}
	}
	maxSeq := 0
	for _, message := range timeline {
		if message.Seq > maxSeq {
			maxSeq = message.Seq
		}
	}
	// A timeline that no longer reaches the stored position is a different conversation (the
	// provider was reset or rewound): archive it from the start instead of skipping its opening.
	resume := position > 0 && maxSeq >= position

	var pending []TranscriptMessage
	for _, message := range timeline {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		text := strings.TrimSpace(message.Text)
		if text == "" {
			continue
		}
		if resume && message.Seq <= position {
			continue
		}
		pending = append(pending, TranscriptMessage{Seq: message.Seq, Role: role, Text: text})
	}
	return positionKey, pending
}

// Pi renumbers the restored rows, so even a new turn can fall below an old
// stream sequence. The position file's last write is an upper bound on when
// any covered message could have been sent, even for a (nothing) checkpoint.
func (a *Archiver) legacyTextPosition(seq int, timeline []TranscriptMessage) int {
	info, err := os.Stat(ArchivePositionPath(a.workspaceDir))
	if err != nil {
		return 0
	}
	cutoff := info.ModTime()
	if !a.LegacyBefore.IsZero() && a.LegacyBefore.Before(cutoff) {
		cutoff = a.LegacyBefore
	}
	position := 0
	for _, message := range timeline {
		at, _ := time.Parse(time.RFC3339Nano, message.Timestamp)
		if message.TimelineSeq > seq || at.After(cutoff) {
			break
		}
		position = message.Seq
	}
	return position
}

func buildArchivePrompt(messages []TranscriptMessage) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(MustReadEmbeddedTemplate("agent/consolidator_archive.md"), "\n"))
	b.WriteString("\n\n## Conversation\n\n")
	for _, message := range messages {
		label := "User"
		if message.Role == "assistant" {
			label = "Assistant"
		}
		fmt.Fprintf(&b, "[%s] %s\n", label, message.Text)
	}
	return b.String()
}

// pendingArchivePosition is a position whose checkpoint may or may not have reached the
// journal: it is written before the append and committed after it.
type pendingArchivePosition struct {
	Position int `json:"position"`
	Cursor   int `json:"cursor"`
}

type archivePositionFile struct {
	Committed map[string]int                    `json:"committed,omitempty"`
	Pending   map[string]pendingArchivePosition `json:"pending,omitempty"`
}

// readArchivePositionFile reads the file as it is. A flat key-to-position object is the format
// written before positions carried a pending cursor, and still loads as committed.
func readArchivePositionFile(workspaceDir string) (map[string]int, map[string]pendingArchivePosition) {
	positions := map[string]int{}
	pending := map[string]pendingArchivePosition{}
	raw, err := os.ReadFile(ArchivePositionPath(workspaceDir))
	if err != nil {
		return positions, pending
	}
	var file archivePositionFile
	if err := json.Unmarshal(raw, &file); err == nil && (file.Committed != nil || file.Pending != nil) {
		for key, position := range file.Committed {
			positions[key] = position
		}
		for key, record := range file.Pending {
			if record.Position > 0 && record.Cursor > 0 {
				pending[key] = record
			}
		}
		return positions, pending
	}
	var legacy map[string]int
	if err := json.Unmarshal(raw, &legacy); err == nil {
		for key, position := range legacy {
			positions[key] = position
		}
	}
	return positions, pending
}

// archivePositionWrites counts the daemon's own writes to the archive position file, so a Dream
// run that checks the workspace afterwards can tell the archiver's work from the run's.
var archivePositionWrites atomic.Int64

func writeArchivePositionFile(workspaceDir string, positions map[string]int, pending map[string]pendingArchivePosition) error {
	archivePositionWrites.Add(1)
	data, err := json.Marshal(archivePositionFile{Committed: positions, Pending: pending})
	if err != nil {
		return err
	}
	path := ArchivePositionPath(workspaceDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(path, append(data, '\n'), 0o644)
}

// saveArchivePositionLocked records one position. A pending write remembers the cursor the
// checkpoint is about to take; a committed write makes the position final and clears the
// pending record.
func saveArchivePositionLocked(workspaceDir, positionKey string, position, cursor int, committed bool) error {
	positions, pending := readArchivePositionFile(workspaceDir)
	if committed {
		positions[positionKey] = position
		delete(pending, positionKey)
	} else {
		pending[positionKey] = pendingArchivePosition{Position: position, Cursor: cursor}
	}
	return writeArchivePositionFile(workspaceDir, positions, pending)
}

// readArchivePositions returns the position every timeline is archived up to. A pending position
// whose checkpoint is in the journal is promoted: the checkpoint was appended and only its
// commit write failed, so the next archive must not append it again. A pending position whose
// checkpoint is missing never happened, and the committed position stands.
func readArchivePositions(workspaceDir string) map[string]int {
	journalMu.Lock()
	defer journalMu.Unlock()

	positions, pending := readArchivePositionFile(workspaceDir)
	if len(pending) == 0 {
		return positions
	}
	entries, err := readJournalLocked(workspaceDir)
	if err != nil {
		return positions
	}
	journalled := make(map[int]bool, len(entries))
	for _, entry := range entries {
		journalled[entry.Cursor] = true
	}
	for key, record := range pending {
		if journalled[record.Cursor] {
			positions[key] = record.Position
		}
		delete(pending, key)
	}
	if err := writeArchivePositionFile(workspaceDir, positions, pending); err != nil {
		slog.Warn("chief: archive position recovery not persisted", "err", err)
	}
	return positions
}
