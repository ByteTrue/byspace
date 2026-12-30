package pi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ImportableSession describes a persisted Pi .jsonl session on disk.
type ImportableSession struct {
	SessionID          string  `json:"sessionId,omitempty"`
	MessageCount       int     `json:"messageCount,omitempty"`
	ProviderHandleID   string  `json:"providerHandleId"`
	Cwd                string  `json:"cwd"`
	Title              *string `json:"title"`
	FirstPromptPreview *string `json:"firstPromptPreview"`
	LastPromptPreview  *string `json:"lastPromptPreview"`
	LastActivityAt     string  `json:"lastActivityAt"`
	Model              *string `json:"model,omitempty"`
	ThinkingOptionID   *string `json:"thinkingOptionId,omitempty"`
	IsSubagent         bool    `json:"-"`
}

// HistoryOptions configures session directory discovery and filtering.
type HistoryOptions struct {
	// Since (RFC3339) drops sessions whose last activity predates it.
	Since      string
	SessionDir string
	// AgentDir scopes native child-session sidecars to the same configured client.
	AgentDir string
	Cwd      string
	Limit    int
}

// ResolveSessionsDir returns the Pi sessions directory (~/.pi/agent/sessions by default).
func ResolveSessionsDir(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	if v := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR")); v != "" {
		return v
	}

	agentDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR"))
	if agentDir == "" {
		if homeDir, err := os.UserHomeDir(); err == nil {
			agentDir = filepath.Join(homeDir, ".pi", "agent")
		}
	}

	// A configured sessionDir wins over the default location. The project-local `.pi/settings.json`
	// is checked first and outranks the global one: a repository that pins its own session directory
	// did so on purpose. Without this the daemon listed the default directory and showed no sessions
	// to a user who had moved them.
	if cwd, err := os.Getwd(); err == nil {
		if configured := readConfiguredSessionDir(filepath.Join(cwd, ".pi", "settings.json")); configured != "" {
			return configured
		}
	}
	if agentDir != "" {
		if configured := readConfiguredSessionDir(filepath.Join(agentDir, "settings.json")); configured != "" {
			return configured
		}
	}

	if agentDir != "" {
		return filepath.Join(agentDir, "sessions")
	}
	return ""
}

// readConfiguredSessionDir reads `sessionDir` out of a pi settings file.
//
// Returns "" for a missing file, a malformed one, or a value that is not a non-empty string: the
// daemon must fall back to the default rather than fail to start because a settings file is odd.
func readConfiguredSessionDir(settingsPath string) string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ""
	}
	if value, ok := parsed["sessionDir"].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

// ListImportableSessions scans the Pi sessions directory for .jsonl session files.
func ListImportableSessions(opts HistoryOptions) ([]ImportableSession, error) {
	root := ResolveSessionsDir(opts.SessionDir)
	if root == "" {
		return []ImportableSession{}, nil
	}
	info, err := os.Stat(root)
	if os.IsNotExist(err) {
		return []ImportableSession{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("Pi session directory is not a directory: %s", root)
	}

	type fileWithMtime struct {
		path  string
		mtime time.Time
	}
	var candidates []fileWithMtime
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "subagents" || d.Name() == "subagent-artifacts" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if info, err := d.Info(); err == nil {
			candidates = append(candidates, fileWithMtime{path: p, mtime: info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].mtime.After(candidates[j].mtime)
	})

	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	var matchesCwd func(string) bool
	if strings.TrimSpace(opts.Cwd) != "" {
		matchesCwd = pathutil.EquivalenceMatcher(opts.Cwd)
	}
	ownedSubagentIDs := loadOwnedSubagentIDs(root, opts.SessionDir, opts.AgentDir)

	var sinceTime time.Time
	if strings.TrimSpace(opts.Since) != "" {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(opts.Since)); err == nil {
			sinceTime = parsed
		}
	}

	out := make([]ImportableSession, 0, limit)
	for _, c := range candidates {
		if !sinceTime.IsZero() && c.mtime.Before(sinceTime) {
			continue
		}
		desc, err := ParseSessionFile(c.path, c.mtime)
		if err != nil || desc == nil {
			continue
		}
		if desc.IsSubagent || ownedSubagentIDs[desc.SessionID] {
			continue
		}
		if matchesCwd != nil && !matchesCwd(desc.Cwd) {
			continue
		}
		out = append(out, *desc)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func resolveAgentDir() string {
	if agentDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); agentDir != "" {
		return agentDir
	}
	if homeDir, err := os.UserHomeDir(); err == nil {
		return filepath.Join(homeDir, ".pi", "agent")
	}
	return ""
}

// loadOwnedSubagentIDs reads <agentDir>/subagent-sessions/*.json sidecars written by Pi's
// subagent extension so child transcripts stay out of the import picker even when their session
// IDs do not start with `sub_`.
func loadOwnedSubagentIDs(sessionsRoot, explicitSessionDir, configuredAgentDir string) map[string]bool {
	out := map[string]bool{}
	dirs := []string{}
	if sessionsRoot != "" {
		dirs = append(dirs, filepath.Join(filepath.Dir(sessionsRoot), "subagent-sessions"))
	}
	if configuredAgentDir != "" {
		dirs = append(dirs, filepath.Join(configuredAgentDir, "subagent-sessions"))
	} else if strings.TrimSpace(explicitSessionDir) == "" {
		if agentDir := resolveAgentDir(); agentDir != "" {
			dirs = append(dirs, filepath.Join(agentDir, "subagent-sessions"))
		}
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), ".json")
			if id != "" {
				out[id] = true
			}
		}
	}
	return out
}

func hasSubagentPathSegment(filePath string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(filePath))
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "subagents" || seg == "subagent-artifacts" {
			return true
		}
	}
	return false
}

// ParseSessionFile inspects a single Pi .jsonl file and extracts its ImportableSession metadata.
func ParseSessionFile(filePath string, fallbackMtime time.Time) (*ImportableSession, error) {
	activeEntries := activePiTranscriptEntryIDs(filePath)
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	var (
		hasHeader    bool
		sessionID    string
		cwd          string
		title        *string
		firstPrompt  *string
		lastPrompt   *string
		model        *string
		thinking     *string
		lastTS       string
		messageCount int
		isSubagent   = hasSubagentPathSegment(filePath)
	)

	lineIdx := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			if lineIdx == 0 {
				return nil, nil
			}
			continue
		}
		recType, _ := rec["type"].(string)
		if lineIdx == 0 {
			if recType != "session" {
				return nil, nil
			}
			id, _ := rec["id"].(string)
			c, _ := rec["cwd"].(string)
			if id == "" || c == "" {
				return nil, nil
			}
			hasHeader = true
			sessionID = id
			cwd = c
			if strings.HasPrefix(sessionID, "sub_") {
				isSubagent = true
			}
			if ts, _ := rec["timestamp"].(string); ts != "" {
				lastTS = ts
			}
			lineIdx++
			continue
		}
		lineIdx++
		rowID, _ := rec["id"].(string)
		if activeEntries != nil && !activeEntries[rowID] && recType != "session_info" {
			continue
		}

		if ts, _ := rec["timestamp"].(string); ts != "" {
			lastTS = ts
		}
		switch recType {
		case "custom":
			if ct, _ := rec["customType"].(string); ct == "pi-subagents_launch_metadata" {
				isSubagent = true
			}
		case "session_info":
			if name, _ := rec["name"].(string); strings.TrimSpace(name) != "" {
				trimmed := strings.TrimSpace(name)
				title = &trimmed
			}
		case "model_change":
			prov, _ := rec["provider"].(string)
			modID, _ := rec["modelId"].(string)
			if prov != "" && modID != "" {
				combined := prov + "/" + modID
				model = &combined
			}
		case "thinking_level_change":
			if lvl, _ := rec["thinkingLevel"].(string); strings.TrimSpace(lvl) != "" {
				trimmed := strings.TrimSpace(lvl)
				thinking = &trimmed
			}
		case "message":
			msg, ok := rec["message"].(map[string]any)
			if !ok {
				continue
			}
			role, _ := msg["role"].(string)
			if role == "user" || role == "assistant" {
				messageCount++
			}
			if role == "user" {
				if txt := extractUserContentText(msg["content"]); txt != "" {
					preview := truncatePreview(txt)
					if firstPrompt == nil {
						firstPrompt = &preview
					}
					lastPrompt = &preview
				}
			} else if role == "assistant" {
				prov, _ := msg["provider"].(string)
				modID, _ := msg["model"].(string)
				if prov != "" && modID != "" {
					combined := prov + "/" + modID
					model = &combined
				}
			}
		}
	}

	if !hasHeader {
		return nil, nil
	}
	if title == nil && firstPrompt != nil {
		title = firstPrompt
	}
	if lastPrompt == nil {
		lastPrompt = firstPrompt
	}
	if lastTS == "" {
		lastTS = fallbackMtime.UTC().Format(time.RFC3339Nano)
	}

	return &ImportableSession{
		SessionID:          sessionID,
		MessageCount:       messageCount,
		ProviderHandleID:   filePath,
		Cwd:                cwd,
		Title:              title,
		FirstPromptPreview: firstPrompt,
		LastPromptPreview:  lastPrompt,
		LastActivityAt:     lastTS,
		Model:              model,
		ThinkingOptionID:   thinking,
		IsSubagent:         isSubagent,
	}, nil
}

// LoadTimelineFromJSONL reads a Pi .jsonl file and converts its persisted messages into TimelineEntries.
func LoadTimelineFromJSONL(filePath string) ([]TimelineEntry, error) {
	activeEntries := activePiTranscriptEntryIDs(filePath)
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	var entries []TimelineEntry
	toolIndexByID := make(map[string]int)
	toolArgsByID := make(map[string]any)
	turnCounter := 0
	var currentTurnID string
	var reviewTurn bool
	appendEntry := func(ts string, item TimelineItem) int {
		if ts == "" {
			ts = time.Now().UTC().Format(time.RFC3339Nano)
		}
		seq := len(entries) + 1
		entries = append(entries, TimelineEntry{
			Seq:       seq,
			TurnID:    currentTurnID,
			Timestamp: ts,
			Item:      sdk.LimitTimelineItemContent(item),
		})
		return len(entries) - 1
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		rowID, _ := rec["id"].(string)
		if activeEntries != nil && !activeEntries[rowID] {
			continue
		}
		ts, _ := rec["timestamp"].(string)
		if rec["type"] == "custom_message" && rec["customType"] == "byspace-notification" {
			appendEntry(ts, notificationItem(rec, rowID))
		}
		if rec["type"] != "message" {
			continue
		}
		msg, ok := rec["message"].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		switch role {
		case "user":
			if txt := extractUserContentText(msg["content"]); txt != "" {
				// BySpace injects prompts on its own behalf (chat mentions, schedule fires,
				// finish notifications) wrapped in a system envelope. They are user messages
				// to the provider but not something the human said; showing them as user
				// bubbles makes the transcript lie about who asked.
				reviewTurn = sdk.IsReviewPrompt(txt)
				visibleText, injected := sdk.StripSystemInjectedEnvelopeSuffix(txt)
				if injected && visibleText == "" {
					break
				}
				turnCounter++
				currentTurnID = fmt.Sprintf("turn_%d", turnCounter)
				appendEntry(ts, TimelineItem{
					Type:      "user_message",
					Text:      visibleText,
					MessageID: rowID,
				})
			}
		case "assistant":
			if reviewTurn {
				continue
			}
			blocks, _ := msg["content"].([]any)
			for _, rawBlock := range blocks {
				block, ok := rawBlock.(map[string]any)
				if !ok {
					continue
				}
				bType, _ := block["type"].(string)
				switch bType {
				case "thinking":
					if th, _ := block["thinking"].(string); th != "" {
						var dur *int64
						if d, ok := msg["durationMs"].(float64); ok && d > 0 {
							dInt := int64(d)
							dur = &dInt
						}
						appendEntry(ts, TimelineItem{
							Type:       "reasoning",
							Text:       th,
							DurationMs: dur,
						})
					}
				case "text":
					if tx, _ := block["text"].(string); tx != "" {
						appendEntry(ts, TimelineItem{
							Type:      "assistant_message",
							Text:      leadingMagicTagRe.ReplaceAllString(tx, ""),
							MessageID: rowID,
						})
					}
				case "toolCall":
					callID, _ := block["id"].(string)
					name, _ := block["name"].(string)
					args := block["arguments"]
					if callID != "" {
						toolArgsByID[callID] = args
					}
					idx := appendEntry(ts, TimelineItem{
						Type:   "tool_call",
						CallID: callID,
						Name:   name,
						Status: "completed",
						Detail: BuildToolCallDetail(name, args, nil),
						Error:  nil,
					})
					if callID != "" {
						toolIndexByID[callID] = idx
					}
				}
			}
		case "bashExecution":
			// `!command` typed by the user in the terminal is recorded by pi as its own message
			// role. Without this the command and its output vanish from an imported session, and
			// the transcript jumps from the prompt to a reply with no visible cause.
			command, _ := msg["command"].(string)
			output, _ := msg["output"].(string)
			exitCode := -1
			if code, isNumber := msg["exitCode"].(float64); isNumber {
				exitCode = int(code)
			}
			cancelled, _ := msg["cancelled"].(bool)
			status := "completed"
			if cancelled {
				status = "canceled"
			}
			timestamp, _ := msg["timestamp"].(float64)
			appendEntry(ts, TimelineItem{
				Type:   "tool_call",
				CallID: fmt.Sprintf("pi-bash-%.0f", timestamp),
				Name:   "bash",
				Status: status,
				Detail: sdk.BuildToolCallDetail("bash", map[string]any{
					"command":  command,
					"output":   output,
					"exitCode": exitCode,
				}, nil),
			})

		case "custom":
			// A custom message is whatever an extension appended (BySpace's own section tags,
			// pi-subagent notices). It has no role a client can render, so its text is skipped
			// rather than shown as a user bubble nobody typed.

		case "toolResult":
			callID, _ := msg["toolCallId"].(string)
			toolName, _ := msg["toolName"].(string)
			isErr, _ := msg["isError"].(bool)
			if idx, ok := toolIndexByID[callID]; ok && idx >= 0 && idx < len(entries) {
				if toolName == "" {
					toolName = entries[idx].Item.Name
				}
				if isErr {
					entries[idx].Item.Status = "failed"
					entries[idx].Item.Error = extractResultText(msg)
				} else {
					entries[idx].Item.Status = "completed"
					entries[idx].Item.Error = nil
				}
				entries[idx].Item.Detail = BuildToolCallDetail(toolName, toolArgsByID[callID], msg)
				entries[idx].Item = sdk.LimitTimelineItemContent(entries[idx].Item)
			}
		}
	}
	return entries, nil
}

// activePiTranscriptEntryIDs selects the persisted ancestry Pi currently displays. Legacy or
// incomplete transcripts fall back to linear replay so older session files remain readable.
func activePiTranscriptEntryIDs(filePath string) map[string]bool {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()
	type treeEntry struct {
		parent string
		index  int
	}
	byID := make(map[string]treeEntry)
	var leafID string
	hasTree := false
	valid := true
	index := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var rec map[string]any
		if json.Unmarshal(scanner.Bytes(), &rec) != nil {
			continue
		}
		if rec["type"] == "session" {
			continue
		}
		id, _ := rec["id"].(string)
		if id == "" {
			continue
		}
		parentRaw, hasParent := rec["parentId"]
		if !hasParent {
			valid = false
			continue
		}
		hasTree = true
		parent, _ := parentRaw.(string)
		if _, duplicate := byID[id]; duplicate {
			valid = false
		}
		byID[id] = treeEntry{parent: parent, index: index}
		leafID = id
		index++
	}
	if scanner.Err() != nil || !hasTree || !valid || leafID == "" {
		return nil
	}
	branch := make(map[string]bool, len(byID))
	limit := len(byID)
	for leafID != "" {
		entry, ok := byID[leafID]
		if !ok || entry.index >= limit {
			return nil
		}
		branch[leafID] = true
		leafID = entry.parent
		limit = entry.index
	}
	return branch
}

func extractUserContentText(content any) string {
	if s, ok := content.(string); ok {
		return strings.TrimSpace(sdk.StripChatHistory(s))
	}
	arr, ok := content.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, raw := range arr {
		if m, ok := raw.(map[string]any); ok && m["type"] == "text" {
			if t, _ := m["text"].(string); strings.TrimSpace(t) != "" {
				parts = append(parts, strings.TrimSpace(t))
			}
		}
	}
	return sdk.StripChatHistory(strings.Join(parts, "\n\n"))
}

func truncatePreview(s string) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if len(collapsed) > 160 {
		return collapsed[:160]
	}
	return collapsed
}
