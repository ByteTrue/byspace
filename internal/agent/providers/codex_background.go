package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ManageBackgroundTerminal uses native thread/terminal inventory, never tool-output text or
// thread/backgroundTerminals/clean (which would also kill unrelated terminals).
func (s *CodexSession) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	s.backgroundMu.Lock()
	defer s.backgroundMu.Unlock()
	root, threads, err := s.backgroundOwners()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	revision, active := s.turnCounter, s.nativeTurnID
	s.mu.Unlock()
	checkCurrent := func() error {
		if err := s.checkBackgroundOwners(root, threads); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if revision != s.turnCounter || active != s.nativeTurnID {
			return fmt.Errorf("Codex turn changed while reading background terminals")
		}
		return nil
	}
	tasks, err := s.codexBackgroundTasks(ctx, root, threads)
	if err == nil {
		err = checkCurrent()
	}
	if err != nil {
		return nil, err
	}
	if taskID == "" {
		return tasks, nil
	}
	var selected *sdk.BackgroundTask
	for i := range tasks {
		if tasks[i].ID == taskID && tasks[i].CanStop {
			selected = &tasks[i]
			break
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("Codex background terminal is no longer available")
	}
	var native [2]string
	if json.Unmarshal([]byte(selected.ID), &native) != nil {
		return nil, fmt.Errorf("invalid native terminal identity")
	}
	if err := checkCurrent(); err != nil {
		return nil, err
	}
	result, err := s.rpcCall(ctx, "thread/backgroundTerminals/terminate", map[string]any{"threadId": native[0], "processId": native[1]})
	if err != nil {
		return nil, err
	}
	if terminated, ok := result["terminated"].(bool); !ok || !terminated {
		return nil, fmt.Errorf("Codex background terminal was not terminated")
	}
	tasks, err = s.codexBackgroundTasks(ctx, root, threads)
	if err == nil {
		err = checkCurrent()
	}
	if err != nil {
		return nil, err
	}
	for _, task := range tasks {
		if task.ID == taskID {
			return nil, fmt.Errorf("Codex background terminal is still running")
		}
	}
	return tasks, nil
}

func (s *CodexSession) backgroundOwners() (string, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.terminalErr != nil || strings.TrimSpace(s.threadID) == "" {
		return "", nil, fmt.Errorf("Codex session is unavailable")
	}
	threads := []string{s.threadID}
	for id := range s.subagents {
		if id != s.threadID && strings.TrimSpace(id) != "" {
			threads = append(threads, id)
		}
	}
	sort.Strings(threads)
	return s.threadID, threads, nil
}

func (s *CodexSession) checkBackgroundOwners(root string, threads []string) error {
	currentRoot, currentThreads, err := s.backgroundOwners()
	if err != nil {
		return err
	}
	if root != currentRoot || !slices.Equal(threads, currentThreads) {
		return fmt.Errorf("Codex background terminal session changed")
	}
	return nil
}

func (s *CodexSession) codexBackgroundTasks(ctx context.Context, root string, threads []string) ([]sdk.BackgroundTask, error) {
	tasks := []sdk.BackgroundTask{}
	for _, threadID := range threads {
		// A shell is registered before its foreground command/turn finishes. Read the native
		// turns too, so an in-progress tool is never presented as stoppable background work.
		response, err := s.rpcCall(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": true})
		if err != nil {
			return nil, err
		}
		thread, ok := response["thread"].(map[string]any)
		if !ok || thread["id"] != threadID {
			return nil, fmt.Errorf("Codex thread inventory is incomplete")
		}
		turns, ok := thread["turns"].([]any)
		if !ok {
			return nil, fmt.Errorf("Codex turn inventory is incomplete")
		}
		foreground := map[string]bool{}
		foregroundItems := map[string]bool{}
		for _, raw := range turns {
			turn, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("Codex turn inventory is invalid")
			}
			switch turn["status"] {
			case "completed", "failed", "interrupted":
				continue
			}
			items, ok := turn["items"].([]any)
			if !ok {
				return nil, fmt.Errorf("Codex active turn inventory is incomplete")
			}
			for _, raw := range items {
				item, ok := raw.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("Codex active item inventory is invalid")
				}
				if processID, _ := item["processId"].(string); processID != "" {
					foreground[processID] = true
				}
				if itemID, _ := item["id"].(string); itemID != "" {
					foregroundItems[itemID] = true
				}
			}
		}
		cursors := map[string]bool{}
		processes := map[string]bool{}
		cursor := ""
		for page := 0; ; page++ {
			if page >= 100 {
				return nil, fmt.Errorf("Codex terminal inventory exceeded page limit")
			}
			params := map[string]any{"threadId": threadID}
			if cursor != "" {
				params["cursor"] = cursor
			}
			response, err = s.rpcCall(ctx, "thread/backgroundTerminals/list", params)
			if err != nil {
				return nil, err
			}
			rows, ok := response["data"].([]any)
			next, present := response["nextCursor"]
			if !ok || !present {
				return nil, fmt.Errorf("Codex terminal inventory is incomplete")
			}
			for _, raw := range rows {
				row, ok := raw.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("Codex terminal inventory is invalid")
				}
				processID, ok := row["processId"].(string)
				command, commandOK := row["command"].(string)
				if !ok || strings.TrimSpace(processID) == "" || !commandOK || processes[processID] {
					return nil, fmt.Errorf("Codex terminal identity is invalid")
				}
				processes[processID] = true
				itemID, _ := row["itemId"].(string)
				if foreground[processID] || foregroundItems[itemID] {
					continue
				}
				id, _ := json.Marshal([2]string{threadID, processID})
				tasks = append(tasks, sdk.BackgroundTask{ID: string(id), Command: command, Kind: "shell", Status: "running", CanStop: true, NativeSessionID: threadID})
			}
			if next == nil {
				break
			}
			nextCursor, ok := next.(string)
			if !ok || strings.TrimSpace(nextCursor) == "" || cursors[nextCursor] {
				return nil, fmt.Errorf("Codex terminal cursor is invalid")
			}
			cursors[nextCursor] = true
			cursor = nextCursor
		}
	}
	if err := s.checkBackgroundOwners(root, threads); err != nil {
		return nil, err
	}
	return tasks, nil
}
