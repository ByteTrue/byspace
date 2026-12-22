package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// BackgroundTerminalTask retains the existing extension API name.
type BackgroundTerminalTask = sdk.BackgroundTask

func normalizeBackgroundTerminalStatus(status string) string {
	switch status {
	case "running", "exited", "failed", "timed_out", "killed":
		return status
	default:
		return "running"
	}
}

func cloneBackgroundTerminalTasks(src []BackgroundTerminalTask) []BackgroundTerminalTask {
	if src == nil {
		return nil
	}
	out := make([]BackgroundTerminalTask, len(src))
	copy(out, src)
	return out
}

func (s *Session) applyBackgroundTerminalStatusLocked(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		s.backgroundChecked = true
		s.backgroundTasks = []BackgroundTerminalTask{}
		return
	}
	var tasks []BackgroundTerminalTask
	if err := json.Unmarshal([]byte(trimmed), &tasks); err != nil {
		return
	}
	for i := range tasks {
		// The extension's slash command is carried by the prompt RPC, not a structured
		// job-control channel. Preserve its inventory, but never advertise a stop that
		// could become model input after extension replacement or unload.
		tasks[i].Status = normalizeBackgroundTerminalStatus(tasks[i].Status)
		tasks[i].CanStop = false
	}
	if tasks == nil {
		tasks = []BackgroundTerminalTask{}
	}
	s.backgroundChecked = true
	s.backgroundTasks = tasks
}

// ManageBackgroundTerminal lists the active Pi session's tasks. The legacy method name
// is shared by all native providers; this extension has no structured stop capability.
//
// The extension publishes its roster through setStatus("background-terminal", json).
// Its prompt-based slash command is intentionally not used for job control.
func (s *Session) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]BackgroundTerminalTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	taskID = strings.TrimSpace(taskID)
	s.mu.Lock()
	closed := s.status == "closed"
	s.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("Pi session is closed")
	}
	if taskID != "" {
		return nil, fmt.Errorf("this Pi extension has no structured background-job stop capability")
	}
	s.mu.Lock()
	checked := s.backgroundChecked
	tasks := cloneBackgroundTerminalTasks(s.backgroundTasks)
	s.mu.Unlock()
	if checked {
		return tasks, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := s.proc.Request(probeCtx, map[string]any{"type": "get_commands"}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == "closed" {
		return nil, fmt.Errorf("Pi session is closed")
	}
	s.backgroundChecked = true
	return cloneBackgroundTerminalTasks(s.backgroundTasks), nil
}
