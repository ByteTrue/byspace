package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func (s *ClaudeSession) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	closed := s.status == "closed"
	s.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("Claude session is closed")
	}
	if taskID == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return append([]sdk.BackgroundTask(nil), s.backgroundTasks...), nil
	}
	s.mu.Lock()
	var task *sdk.BackgroundTask
	for i := range s.backgroundTasks {
		if s.backgroundTasks[i].ID == taskID {
			task = &s.backgroundTasks[i]
			break
		}
	}
	if task == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("background task not found: %s", taskID)
	}
	if !task.CanStop || task.Status != "running" {
		s.mu.Unlock()
		return nil, fmt.Errorf("background task is not running: %s", taskID)
	}
	if s.backgroundStops[taskID] {
		s.mu.Unlock()
		return nil, fmt.Errorf("background task stop is already pending: %s", taskID)
	}
	if s.backgroundStops == nil {
		s.backgroundStops = make(map[string]bool)
	}
	s.backgroundStops[taskID] = true
	proc, owner := s.proc, s.sessionID
	s.mu.Unlock()
	if _, err := s.control(ctx, "stop_task", map[string]any{"task_id": taskID}); err != nil {
		s.mu.Lock()
		delete(s.backgroundStops, taskID)
		s.mu.Unlock()
		return nil, err
	}
	// The authoritative status arrives in background_tasks_changed/task_notification. Do not
	// claim a task stopped merely because the CLI accepted the control request.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != proc || s.sessionID != owner || s.status == "closed" {
		return nil, fmt.Errorf("Claude background task session changed")
	}
	return append([]sdk.BackgroundTask(nil), s.backgroundTasks...), nil
}

func (s *ClaudeSession) handleClaudeBackgroundTasksLocked(tasks []any) {
	inventory := make([]sdk.BackgroundTask, 0, len(tasks))
	for _, raw := range tasks {
		task, _ := raw.(map[string]any)
		id, _ := task["task_id"].(string)
		if id == "" {
			continue
		}
		command, _ := task["command"].(string)
		description, _ := task["description"].(string)
		kind, _ := task["task_type"].(string)
		if kind == "" {
			kind, _ = task["type"].(string)
		}
		if kind == "local_agent" || kind == "local_workflow" {
			continue // already presented by the subagent track
		}
		canStop := kind == "local_bash" || kind == "shell"
		if kind == "local_bash" {
			kind = "shell"
		}
		if kind == "" {
			kind = "other"
		}
		if capability, ok := task["canStop"].(bool); ok {
			canStop = canStop && capability
		}
		startedAt := claudeBackgroundTime(task["started_at"])
		status := claudeNativeTaskStatus(task["status"])
		if rawStatus, present := task["status"]; present && rawStatus != "running" && rawStatus != "in_progress" {
			canStop = false
		}
		inventory = append(inventory, sdk.BackgroundTask{
			ID: id, Command: command, Description: &description, Kind: kind,
			Status: status, StartedAt: &startedAt,
			CanStop: canStop && status == "running", NativeSessionID: s.sessionID,
		})
		delete(s.backgroundStops, id)
	}
	s.backgroundTasks = inventory
	s.backgroundTasksKnown = true
}

func claudeBackgroundTime(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case float64:
		if value > 1e12 {
			value /= 1000
		}
		return time.Unix(int64(value), 0).UTC().Format(time.RFC3339)
	default:
		return ""
	}
}
