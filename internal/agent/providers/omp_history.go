package providers

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func (s *OMPManagedSession) restoreOMPHistoryLocked(messages []any) {
	toolRows := make(map[string]int)
	toolArgsByID := make(map[string]any)
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		if message == nil {
			continue
		}
		role := stringValue(message["role"])
		if role == "" {
			role = stringValue(message["type"])
		}
		timestamp := ompHistoryTimestamp(message["timestamp"])
		if timestamp == "" {
			if nativeMessage, ok := message["message"].(map[string]any); ok {
				timestamp = ompHistoryTimestamp(nativeMessage["timestamp"])
			}
		}
		appendItem := func(item sdk.TimelineItem) {
			entry := s.appendLocked(item)
			if timestamp != "" {
				entry.Timestamp = timestamp
				s.timeline[len(s.timeline)-1].Timestamp = timestamp
			}
		}
		switch role {
		case "user":
			appendItem(sdk.TimelineItem{Type: "user_message", Text: sdk.StripChatHistory(ompMessageText(message["content"]))})
		case "assistant":
			if usage, ok := message["usage"].(map[string]any); ok {
				s.usage = ompUsageFromMap(usage)
			}
			blocks, _ := message["content"].([]any)
			for _, blockRaw := range blocks {
				block, _ := blockRaw.(map[string]any)
				name := stringValue(block["name"])
				id := stringValue(block["id"])
				switch stringValue(block["type"]) {
				case "text":
					appendItem(sdk.TimelineItem{Type: "assistant_message", Text: stringValue(block["text"]), MessageID: stringValue(message["responseId"])})
				case "thinking":
					appendItem(sdk.TimelineItem{Type: "reasoning", Text: stringValue(block["thinking"])})
				case "toolCall":
					item := sdk.TimelineItem{Type: "tool_call", CallID: id, Name: name, Status: "running", Detail: sdk.BuildToolCallDetail(name, block["arguments"], nil)}
					appendItem(item)
					if id != "" {
						toolRows[id] = len(s.timeline) - 1
						toolArgsByID[id] = block["arguments"]
					}
				}
			}
		case "toolResult":
			id := stringValue(message["toolCallId"])
			name := stringValue(message["toolName"])
			status := "completed"
			if failed, _ := message["isError"].(bool); failed {
				status = "failed"
			}
			if index, found := toolRows[id]; found && index >= 0 && index < len(s.timeline) {
				item := &s.timeline[index].Item
				if name == "" {
					name = item.Name
				}
				item.Name, item.Status = name, status
				item.Detail = sdk.BuildToolCallDetail(name, toolArgsByID[id], message["content"])
			} else {
				appendItem(sdk.TimelineItem{Type: "tool_call", CallID: id, Name: name, Status: status, Detail: sdk.BuildToolCallDetail(name, nil, message["content"])})
			}
		case "subagent_lifecycle":
			s.upsertOMPSubagentLocked(message, true)
		case "subagent_progress":
			s.upsertOMPSubagentLocked(message, false)
		case "compaction", "compactionSummary":
			appendItem(sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: stringValue(message["trigger"]), PreTokens: ompInt(firstOMPValue(message, "tokensBefore", "preTokens")), CompactionReason: stringValue(message["reason"])})
		case "branchSummary":
			appendItem(sdk.TimelineItem{Type: "custom_message", CustomType: "omp.branch_summary", Display: true, Content: ompMessageText(message["content"]), Details: message["details"]})
		case "todo", "todo_updated":
			if item, ok := ompTodoTimeline(firstOMPValue(message, "items", "todos", "phases")); ok {
				appendItem(item)
			}
		case "custom_message":
			if item, ok := ompCustomTimeline(message); ok {
				appendItem(item)
			}
		case "custom":
			customType := stringValue(message["customType"])
			data, _ := message["data"].(map[string]any)
			if data != nil {
				if strings.Contains(customType, "subagent_lifecycle") {
					s.upsertOMPSubagentLocked(map[string]any{"payload": data}, true)
				} else if strings.Contains(customType, "subagent_progress") {
					s.upsertOMPSubagentLocked(map[string]any{"payload": data}, false)
				} else if customType == "user_todo_edit" {
					if item, ok := ompTodoTimeline(data["phases"]); ok {
						appendItem(item)
					}
				}
			}
			if customType != "user_todo_edit" {
				if item, ok := ompCustomTimeline(map[string]any{"customType": customType, "display": message["display"], "content": message["content"], "text": message["text"], "details": message["data"]}); ok {
					appendItem(item)
				}
			}
		case "metrics", "usage":
			usage, _ := message["usage"].(map[string]any)
			if usage == nil {
				usage, _ = message["tokens"].(map[string]any)
			}
			if usage == nil {
				usage = message
			}
			s.usage = ompUsageFromMap(usage)
		}
	}
}

func firstOMPValue(values map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := values[key]; ok {
			return value
		}
	}
	return nil
}

func ompFloat(value any) float64 {
	switch value := value.(type) {
	case float64:
		return value
	case int:
		return float64(value)
	case map[string]any:
		return ompFloat(firstOMPValue(value, "total", "amount"))
	}
	return 0
}

func ompUsageFromMap(usage map[string]any) *sdk.AgentUsage {
	return &sdk.AgentUsage{InputTokens: ompInt(firstOMPValue(usage, "input", "inputTokens")), CachedInputTokens: ompInt(firstOMPValue(usage, "cacheRead", "cachedInputTokens")), OutputTokens: ompInt(firstOMPValue(usage, "output", "outputTokens")), TotalCostUSD: ompFloat(firstOMPValue(usage, "cost", "totalCostUsd"))}
}

func ompHistoryTimestamp(value any) string {
	switch value := value.(type) {
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed.UTC().Format(time.RFC3339Nano)
		}
	case float64:
		if value > 0 {
			return time.UnixMilli(int64(value)).UTC().Format(time.RFC3339Nano)
		}
	case int64:
		if value > 0 {
			return time.UnixMilli(value).UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}

func loadOMPChildTimeline(path string) ([]sdk.TimelineEntry, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	messages := make([]any, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) != nil || stringValue(record["type"]) != "message" {
			continue
		}
		message, _ := record["message"].(map[string]any)
		if message == nil {
			continue
		}
		message["timestamp"] = record["timestamp"]
		messages = append(messages, message)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return mapOMPChildMessages(messages), nil
}

func mapOMPChildMessages(messages []any) []sdk.TimelineEntry {
	rows := make([]sdk.TimelineEntry, 0)
	toolRows := map[string]int{}
	toolArgs := map[string]any{}
	appendItem := func(item sdk.TimelineItem, timestamp string) {
		seq := len(rows) + 1
		rows = append(rows, sdk.TimelineEntry{Seq: seq, SeqEnd: seq, Timestamp: timestamp, Item: item})
	}
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		if message == nil {
			continue
		}
		if stringValue(message["type"]) == "message" {
			if nested, ok := message["message"].(map[string]any); ok {
				nested["timestamp"] = message["timestamp"]
				message = nested
			}
		}
		timestamp := ompHistoryTimestamp(message["timestamp"])
		switch stringValue(message["role"]) {
		case "user":
			appendItem(sdk.TimelineItem{Type: "user_message", Text: sdk.StripChatHistory(ompMessageText(message["content"]))}, timestamp)
		case "assistant":
			blocks, _ := message["content"].([]any)
			for _, value := range blocks {
				block, _ := value.(map[string]any)
				switch stringValue(block["type"]) {
				case "text":
					appendItem(sdk.TimelineItem{Type: "assistant_message", Text: stringValue(block["text"])}, timestamp)
				case "thinking":
					appendItem(sdk.TimelineItem{Type: "reasoning", Text: stringValue(block["thinking"])}, timestamp)
				case "toolCall":
					id, name := stringValue(block["id"]), stringValue(block["name"])
					appendItem(sdk.TimelineItem{Type: "tool_call", CallID: id, Name: name, Status: "running", Detail: sdk.BuildToolCallDetail(name, block["arguments"], nil)}, timestamp)
					toolRows[id], toolArgs[id] = len(rows)-1, block["arguments"]
				}
			}
		case "toolResult":
			id := stringValue(message["toolCallId"])
			if index, ok := toolRows[id]; ok {
				item := &rows[index].Item
				name := stringValue(message["toolName"])
				if name == "" {
					name = item.Name
				}
				item.Name, item.Status = name, "completed"
				if ompBool(message["isError"]) {
					item.Status = "failed"
				}
				item.Detail = sdk.BuildToolCallDetail(name, toolArgs[id], message["content"])
			} else {
				appendItem(sdk.TimelineItem{Type: "tool_call", CallID: id, Name: stringValue(message["toolName"]), Status: "completed", Detail: sdk.BuildToolCallDetail(stringValue(message["toolName"]), nil, message["content"])}, timestamp)
			}
		case "compaction", "compactionSummary":
			appendItem(sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: stringValue(message["trigger"]), PreTokens: ompInt(firstOMPValue(message, "tokensBefore", "preTokens")), CompactionReason: stringValue(message["reason"])}, timestamp)
		case "branchSummary":
			appendItem(sdk.TimelineItem{Type: "custom_message", CustomType: "omp.branch_summary", Display: true, Content: ompMessageText(message["content"])}, timestamp)
		case "custom_message":
			if item, ok := ompCustomTimeline(message); ok {
				appendItem(item, timestamp)
			}
		case "custom":
			if stringValue(message["customType"]) == "user_todo_edit" {
				if data, ok := message["data"].(map[string]any); ok {
					if item, ok := ompTodoTimeline(data["phases"]); ok {
						appendItem(item, timestamp)
					}
				}
			} else if item, ok := ompCustomTimeline(map[string]any{"customType": message["customType"], "display": message["display"], "content": message["content"], "text": message["text"], "details": message["data"]}); ok {
				appendItem(item, timestamp)
			}
		case "todo", "todo_updated":
			if item, ok := ompTodoTimeline(firstOMPValue(message, "items", "todos", "phases")); ok {
				appendItem(item, timestamp)
			}
		}
	}
	return rows
}

// ListOMPProviderSessions resolves the user's OMP session directory and reads it without launching
// an interactive provider process. OMP_HOME is the agent configuration root, which contains agent/sessions.
func ListOMPProviderSessions(cfg LaunchConfig, cwd string, limit int) ([]sdk.ImportableSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	root := ompEnvValue(cfg.Env, "OMP_HOME")
	if root == "" {
		root = os.Getenv("OMP_HOME")
	}
	if root == "" {
		home := ompEnvValue(cfg.Env, "HOME")
		if home == "" {
			if current, err := user.Current(); err == nil {
				home = current.HomeDir
			}
		}
		if home == "" {
			return nil, fmt.Errorf("cannot locate the OMP home directory")
		}
		root = filepath.Join(home, ".omp")
	}
	return ListOMPSessions(filepath.Join(root, "agent", "sessions"), cwd, limit)
}

func ompEnvValue(env []string, name string) string {
	prefix := name + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return strings.TrimSpace(strings.TrimPrefix(env[i], prefix))
		}
	}
	return ""
}

// ListOMPSessions reads OMP's persisted session headers and message summaries. It does not start
// OMP or write into the user's session directory; importing a result resumes by its native session id.
func ListOMPSessions(root, cwd string, limit int) ([]sdk.ImportableSession, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("OMP sessions directory is not configured")
	}
	if limit <= 0 {
		limit = 50
	}
	var out []sdk.ImportableSession
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == root {
				return fs.SkipAll
			}
			return nil
		}
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}
		session, ok := readOMPSessionSummary(path)
		if !ok || (cwd != "" && session.Cwd != "" && !sameProviderPath(cwd, session.Cwd)) {
			return nil
		}
		out = append(out, session)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastActivityAt > out[j].LastActivityAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func readOMPSessionSummary(path string) (sdk.ImportableSession, bool) {
	file, err := os.Open(path)
	if err != nil {
		return sdk.ImportableSession{}, false
	}
	defer file.Close()
	var header map[string]any
	var title string
	var firstPrompt, lastPrompt *string
	var lastActivity string
	messageCount := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		typ := stringValue(record["type"])
		if header == nil && typ == "session" {
			header = record
			continue
		}
		if typ == "title" {
			if value := strings.TrimSpace(stringValue(record["title"])); value != "" {
				title = value
			}
			continue
		}
		if header == nil {
			continue
		}
		if timestamp := ompHistoryTimestamp(record["timestamp"]); timestamp != "" {
			lastActivity = timestamp
		}
		if typ != "message" {
			continue
		}
		message, _ := record["message"].(map[string]any)
		if message == nil {
			continue
		}
		role := stringValue(message["role"])
		if role == "user" {
			text := sdk.StripChatHistory(ompMessageText(message["content"]))
			if strings.TrimSpace(text) != "" {
				if firstPrompt == nil {
					copy := text
					firstPrompt = &copy
				}
				copy := text
				lastPrompt = &copy
			}
			messageCount++
		} else if role == "assistant" || role == "toolResult" {
			messageCount++
		}
	}
	if header == nil {
		return sdk.ImportableSession{}, false
	}
	id := strings.TrimSpace(stringValue(header["id"]))
	if id == "" {
		return sdk.ImportableSession{}, false
	}
	cwd := strings.TrimSpace(stringValue(header["cwd"]))
	if cwd == "" {
		return sdk.ImportableSession{}, false
	}
	if title == "" {
		title = strings.TrimSpace(stringValue(header["title"]))
	}
	if lastActivity == "" {
		if info, statErr := os.Stat(path); statErr == nil {
			lastActivity = info.ModTime().UTC().Format(time.RFC3339Nano)
		}
	}
	return sdk.ImportableSession{
		SessionID: id, Provider: "omp", ProviderLabel: "Oh My Pi", ProviderHandleID: id,
		Cwd: cwd, Title: title, FirstPromptPreview: firstPrompt, LastPromptPreview: lastPrompt,
		LastActivityAt: lastActivity, MessageCount: messageCount,
	}, true
}

// recoverOMPSubagentsLocked walks persisted child session files after the parent's active history
// has rebuilt its root children. Each child file may describe another generation of OMP children.
func (s *OMPManagedSession) recoverOMPSubagentsLocked() {
	if s.subagents == nil {
		s.subagents = make(map[string]sdk.SubagentDescriptor)
	}
	visited := make(map[string]bool)
	for {
		var pending []sdk.SubagentDescriptor
		for id, descriptor := range s.subagents {
			if descriptor.SessionFile != "" && !visited[id] {
				visited[id] = true
				pending = append(pending, descriptor)
			}
		}
		if len(pending) == 0 {
			return
		}
		for _, descriptor := range pending {
			for _, event := range readOMPSubagentEvents(descriptor.SessionFile) {
				switch stringValue(event["type"]) {
				case "subagent_lifecycle":
					s.upsertOMPSubagentLocked(event, true)
				case "subagent_progress":
					s.upsertOMPSubagentLocked(event, false)
				case "custom":
					customType := stringValue(event["customType"])
					data, _ := event["data"].(map[string]any)
					if data == nil {
						continue
					}
					kind := ""
					lifecycle := false
					if strings.Contains(customType, "subagent_lifecycle") {
						kind, lifecycle = "subagent_lifecycle", true
					} else if strings.Contains(customType, "subagent_progress") {
						kind = "subagent_progress"
					} else {
						continue
					}
					payload, ok := data["payload"].(map[string]any)
					if !ok {
						payload = data
					}
					s.upsertOMPSubagentLocked(map[string]any{"type": kind, "timestamp": event["timestamp"], "payload": payload}, lifecycle)
				}
			}
		}
	}
}

func readOMPSubagentEvents(path string) []map[string]any {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var events []map[string]any
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		typ := stringValue(record["type"])
		if typ == "subagent_lifecycle" || typ == "subagent_progress" || typ == "custom" {
			events = append(events, record)
		}
	}
	return events
}
