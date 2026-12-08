package chief

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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
}

// ArchiverRunnerFunc runs one tool-less archiver turn and returns its raw answer.
type ArchiverRunnerFunc func(prompt string) (string, error)

// Archiver turns what was said since the last checkpoint into one journal record.
type Archiver struct {
	workspaceDir string
	runner       ArchiverRunnerFunc
	now          func() time.Time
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

	pending := a.pendingLocked(positionKey, timeline)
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
	position := pending[len(pending)-1].Seq
	if checkpoint != NothingCheckpoint {
		if _, err := AppendCheckpoint(a.workspaceDir, sessionKey, checkpoint, a.now()); err != nil {
			return "", err
		}
	}
	if err := saveArchivePosition(a.workspaceDir, positionKey, position); err != nil {
		return "", err
	}
	if checkpoint == NothingCheckpoint {
		return "", nil
	}
	return checkpoint, nil
}

// Pending is what the next archive would send: the user and assistant text after the archived
// position.
func (a *Archiver) Pending(positionKey string, timeline []TranscriptMessage) []TranscriptMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingLocked(positionKey, timeline)
}

func (a *Archiver) pendingLocked(positionKey string, timeline []TranscriptMessage) []TranscriptMessage {
	position := readArchivePositions(a.workspaceDir)[positionKey]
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
	return pending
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

func readArchivePositions(workspaceDir string) map[string]int {
	positions := map[string]int{}
	raw, err := os.ReadFile(ArchivePositionPath(workspaceDir))
	if err != nil {
		return positions
	}
	if err := json.Unmarshal(raw, &positions); err != nil {
		return map[string]int{}
	}
	return positions
}

func saveArchivePosition(workspaceDir, positionKey string, position int) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	positions := readArchivePositions(workspaceDir)
	positions[positionKey] = position
	data, err := json.Marshal(positions)
	if err != nil {
		return err
	}
	path := ArchivePositionPath(workspaceDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(path, append(data, '\n'), 0o644)
}
