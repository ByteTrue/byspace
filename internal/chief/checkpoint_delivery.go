package chief

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const checkpointDeliveryPathName = ".checkpoint_delivery.json"

var checkpointDeliveryMu sync.Mutex
var checkpointDeliveryWriteCounts = struct {
	sync.Mutex
	byWorkspace map[string]uint64
}{byWorkspace: make(map[string]uint64)}

type checkpointDeliveryState struct {
	Cursors map[string]int `json:"cursors"`
}

// CheckpointDeliveryPath stores the last journal cursor delivered to each persistent Chief session.
func CheckpointDeliveryPath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "memory", checkpointDeliveryPathName)
}

// InitializeCheckpointDelivery registers a persistent session at cursor zero before new checkpoints
// are archived, so journal retention can preserve entries the session has not received yet.
func InitializeCheckpointDelivery(workspaceDir, sessionID string) error {
	if sessionID == "" {
		return fmt.Errorf("chief: checkpoint delivery requires a session id")
	}
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()
	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return err
	}
	if _, exists := state.Cursors[sessionID]; exists {
		return nil
	}
	state.Cursors[sessionID] = 0
	return writeCheckpointDeliveryState(workspaceDir, state)
}

// UndeliveredCheckpoints returns journal entries not yet delivered to one Chief session and their
// highest cursor. The cursor advances only after the provider starts the corresponding turn.
func UndeliveredCheckpoints(workspaceDir, sessionID string) ([]JournalEntry, int, error) {
	if sessionID == "" {
		return nil, 0, fmt.Errorf("chief: checkpoint delivery requires a session id")
	}
	entries, err := ReadJournal(workspaceDir)
	if err != nil {
		return nil, 0, err
	}
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()
	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return nil, 0, err
	}
	cursor, exists := state.Cursors[sessionID]
	if !exists {
		state.Cursors[sessionID] = 0
		if err := writeCheckpointDeliveryState(workspaceDir, state); err != nil {
			return nil, 0, err
		}
	}
	var pending []JournalEntry
	highest := cursor
	for _, entry := range entries {
		if entry.Cursor > cursor {
			pending = append(pending, entry)
			if entry.Cursor > highest {
				highest = entry.Cursor
			}
		}
	}
	return pending, highest, nil
}

// AcknowledgeCheckpoints advances a session's cursor after the provider reports a started turn.
func AcknowledgeCheckpoints(workspaceDir, sessionID string, cursor int) error {
	if sessionID == "" || cursor < 0 {
		return fmt.Errorf("chief: invalid checkpoint delivery acknowledgement")
	}
	entries, err := ReadJournal(workspaceDir)
	if err != nil {
		return err
	}
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()
	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return err
	}
	if cursor <= state.Cursors[sessionID] {
		return nil
	}
	present := false
	for _, entry := range entries {
		if entry.Cursor == cursor {
			present = true
			break
		}
	}
	if !present {
		return fmt.Errorf("chief: checkpoint delivery acknowledgement cursor %d is not in the journal", cursor)
	}
	state.Cursors[sessionID] = cursor
	return writeCheckpointDeliveryState(workspaceDir, state)
}

// ResetCheckpointDelivery makes all retained checkpoints pending for a replacement provider session.
func ResetCheckpointDelivery(workspaceDir, sessionID string) error {
	if sessionID == "" {
		return fmt.Errorf("chief: checkpoint delivery reset requires a session id")
	}
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()

	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return err
	}
	if _, exists := state.Cursors[sessionID]; !exists {
		return nil
	}
	delete(state.Cursors, sessionID)
	return writeCheckpointDeliveryState(workspaceDir, state)
}

// RetainCheckpointDeliverySessions drops cursors for sessions that are no longer active. A deleted
// session must not hold journal retention back indefinitely.
func RetainCheckpointDeliverySessions(workspaceDir string, sessionIDs []string) error {
	active := make(map[string]bool, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		if sessionID != "" {
			active[sessionID] = true
		}
	}
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()
	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return err
	}
	changed := false
	for sessionID := range state.Cursors {
		if !active[sessionID] {
			delete(state.Cursors, sessionID)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeCheckpointDeliveryState(workspaceDir, state)
}

func checkpointDeliveryFloor(workspaceDir string) (int, bool, error) {
	checkpointDeliveryMu.Lock()
	defer checkpointDeliveryMu.Unlock()
	state, err := readCheckpointDeliveryState(workspaceDir)
	if err != nil {
		return 0, false, err
	}
	floor, found := 0, false
	for _, cursor := range state.Cursors {
		if !found || cursor < floor {
			floor = cursor
			found = true
		}
	}
	return floor, found, nil
}

func checkpointDeliveryWriteCount(workspaceDir string) uint64 {
	key := ExpandPath(workspaceDir)
	checkpointDeliveryWriteCounts.Lock()
	defer checkpointDeliveryWriteCounts.Unlock()
	return checkpointDeliveryWriteCounts.byWorkspace[key]
}

func noteCheckpointDeliveryWrite(workspaceDir string) {
	key := ExpandPath(workspaceDir)
	checkpointDeliveryWriteCounts.Lock()
	checkpointDeliveryWriteCounts.byWorkspace[key]++
	checkpointDeliveryWriteCounts.Unlock()
}

func readCheckpointDeliveryState(workspaceDir string) (checkpointDeliveryState, error) {
	state := checkpointDeliveryState{Cursors: make(map[string]int)}
	raw, err := os.ReadFile(CheckpointDeliveryPath(workspaceDir))
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return checkpointDeliveryState{}, err
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return checkpointDeliveryState{}, fmt.Errorf("chief: read checkpoint delivery state: %w", err)
	}
	if state.Cursors == nil {
		return checkpointDeliveryState{}, fmt.Errorf("chief: checkpoint delivery state has no cursors")
	}
	for sessionID, cursor := range state.Cursors {
		if sessionID == "" || cursor < 0 {
			return checkpointDeliveryState{}, fmt.Errorf("chief: checkpoint delivery state is invalid")
		}
	}
	return state, nil
}

func writeCheckpointDeliveryState(workspaceDir string, state checkpointDeliveryState) error {
	if err := os.MkdirAll(filepath.Dir(CheckpointDeliveryPath(workspaceDir)), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	err = AtomicWriteFile(CheckpointDeliveryPath(workspaceDir), append(raw, '\n'), 0o644)
	if err == nil {
		noteCheckpointDeliveryWrite(workspaceDir)
	}
	return err
}
