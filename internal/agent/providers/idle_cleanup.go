package providers

import (
	"context"
	"fmt"
)

// CanStopRuntime is deliberately conservative: a provider must prove that its native runtime has
// no foreground turn or pending work before the daemon can release it.
func (s *ClaudeSession) CanStopRuntime(context.Context) (bool, error) {
	s.mu.Lock()
	proc := s.proc
	if proc == nil || s.status != "idle" || s.activeTurnID != "" || len(s.pendingPermissions) != 0 || !s.backgroundTasksKnown {
		s.mu.Unlock()
		return false, nil
	}
	for _, task := range s.backgroundTasks {
		if task.Status != "completed" && task.Status != "failed" && task.Status != "canceled" {
			s.mu.Unlock()
			return false, nil
		}
	}
	for _, child := range s.subagents {
		if child.Status != "completed" && child.Status != "failed" && child.Status != "canceled" {
			s.mu.Unlock()
			return false, nil
		}
	}
	s.mu.Unlock()
	select {
	case <-proc.Done():
		return false, fmt.Errorf("Claude process is disconnected")
	default:
		return true, nil
	}
}

func (s *CodexSession) CanStopRuntime(ctx context.Context) (bool, error) {
	s.mu.Lock()
	if s.closed || s.terminalErr != nil {
		s.mu.Unlock()
		return false, fmt.Errorf("Codex app-server is disconnected")
	}
	if s.threadID == "" || (s.status != "idle" && s.status != "running") || s.status == "running" || s.activeTurnID != "" || s.nativeTurnID != "" || len(s.pendingPermissions) != 0 || len(s.pending) != 0 {
		s.mu.Unlock()
		return false, nil
	}
	threadID := s.threadID
	for _, processes := range s.terminalProcesses {
		for _, terminated := range processes {
			if !terminated {
				s.mu.Unlock()
				return false, nil
			}
		}
	}
	s.mu.Unlock()

	// The local turn ledger can lag app-server notifications. Read the native thread and require a
	// complete terminal turn inventory before trusting an idle snapshot.
	response, err := s.rpcCall(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": true})
	if err != nil {
		return false, err
	}
	thread, ok := response["thread"].(map[string]any)
	if !ok || thread["id"] != threadID {
		return false, fmt.Errorf("Codex thread inventory is incomplete")
	}
	turns, ok := thread["turns"].([]any)
	if !ok {
		return false, fmt.Errorf("Codex turn inventory is incomplete")
	}
	for _, raw := range turns {
		turn, ok := raw.(map[string]any)
		if !ok {
			return false, nil
		}
		status, _ := turn["status"].(string)
		if status != "completed" && status != "failed" && status != "interrupted" {
			return false, nil
		}
	}
	// A completed command can leave a live native terminal, including one on a loaded
	// child thread. The turn ledger alone cannot authorize destroying its app-server.
	loaded, err := s.rpcCall(ctx, "thread/loaded/list", map[string]any{})
	if err != nil {
		return false, err
	}
	ids, ok := loaded["data"].([]any)
	if !ok {
		return false, fmt.Errorf("Codex loaded-thread inventory is incomplete")
	}
	threads := map[string]bool{threadID: true}
	for _, raw := range ids {
		id, ok := raw.(string)
		if !ok || id == "" {
			return false, fmt.Errorf("Codex loaded-thread identity is invalid")
		}
		threads[id] = true
	}
	for id := range threads {
		inventory, err := s.rpcCall(ctx, "thread/backgroundTerminals/list", map[string]any{"threadId": id})
		if err != nil {
			return false, err
		}
		rows, ok := inventory["data"].([]any)
		cursor, hasCursor := inventory["nextCursor"]
		if !ok || !hasCursor || cursor != nil {
			return false, fmt.Errorf("Codex terminal inventory is incomplete")
		}
		if len(rows) != 0 {
			return false, nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.threadID != threadID || s.status != "idle" || s.activeTurnID != "" || s.nativeTurnID != "" || len(s.pendingPermissions) != 0 || len(s.pending) != 0 {
		return false, nil
	}
	for _, processes := range s.terminalProcesses {
		for _, terminated := range processes {
			if !terminated {
				return false, nil
			}
		}
	}
	return true, nil
}
