package pi

import (
	"context"
	"encoding/json"
	"errors"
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
		tasks[i].Status = normalizeBackgroundTerminalStatus(tasks[i].Status)
	}
	if tasks == nil {
		tasks = []BackgroundTerminalTask{}
	}
	s.backgroundChecked = true
	s.backgroundTasks = tasks
}

// ManageBackgroundTerminal lists the active Pi session's tasks, optionally stopping one first.
//
// In RPC mode the background-terminal extension publishes its roster via standard
// setStatus("background-terminal", json) events on session_start and whenever tasks change, and
// stops tasks via the standard /background stop <id> extension command.
func (s *Session) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]BackgroundTerminalTask, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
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
		s.backgroundChecked = true
		tasks = cloneBackgroundTerminalTasks(s.backgroundTasks)
		s.mu.Unlock()
		return tasks, nil
	}

	s.backgroundStopMu.Lock()
	defer s.backgroundStopMu.Unlock()

	stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	s.mu.Lock()
	s.backgroundError = ""
	s.mu.Unlock()

	if _, err := s.proc.Request(stopCtx, map[string]any{
		"type":    "prompt",
		"message": "/background stop " + taskID,
	}); err != nil {
		return nil, err
	}

	s.mu.Lock()
	errMsg := s.backgroundError
	s.backgroundError = ""
	tasks := cloneBackgroundTerminalTasks(s.backgroundTasks)
	s.mu.Unlock()

	if errMsg != "" {
		return nil, errors.New(errMsg)
	}
	return tasks, nil
}
