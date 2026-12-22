package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ManageBackgroundTerminal reads OpenCode's native v2 shell roster. OpenCode v1 has no shell API.
func (s *OpenCodeSession) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	s.mu.Lock()
	owner := s.sessionID
	closed := s.closed
	s.mu.Unlock()
	if s.version != 2 {
		if taskID != "" {
			return nil, fmt.Errorf("OpenCode v1 has no native background-shell stop capability")
		}
		return nil, nil
	}
	if closed || strings.TrimSpace(owner) == "" {
		return nil, fmt.Errorf("OpenCode session is unavailable")
	}
	tasks, err := s.listOpenCodeBackgroundTasks(ctx, owner)
	if err != nil {
		return nil, err
	}
	if taskID != "" {
		owned := false
		for _, task := range tasks {
			if task.ID == taskID && task.CanStop && task.Status == "running" {
				owned = true
				break
			}
		}
		if !owned {
			return nil, fmt.Errorf("OpenCode background shell %s is not running in this session", taskID)
		}
		if err := s.checkOpenCodeBackgroundOwner(owner); err != nil {
			return nil, err
		}
		path := "/api/shell/" + url.PathEscape(taskID) + "?directory=" + url.QueryEscape(s.cwd)
		if err := s.requestOpenCodeV2(ctx, http.MethodDelete, path, nil); err != nil {
			return nil, err
		}
		tasks, err = s.listOpenCodeBackgroundTasks(ctx, owner)
		if err != nil {
			return nil, err
		}
	}
	if taskID != "" {
		for _, task := range tasks {
			if task.ID == taskID && task.Status == "running" {
				return nil, fmt.Errorf("OpenCode background shell %s is still running", taskID)
			}
		}
	}
	if err := s.checkOpenCodeBackgroundOwner(owner); err != nil {
		return nil, err
	}
	return tasks, nil
}

func (s *OpenCodeSession) checkOpenCodeBackgroundOwner(owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.sessionID != owner {
		return fmt.Errorf("OpenCode background-shell session changed")
	}
	return nil
}

func (s *OpenCodeSession) listOpenCodeBackgroundTasks(ctx context.Context, owner string) ([]sdk.BackgroundTask, error) {
	path := "/api/shell?directory=" + url.QueryEscape(s.cwd)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("opencode background shells: %s", resp.Status)
	}
	var payload any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	rows, ok := payload.([]any)
	if !ok {
		object, objectOK := payload.(map[string]any)
		if objectOK {
			rows, ok = object["data"].([]any)
		}
		if !ok {
			return nil, fmt.Errorf("OpenCode background-shell inventory is incomplete")
		}
	}
	seen := make(map[string]bool)
	tasks := make([]sdk.BackgroundTask, 0, len(rows))
	for _, raw := range rows {
		shell, _ := raw.(map[string]any)
		id, _ := shell["id"].(string)
		status, _ := shell["status"].(string)
		metadata, _ := shell["metadata"].(map[string]any)
		sessionID, _ := metadata["sessionID"].(string)
		if id == "" || sessionID != owner || status != "running" {
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("OpenCode background-shell identity is ambiguous")
		}
		seen[id] = true
		command, _ := shell["command"].(string)
		description, _ := metadata["description"].(string)
		if description == "" {
			description, _ = shell["description"].(string)
		}
		task := sdk.BackgroundTask{
			ID: id, Kind: "shell", Status: status, CanStop: true, NativeSessionID: owner,
			Command: command, Description: optionalBackgroundString(description),
			StartedAt: openCodeBackgroundStartedAt(shell),
		}
		if raw, present := shell["canStop"]; present {
			canStop, valid := raw.(bool)
			task.CanStop = valid && canStop
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func optionalBackgroundString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func openCodeBackgroundStartedAt(shell map[string]any) *string {
	timeFields, _ := shell["time"].(map[string]any)
	created, ok := timeFields["created"].(float64)
	if !ok || created <= 0 {
		return nil
	}
	value := time.UnixMilli(int64(created)).UTC().Format(time.RFC3339Nano)
	return &value
}
