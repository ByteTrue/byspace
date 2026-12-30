package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/activity"
	"github.com/ByteTrue/byspace/internal/agent/imageout"
	"github.com/ByteTrue/byspace/internal/agent/jsonl"
	"github.com/ByteTrue/byspace/internal/agent/replaytime"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/agent/subagentlog"
	"github.com/ByteTrue/byspace/internal/agent/tasknotify"
	"github.com/ByteTrue/byspace/internal/agent/taskstate"
	"github.com/ByteTrue/byspace/internal/pathutil"
)

// ClaudeSession hosts a local `claude` CLI process in `--output-format stream-json --input-format stream-json` mode.
type ClaudeSession struct {
	proc *jsonl.Process

	mu                 sync.Mutex
	status             string
	sessionID          string
	sessionFile        string
	model              string
	modeID             string
	thinking           string
	launchConfig       LaunchConfig
	command            string
	configDir          string
	providerMessageIDs map[string]string
	// lastError is the provider's own text for the most recent failure, for the sidebar and the
	// [System Error] row.
	lastError               string
	turnCounter             int
	nextOptimisticMessageID string
	activeTurnID            string
	timeline                []sdk.TimelineEntry
	toolIndexByID           map[string]int
	toolArgsByID            map[string]any
	pendingPermissions      map[string]map[string]any
	subagents               map[string]sdk.SubagentDescriptor
	subagentTimelines       map[string][]sdk.TimelineEntry
	subagentToolOwners      map[string]string
	finishWaiters           []chan error
	eventSubscribers        map[int]func(map[string]any)
	// taskState accumulates Claude's task-list tools into the plan panel's todo item. Kept per session
	// because the Task* family addresses tasks by id across turns.
	taskState *taskstate.State
	// subagentLogs holds the activity trace each delegated task shows in its parent's card.
	subagentLogs *subagentlog.Tracker
	// lastUsage is the token accounting from the most recent request, for the context ring. Claude
	// reports it per assistant message and totals it on the turn's result event.
	lastUsage           *sdk.AgentUsage
	lastAccountUsage    *AccountUsage
	accountUsageInvalid bool
	// homeDir is where materialised provider images land. Empty disables image output.
	homeDir   string
	nextSubID int
	// commands are the slash commands the CLI announced on its init message.
	commands []sdk.SlashCommand
	// commandsReady closes when that init message arrives. A listing asked for before it would answer
	// with the two-command fallback below and never the user's own skills.
	commandsReady        chan struct{}
	controlCounter       int
	pendingControls      map[string]chan claudeControlResult
	queuedMessages       map[string]bool
	mainMessageID        string
	frames               *sdk.StreamFrames
	streamSeq            int
	streamMessageID      string
	streamText           map[string]string
	streamReasoning      map[string]string
	streamTextIdx        map[string]int
	streamReasoningIdx   map[string]int
	streamBlocks         map[int]string
	streamToolJSON       map[string]string
	nativeTasks          bool
	nativeTaskIDs        map[string]string
	subagentBackground   map[string]bool
	compactionOpen       bool
	compactionIdx        int
	backgroundTasks      []sdk.BackgroundTask
	backgroundTasksKnown bool
	backgroundStops      map[string]bool
	// Claude may acknowledge interrupt before emitting the canceled command's result.
	canceledMessageIDs map[string]bool
	canceledTurnIDs    map[string]bool
	interruptedTurn    int
}

// A persisted transcript supplies the local history, but only --resume tells the
// CLI to continue it. Arbitrary JSONL exports are not native session identifiers.
var claudeTranscriptName = regexp.MustCompile(`(?i)^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl$`)

func claudeResumeID(handle string) string {
	if !strings.HasSuffix(handle, ".jsonl") {
		return handle
	}
	if match := claudeTranscriptName.FindStringSubmatch(filepath.Base(handle)); match != nil {
		return match[1]
	}
	return ""
}

// claudeLaunchArgs builds the flags a Claude CLI session starts with.
//
// Split out so the mapping is testable without spawning a process: every one of these flags is the
// only way the daemon's settings reach Claude, and a dropped flag is invisible at runtime — the
// agent simply runs with Claude's defaults.
func claudeLaunchArgs(cfg LaunchConfig) []string {
	args, _ := buildClaudeLaunchArgs(cfg)
	return args
}

func buildClaudeLaunchArgs(cfg LaunchConfig) ([]string, error) {
	provider := cfg.Provider
	if strings.TrimSpace(provider) == "" {
		provider = "claude"
	}
	extraArgs, extraSettingsPath, hasExtraSettings, err := parseClaudeExtraArgs(provider, cfg.ProviderOptions["extraArgs"])
	if err != nil {
		return nil, err
	}
	var extraSettings map[string]any
	if hasExtraSettings {
		extraSettings, err = readClaudeExtraSettings(provider, extraSettingsPath, cfg.Cwd)
		if err != nil {
			return nil, err
		}
	}
	for _, arg := range extraArgs {
		switch normalizeClaudeExtraFlag(arg.name) {
		case "model":
			if cfg.Model != "" && cfg.Model != "default" {
				return nil, fmt.Errorf("provider %q option extraArgs.model conflicts with the host-selected model", provider)
			}
		case "effort":
			if claudeEffortArg(cfg.ThinkingOptionID) != "" {
				return nil, fmt.Errorf("provider %q option extraArgs.effort conflicts with the host-selected thinking level", provider)
			}
		}
	}
	command, err := configCommandArgv(cfg.ProviderConfig)
	if err != nil {
		return nil, err
	}
	args := append([]string(nil), command[min(1, len(command)):]...)
	args = append(args,
		"-p",
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		// In print mode Claude otherwise denies prompts and disables AskUserQuestion.
		"--permission-prompt-tool", "stdio",
		"--verbose",
		"--include-partial-messages",
		// Enable the control operation, not bypass mode: the selected mode and
		// policy settings still decide whether Claude accepts a later change.
		"--allow-dangerously-skip-permissions",
	)
	if cfg.Model != "" && cfg.Model != "default" {
		args = append(args, "--model", cfg.Model)
	}
	if cfg.ModeID != "" {
		args = append(args, "--permission-mode", cfg.ModeID)
	}
	if id := claudeResumeID(cfg.SessionHandle); id != "" {
		args = append(args, "--resume", id)
	}
	// The daemon's system prompt and the agent's thinking level only exist as launch flags on the
	// CLI. Without them the host-wide prompt and the thinking picker did nothing for Claude while
	// the UI showed both as applied.
	if prompt := strings.TrimSpace(cfg.SystemPrompt); prompt != "" {
		args = append(args, "--append-system-prompt", prompt)
	}
	if effort := claudeEffortArg(cfg.ThinkingOptionID); effort != "" {
		args = append(args, "--effort", effort)
	}
	if len(cfg.MCPServers) > 0 {
		encoded, err := json.Marshal(map[string]any{"mcpServers": cfg.MCPServers})
		if err != nil {
			panic(fmt.Sprintf("marshal validated Claude MCP configuration: %v", err))
		}
		args = append(args, "--mcp-config", string(encoded))
	}
	// Fast mode and independent Ultracode are CLI settings, not launch flags.
	settings := map[string]any{}
	if extraSettings != nil {
		for key, value := range extraSettings {
			settings[key] = value
		}
	}
	// Per-agent provider options (config.options) reach the CLI two ways: tool rules and extra
	// directories are launch flags, while `settings` and `sandbox` are nested objects the CLI consumes
	// itself, so they merge into the same --settings JSON rather than being mapped field by field.
	opts := cfg.ProviderOptions
	if rules := optionStringList(opts["allowedTools"]); len(rules) > 0 {
		args = append(args, "--allowedTools")
		args = append(args, rules...)
	}
	if dirs := optionStringList(opts["additionalDirectories"]); len(dirs) > 0 {
		args = append(args, "--add-dir")
		args = append(args, dirs...)
	}
	// disallowedTools merges the per-agent list with the provider-level deny rules (a third-party
	// Anthropic-compatible endpoint lists e.g. ["WebSearch"] on the provider entry). Per-agent rules
	// come first; duplicates are dropped so the CLI sees each rule once.
	deny := optionStringList(opts["disallowedTools"])
	deny = appendUniqueStrings(deny, providerDisallowedTools(cfg.ProviderConfig))
	if len(deny) > 0 {
		args = append(args, "--disallowedTools")
		args = append(args, deny...)
	}
	if nested, ok := opts["settings"].(map[string]any); ok {
		for key, value := range nested {
			settings[key] = value
		}
	}
	if sandbox, ok := opts["sandbox"].(map[string]any); ok && len(sandbox) > 0 {
		settings["sandbox"] = sandbox
	}
	if fast, present := launchFeatureValue(cfg, "fast_mode"); present && ClaudeModelSupportsFastMode(cfg.Model) {
		settings["fastMode"] = fast == true
	}
	independentUltracode, _ := cfg.ProviderOptions["independentUltracode"].(bool)
	ultracode, present := launchFeatureValue(cfg, "ultracode")
	if ClaudeModelSupportsUltracode(cfg.Model) {
		if independentUltracode && present {
			settings["ultracode"] = ultracode == true
		} else if cfg.ThinkingOptionID == claudeUltraCodeThinkingOptionID {
			settings["ultracode"] = true
		}
	}
	args = append(args, claudeExtraArgv(extraArgs)...)
	if len(settings) > 0 {
		if encoded, err := json.Marshal(settings); err == nil {
			args = append(args, "--settings", string(encoded))
		}
	}
	return args, nil
}

// optionStringList reads a string-array option, tolerating the JSON shapes a config file or a client
// patch can produce ([]any or []string), dropping blanks.
func optionStringList(raw any) []string {
	if values, ok := raw.([]string); ok {
		items := make([]any, len(values))
		for i, value := range values {
			items[i] = value
		}
		raw = items
	}
	items, _ := raw.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out
}

// appendUniqueStrings appends values not already present, preserving order.
func appendUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base))
	for _, value := range base {
		seen[value] = true
	}
	for _, value := range extra {
		if !seen[value] {
			seen[value] = true
			base = append(base, value)
		}
	}
	return base
}

// providerDisallowedTools reads the deny rules from a provider config entry, tolerating the JSON
// shapes a config file or a client patch can produce ([]any or []string).
func providerDisallowedTools(providerConfig map[string]any) []string {
	return optionStringList(providerConfig["disallowedTools"])
}

// StartClaudeSession launches a Claude Code stream-json subprocess.
func StartClaudeSession(cfg LaunchConfig, cmdOverride string) (*ClaudeSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	bin := strings.TrimSpace(cmdOverride)
	if bin == "" {
		bin = "claude"
	}
	cfg.Env = launchEnvironment(cfg)
	args, err := buildClaudeLaunchArgs(cfg)
	if err != nil {
		return nil, err
	}
	command, err := configCommandArgv(cfg.ProviderConfig)
	if err != nil {
		return nil, err
	}
	version := probeClaudeCodeVersion(context.Background(), bin, command[min(1, len(command)):], cfg.Cwd, cfg.Env)
	if claudeCodeVersionAtLeast(version, "2.1.284") {
		options := make(map[string]any, len(cfg.ProviderOptions)+1)
		for key, value := range cfg.ProviderOptions {
			options[key] = value
		}
		options["independentUltracode"] = true
		cfg.ProviderOptions = options
		args, err = buildClaudeLaunchArgs(cfg)
		if err != nil {
			return nil, err
		}
	}

	proc, err := jsonl.Start(jsonl.LaunchConfig{
		Command: bin,
		Args:    args,
		Cwd:     cfg.Cwd,
		Env: append(append([]string{}, cfg.Env...),
			"CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true",
			"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1",
		),
	})
	if err != nil {
		return nil, err
	}

	configDir := providerEnvironmentValue(cfg.Env, "CLAUDE_CONFIG_DIR")
	s := &ClaudeSession{
		proc:               proc,
		sessionID:          claudeResumeID(cfg.SessionHandle),
		status:             "idle",
		model:              cfg.Model,
		modeID:             cfg.ModeID,
		thinking:           cfg.ThinkingOptionID,
		toolIndexByID:      make(map[string]int),
		taskState:          taskstate.New(),
		subagentLogs:       subagentlog.New(),
		toolArgsByID:       make(map[string]any),
		pendingPermissions: make(map[string]map[string]any),
		subagents:          make(map[string]sdk.SubagentDescriptor),
		subagentTimelines:  make(map[string][]sdk.TimelineEntry),
		subagentToolOwners: make(map[string]string),
		eventSubscribers:   make(map[int]func(map[string]any)),
		homeDir:            cfg.HomeDir,
		launchConfig:       cfg,
		command:            bin,
		configDir:          resolveClaudeConfigDir(configDir),
		providerMessageIDs: make(map[string]string),
		commandsReady:      make(chan struct{}),
		pendingControls:    make(map[string]chan claudeControlResult),
		queuedMessages:     make(map[string]bool),
		nativeTaskIDs:      make(map[string]string),
		compactionIdx:      -1,
	}
	if strings.HasSuffix(cfg.SessionHandle, ".jsonl") {
		s.sessionFile = cfg.SessionHandle
		if entries, loadErr := LoadClaudeTimelineFromJSONL(cfg.SessionHandle); loadErr == nil && len(entries) > 0 {
			s.timeline = entries
		}
	} else if cfg.SessionHandle != "" {
		// Resuming by session id: the process the CLI starts knows the conversation, but this
		// transport cannot ask it for the transcript, and an imported session has no provider-side
		// history to replay. Node loads it from disk at construction for the same reason.
		if path := FindClaudeTranscript(cfg.SessionHandle, cfg.Cwd, s.configDir); path != "" {
			s.sessionFile = path
			if entries, loadErr := LoadClaudeTimelineFromJSONL(path); loadErr == nil && len(entries) > 0 {
				s.timeline = entries
			}
		}
	}
	proc.OnEvent(func(ev map[string]any) { s.handleProcessEvent(proc, ev) })
	return s, nil
}

// A result's own uuid normally identifies the frame, not the input. Only an exact
// echo of one of our IDs is evidence of ownership. Never discard the next error
// just because an interrupt succeeded: Claude may emit no result for that stop.
func (s *ClaudeSession) staleClaudeResultLocked(ev map[string]any) bool {
	for _, key := range []string{"turn_id", "turnId"} {
		if id, _ := ev[key].(string); id != "" {
			return s.canceledTurnIDs[id]
		}
	}
	for _, key := range []string{"command_uuid", "message_uuid", "user_message_uuid", "uuid"} {
		id, _ := ev[key].(string)
		if id == "" {
			continue
		}
		if s.canceledMessageIDs[id] {
			return true
		}
		if key != "uuid" || id == s.mainMessageID || s.queuedMessages[id] {
			return false
		}
	}
	// The untagged interrupt acknowledgement can trail local admission, but
	// only until Claude starts the replacement. Match the specific SDK stop
	// diagnostic, not general failures mentioning an aborted operation.
	if s.interruptedTurn == 0 || s.turnCounter != s.interruptedTurn+1 || !s.queuedMessages[s.mainMessageID] || ev["subtype"] != "error_during_execution" {
		return false
	}
	diagnostics, _ := ev["errors"].([]any)
	return len(diagnostics) == 1 && diagnostics[0] == "Request was aborted." && (ev["result"] == nil || ev["result"] == "")
}

func (s *ClaudeSession) handleProcessEvent(proc *jsonl.Process, ev map[string]any) {
	s.mu.Lock()
	current := s.proc == proc
	s.mu.Unlock()
	if current {
		s.handleRawEvent(ev)
	}
}

func claudeSyntheticFailure(row, msg map[string]any) bool {
	code, _ := row["error"].(string)
	return msg["model"] == "<synthetic>" && (code != "" || row["isApiErrorMessage"] == true)
}

func (s *ClaudeSession) handleRawEvent(ev map[string]any) {
	evType, _ := ev["type"].(string)
	if evType == "control_response" && s.resolveControl(ev) {
		return
	}
	var extraEvents []map[string]any

	s.mu.Lock()
	switch evType {
	case "rate_limit_event":
		s.observeClaudeAccountUsageLocked(ev["rate_limit_info"])
	case "system":
		if sid, ok := ev["session_id"].(string); ok && sid != "" {
			if s.sessionID != "" && s.sessionID != sid {
				s.lastAccountUsage = nil
				s.accountUsageInvalid = false
			}
			s.sessionID = sid
			if s.sessionFile == "" && s.launchConfig.Cwd != "" {
				s.sessionFile = filepath.Join(ClaudeProjectDir(s.launchConfig.Cwd, s.configDir), sid+".jsonl")
			}
		}
		// The init message is where the CLI announces the commands and skills it has loaded. The
		// node daemon read them from the SDK; without this the "/" menu offered two commands that
		// happen to be hardcoded here.
		if commands := claudeCommandsFromInit(ev); len(commands) > 0 {
			s.commands = commands
			select {
			case <-s.commandsReady:
			default:
				close(s.commandsReady)
			}
		}
		if ev["subtype"] == "init" {
			s.interruptedTurn = 0
		}
		if ev["subtype"] == "init" || ev["subtype"] == "task_notification" {
			extraEvents = append(extraEvents, s.openClaudeAutonomousTurnLocked()...)
		}
		extraEvents = append(extraEvents, s.handleClaudeSystemLocked(ev)...)

	case "stream_event":
		if parentToolUseID(ev) != "" {
			break
		}
		s.interruptedTurn = 0
		s.handleClaudeStreamEventLocked(ev)

	case "assistant":
		if parent := parentToolUseID(ev); parent != "" {
			s.recordClaudeSubagentAssistantLocked(parent, ev)
			// A message from inside a subagent. Its tool calls belong to that subagent's
			// timeline, not to the conversation the user is reading — mixing them made a
			// delegated task look like the parent agent had gone off and done unrelated work.
			//
			// Inlined rather than extracted: this function holds s.mu, and a helper that took it
			// again would deadlock the read loop (see notes/013).
			if sub := s.markSubagentActiveLocked(parent); sub != nil {
				extraEvents = append(extraEvents, map[string]any{
					"type":      "byspace_provider_subagents",
					"kind":      "upsert",
					"subagent":  *sub,
					"updatedAt": time.Now().UTC().Format(time.RFC3339Nano),
				})
			}
			break
		}
		// Claude echoes an API failure as synthetic prose before the terminal result.
		// The daemon turns that result into a single system error row.
		if msg, _ := ev["message"].(map[string]any); claudeSyntheticFailure(ev, msg) {
			break
		}
		// Only the main conversation feeds the context ring: a subagent reports its own usage, and
		// letting it through replaced the parent's numbers with a fraction of them.
		s.interruptedTurn = 0
		s.captureClaudeUsageLocked(ev)
		if s.status != "running" {
			s.status = "running"
		}
		// A background task's completion arrives as a USER message carrying a `<task-notification>` envelope, not
		// as a tool result. Rendering it here is what makes the task visible; skipping it means the transcript
		// simply stops where the user launched it.
		if msg, ok := ev["message"].(map[string]any); ok {
			if card := tasknotify.Map(msg["content"]); card != nil {
				detail := card.Detail
				detail["metadata"] = card.Metadata
				idx := s.appendItemLocked(sdk.TimelineItem{
					Type:   "tool_call",
					CallID: card.CallID,
					Name:   card.Name,
					Status: card.Status,
					Detail: detail,
					Error:  card.Error,
				})
				extraEvents = append(extraEvents, s.claudeTimelineEventLocked(idx))
				break
			}
			if content, ok := msg["content"].([]any); ok {
				for blockIndex, rawBlock := range content {
					block, ok := rawBlock.(map[string]any)
					if !ok {
						continue
					}
					bType, _ := block["type"].(string)
					switch bType {
					case "thinking":
						if th, _ := block["thinking"].(string); th != "" {
							s.appendClaudeFinalTextLocked(claudeAssistantMessageID(ev), blockIndex, "reasoning", th)
						}
					case "text":
						if txt, _ := block["text"].(string); txt != "" {
							s.appendClaudeFinalTextLocked(claudeAssistantMessageID(ev), blockIndex, "assistant_message", txt)
							extraEvents = append(extraEvents, map[string]any{"type": "message_end"})
						}
					case "tool_use":
						callID, _ := block["id"].(string)
						name, _ := block["name"].(string)
						input := block["input"]
						s.toolArgsByID[callID] = input
						idx, known := s.toolIndexByID[callID]
						if known {
							s.timeline[idx].Item.Detail = claudeToolDetail(name, input, nil)
							s.addToolFrameLocked(idx)
						} else {
							idx = s.appendItemLocked(sdk.TimelineItem{
								Type: "tool_call", CallID: callID, Name: name, Status: "running",
								Detail: claudeToolDetail(name, input, nil),
							})
							s.addToolFrameLocked(idx)
						}
						// The running tool already previews TodoWrite. A separate todo row
						// would turn a pending input into settled history before approval.
						if !strings.EqualFold(name, "TodoWrite") {
							s.taskState.ObserveCall(callID, name, toArgMap(input))
						}
						if callID != "" {
							s.toolIndexByID[callID] = idx
						}
						if !known {
							extraEvents = append(extraEvents, map[string]any{
								"type": "tool_execution_start", "toolCallId": callID, "toolName": name,
							})
						}
						if name == "Workflow" {
							if event := s.declareClaudeWorkflowLocked(callID); event != nil {
								extraEvents = append(extraEvents, event)
							}
						}
						if !s.nativeTasks && strings.EqualFold(name, "Task") {
							now := time.Now().UTC().Format(time.RFC3339Nano)
							title := "Subagent"
							desc := ""
							if m, ok := input.(map[string]any); ok {
								if d, ok := m["description"].(string); ok && d != "" {
									title = d
								}
								if p, ok := m["prompt"].(string); ok {
									desc = p
								}
							}
							tcCopy := callID
							descriptor := sdk.SubagentDescriptor{
								ID:          callID,
								Provider:    "claude",
								Status:      "running",
								Title:       &title,
								Description: &desc,
								ToolCallID:  &tcCopy,
								CreatedAt:   now,
								UpdatedAt:   now,
							}
							sdk.RefreshSubagentSubtitle(&descriptor)
							s.subagents[callID] = descriptor
							extraEvents = append(extraEvents, map[string]any{
								"type":      "byspace_provider_subagents",
								"kind":      "upsert",
								"subagent":  descriptor,
								"updatedAt": now,
							})
						}
					}
				}
			}
		}

	case "user":
		if parent := parentToolUseID(ev); parent != "" {
			s.recordClaudeSubagentToolResultsLocked(parent, ev)
			if sub := s.markSubagentActiveLocked(parent); sub != nil {
				extraEvents = append(extraEvents, map[string]any{
					"type":      "byspace_provider_subagents",
					"kind":      "upsert",
					"subagent":  *sub,
					"updatedAt": time.Now().UTC().Format(time.RFC3339Nano),
				})
			}
			// Record what the child is doing on its parent's card. Without this the Task card shows
			// nothing but the final result, and a delegated task that runs for a minute looks stuck.
			extraEvents = append(extraEvents, s.subagentActivityEventsLocked(parent, ev)...)
			break
		}
		if msg, ok := ev["message"].(map[string]any); ok {
			if content, ok := msg["content"].([]any); ok {
				for _, rawBlock := range content {
					block, ok := rawBlock.(map[string]any)
					if !ok {
						continue
					}
					if block["type"] == "image" {
						// A provider image arrives inline as base64. The conversation renders an
						// image by path, so it is written out and shown as markdown — otherwise
						// the model's image output is received and never displayed.
						if markdown := s.materializeImageBlockLocked(block); markdown != "" {
							s.appendItemLocked(sdk.TimelineItem{
								Type: "assistant_message",
								Text: markdown,
							})
						}
						continue
					}
					if block["type"] != "tool_result" {
						continue
					}
					callID, _ := block["tool_use_id"].(string)
					isErr, _ := block["is_error"].(bool)
					status := "completed"
					if isErr {
						status = "failed"
					}
					if idx, ok := s.toolIndexByID[callID]; ok && idx >= 0 && idx < len(s.timeline) {
						item := &s.timeline[idx].Item
						commitTodo := !isErr && item.Status == "running" && strings.EqualFold(item.Name, "TodoWrite")
						applyClaudeToolResult(item, s.toolArgsByID[callID], block)
						if commitTodo {
							if snapshot := s.taskState.ObserveCall(callID, item.Name, toArgMap(s.toolArgsByID[callID])); snapshot != nil {
								extraEvents = append(extraEvents, s.todoTimelineEvent(snapshot)...)
							}
						}
					}
					// The Task* family reports the resulting state in a structured field, not in the
					// text content. Applied after the call's own bookkeeping so a failed call leaves
					// the list alone.
					if !isErr {
						if snapshot := s.taskState.ObserveResult(callID, claudeStructuredToolResult(msg)); snapshot != nil {
							extraEvents = append(extraEvents, s.todoTimelineEvent(snapshot)...)
						}
					}
					if sub, exists := s.subagents[callID]; exists && !s.nativeTasks && (sub.Kind == nil || *sub.Kind != "Workflow") {
						sub.Status = status
						sub.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
						s.subagents[callID] = sub
					}
					if event := s.observeClaudeWorkflowResultLocked(callID, block["content"], isErr); event != nil {
						extraEvents = append(extraEvents, event)
					}
					extraEvents = append(extraEvents, map[string]any{
						"type":       "tool_execution_end",
						"toolCallId": callID,
					})
				}
			}
		}

	case "control_request":
		reqID, _ := ev["request_id"].(string)
		if reqObj, ok := ev["request"].(map[string]any); ok {
			toolName, _ := reqObj["tool_name"].(string)
			if toolName == "" {
				toolName = "Tool Approval"
			}
			perm := map[string]any{
				"id": reqID, "provider": "claude", "name": toolName, "kind": "tool",
				"title": "Allow " + toolName + "?", "input": reqObj["input"],
				"metadata": map[string]any{"toolUseId": reqObj["tool_use_id"]},
			}
			if reqID != "" {
				s.pendingPermissions[reqID] = perm
				switch toolName {
				case "AskUserQuestion":
					perm["kind"] = "question"
					perm["title"] = "Question"
				case "ExitPlanMode":
					perm["kind"] = "plan"
					perm["title"] = "Plan"
					perm["description"] = "Review the proposed plan before implementation starts."
					perm["actions"] = []map[string]any{
						{"id": "dismiss", "label": "Dismiss", "behavior": "deny", "variant": "danger", "intent": "dismiss"},
						{"id": "implement", "label": "Implement", "behavior": "allow", "variant": "primary", "intent": "implement"},
					}
				}
				extraEvents = append(extraEvents, map[string]any{"type": "permission_requested", "request": perm})
			}
		}

	case "result":
		stale := s.staleClaudeResultLocked(ev)
		s.interruptedTurn = 0
		if stale || s.activeTurnID == "" {
			s.mu.Unlock()
			return
		}
		if sid, ok := ev["session_id"].(string); ok && sid != "" {
			s.sessionID = sid
		}
		clear(s.queuedMessages)
		s.captureClaudeResultLocked(ev)
		// A failed model call arrives as a result flagged is_error (or an error subtype) with no
		// assistant text. Settling it as a completed turn left the conversation looking finished
		// while the provider's own terminal held the only copy of the error.
		if failure, failed := claudeResultFailure(ev); failed {
			finishedTurnID := s.activeTurnID
			s.lastError = failure
			s.status = "idle"
			s.activeTurnID = ""
			s.notifyFinishLocked(errors.New(failure))
			extraEvents = append(extraEvents, map[string]any{
				"type":   "byspace_turn_failed",
				"turnId": finishedTurnID,
				"error":  failure,
			})
			break
		}
		if resTxt, ok := ev["result"].(string); ok && resTxt != "" && s.lastAssistantTextLocked() == "" {
			s.appendClaudeTextDeltaLocked("claude-result", 0, "assistant_message", resTxt)
			s.appendClaudeFinalTextLocked("claude-result", 0, "assistant_message", resTxt)
			extraEvents = append(extraEvents, map[string]any{"type": "message_end"})
		}
		s.status = "idle"
		s.activeTurnID = ""
		s.compactionOpen = false
		s.compactionIdx = -1
		s.notifyFinishLocked(nil)
		extraEvents = append(extraEvents, map[string]any{"type": "agent_end"})

	case "command_lifecycle":
		uuid, _ := ev["command_uuid"].(string)
		state, _ := ev["state"].(string)
		if state == "started" && uuid == s.mainMessageID {
			s.interruptedTurn = 0
		}
		if state != "queued" {
			delete(s.queuedMessages, uuid)
		}

	case "process_exit":
		s.status = "closed"
		s.notifyFinishLocked(fmt.Errorf("claude process exited"))
	}

	if claudeStreamNeedsTrailingFrame(ev) {
		extraEvents = append(s.flushFramesLocked(), extraEvents...)
	}
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	s.mu.Unlock()
	if evType == "process_exit" {
		s.failControls(fmt.Errorf("claude process exited"))
	}

	for _, fn := range subs {
		fn(ev)
		for _, ex := range extraEvents {
			fn(ex)
		}
	}
}

// AppendTimelineItem stores one item in the session's own timeline and returns the entry.
//
// It does not broadcast: the daemon emits the timeline event itself, so a provider cannot re-enter
// its own event loop. The entry deliberately carries no turn id — the daemon uses this for rows that
// belong to no turn, such as the system-error row a failed turn leaves behind.
func (s *ClaudeSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.appendItemLocked(sdk.LimitTimelineItemContent(item))
	s.sealClaudeTimelineEntryLocked(idx)
	return s.timeline[idx]
}

func (s *ClaudeSession) appendItemLocked(item sdk.TimelineItem) int {
	s.timeline = append(s.timeline, sdk.TimelineEntry{
		TurnID:    s.activeTurnID,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item:      item,
	})
	return len(s.timeline) - 1
}

// sealClaudeTimelineEntryLocked assigns one monotonic stream sequence to a completed row or delta.
func (s *ClaudeSession) sealClaudeTimelineEntryLocked(idx int) int {
	s.streamSeq++
	entry := &s.timeline[idx]
	if entry.Seq == 0 {
		entry.Seq = s.streamSeq
	}
	entry.SeqEnd = s.streamSeq
	return s.streamSeq
}

func (s *ClaudeSession) lastAssistantTextLocked() string {
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}

func (s *ClaudeSession) notifyFinishLocked(err error) {
	waiters := s.finishWaiters
	s.finishWaiters = nil
	for _, ch := range waiters {
		ch <- err
		close(ch)
	}
}

func (s *ClaudeSession) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *ClaudeSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.TimelineEntry, len(s.timeline))
	copy(out, s.timeline)
	return out
}

func (s *ClaudeSession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = make([]sdk.TimelineEntry, len(entries))
	copy(s.timeline, entries)
}

func (s *ClaudeSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAssistantTextLocked()
}

func (s *ClaudeSession) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.nextOptimisticMessageID = id
	s.mu.Unlock()
}

func (s *ClaudeSession) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError
}

// TurnToken returns "" for providers without an explicit turn token; the daemon then relies
// on its own turn id comparison.
func (s *ClaudeSession) TurnToken() string { return "" }

func (s *ClaudeSession) StreamSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.timeline)
}

func (s *ClaudeSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.activeTurnID, ""
}

func (s *ClaudeSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	s.mu.Lock()
	s.turnCounter++
	// The CLI deduplicates against the entire resumed transcript, not this process.
	providerMessageID := newClaudeSessionID()
	// The optimistic identity comes back on this row so the app can reconcile the bubble it rendered
	// optimistically instead of leaving a duplicate, and can settle the pending submission.
	optimisticMsgID := takeOptimisticMessageID(&s.nextOptimisticMessageID)
	s.providerMessageIDs[optimisticMsgID] = providerMessageID
	s.mainMessageID = providerMessageID
	s.queuedMessages = map[string]bool{providerMessageID: true}
	s.activeTurnID = fmt.Sprintf("turn_%d", s.turnCounter)
	turnID := s.activeTurnID
	s.status = "running"
	idx := s.appendItemLocked(userMessage(message, optimisticMsgID))
	s.sealClaudeTimelineEntryLocked(idx)
	userEvent := s.claudeTimelineEventLocked(idx)
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	s.mu.Unlock()

	for _, fn := range subs {
		fn(map[string]any{"type": "turn_start", "turnId": turnID})
		fn(userEvent)
	}

	content := []map[string]any{}
	if history := sdk.ChatHistoryText(ctx); history != "" {
		content = append(content, map[string]any{"type": "text", "text": history})
	}
	content = append(content, map[string]any{"type": "text", "text": message})
	content = append(content, encodeImagesForProtocol(sdk.ProtocolClaudeStream, images)...)
	return s.proc.SendRaw(map[string]any{
		"type": "user",
		"uuid": providerMessageID,
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	})
}

func (s *ClaudeSession) Steer(_ context.Context, message string, images []sdk.ImageContent) error {
	if err := s.denyClaudePermissionsForSteer(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.status != "running" || s.activeTurnID == "" {
		s.mu.Unlock()
		return errors.New("claude steering requires an active turn")
	}
	providerMessageID := newClaudeSessionID()
	optimisticMsgID := takeOptimisticMessageID(&s.nextOptimisticMessageID)
	s.providerMessageIDs[optimisticMsgID] = providerMessageID
	s.queuedMessages[providerMessageID] = true
	idx := s.appendItemLocked(userMessage(message, optimisticMsgID))
	s.sealClaudeTimelineEntryLocked(idx)
	userEvent := s.claudeTimelineEventLocked(idx)
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	s.mu.Unlock()
	for _, fn := range subs {
		fn(userEvent)
	}
	content := []map[string]any{{"type": "text", "text": message}}
	content = append(content, encodeImagesForProtocol(sdk.ProtocolClaudeStream, images)...)
	if err := s.proc.SendRaw(map[string]any{
		"type": "user", "uuid": providerMessageID, "priority": "next",
		"message": map[string]any{"role": "user", "content": content},
	}); err != nil {
		s.mu.Lock()
		delete(s.queuedMessages, providerMessageID)
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *ClaudeSession) Abort(ctx context.Context) error {
	s.mu.Lock()
	turnID := s.activeTurnID
	// Once the main message leaves the queue, withdrawing every steer still leaves work running.
	allWithdrawn := s.queuedMessages[s.mainMessageID]
	queued := make([]string, 0, len(s.queuedMessages))
	for id := range s.queuedMessages {
		queued = append(queued, id)
	}
	s.mu.Unlock()
	if turnID == "" {
		return nil
	}
	var withdrawalErr error
	for _, id := range queued {
		response, err := s.controlForTurn(ctx, turnID, "cancel_async_message", map[string]any{"message_uuid": id})
		cancelled, _ := response["cancelled"].(bool)
		s.mu.Lock()
		if s.activeTurnID != turnID {
			s.mu.Unlock()
			return withdrawalErr
		}
		if err == nil && cancelled {
			delete(s.queuedMessages, id)
		} else {
			allWithdrawn = false
			if s.queuedMessages[id] {
				if err == nil {
					err = errors.New("Claude did not cancel the queued message")
				}
				withdrawalErr = errors.Join(withdrawalErr, err)
			}
		}
		s.mu.Unlock()
	}
	if !allWithdrawn {
		// Interrupt stops active work but cannot remove messages still in Claude's queue.
		if _, err := s.controlForTurn(ctx, turnID, "interrupt", nil); err != nil || withdrawalErr != nil {
			return errors.Join(withdrawalErr, err)
		}
	}
	s.mu.Lock()
	if s.activeTurnID != turnID {
		s.mu.Unlock()
		return nil
	}
	if s.canceledMessageIDs == nil {
		s.canceledMessageIDs = make(map[string]bool)
		s.canceledTurnIDs = make(map[string]bool)
	}
	s.canceledTurnIDs[turnID] = true
	s.interruptedTurn = 0
	if !allWithdrawn {
		s.interruptedTurn = s.turnCounter
	}
	if s.mainMessageID != "" && !strings.HasPrefix(turnID, "auto-") {
		s.canceledMessageIDs[s.mainMessageID] = true
	}
	for _, id := range queued {
		s.canceledMessageIDs[id] = true
	}
	s.queuedMessages = make(map[string]bool)
	for requestID := range s.pendingPermissions {
		_ = s.proc.SendRaw(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype": "success", "request_id": requestID,
				"response": map[string]any{"behavior": "deny"},
			},
		})
	}
	s.pendingPermissions = make(map[string]map[string]any)
	updated := failRunningToolCalls(s.timeline, "Interrupted")
	events := s.interruptClaudeSubagentsLocked()
	for _, index := range updated {
		entry := &s.timeline[index]
		if entry.SeqEnd == 0 {
			entry.SeqEnd = entry.Seq
		}
		events = append(events, map[string]any{
			"type": "byspace_stream_timeline", "seq": entry.SeqEnd,
			"turnId": turnID, "item": entry.Item,
		})
	}
	s.status = "idle"
	s.activeTurnID = ""
	s.notifyFinishLocked(nil)
	if turnID != "" {
		events = append(events, map[string]any{
			"type": "byspace_turn_canceled", "turnId": turnID, "reason": "Interrupted",
		})
	}
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	s.mu.Unlock()
	for _, fn := range subs {
		for _, event := range events {
			fn(event)
		}
	}
	return nil
}

func (s *ClaudeSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	if s.status != "running" {
		s.mu.Unlock()
		return nil
	}
	ch := make(chan error, 1)
	s.finishWaiters = append(s.finishWaiters, ch)
	s.mu.Unlock()

	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *ClaudeSession) GetState(_ context.Context) (*sdk.SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &sdk.SessionState{
		SessionID:     s.sessionID,
		SessionFile:   s.sessionFile,
		ThinkingLevel: s.thinking,
		IsStreaming:   s.status == "running",
	}, nil
}

func (s *ClaudeSession) SetMode(ctx context.Context, modeID string) error {
	valid := false
	for _, mode := range GetProviderSpec("claude").Modes {
		if mode.ID == modeID {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("invalid mode %q for Claude", modeID)
	}
	if _, err := s.control(ctx, "set_permission_mode", map[string]any{"mode": modeID}); err != nil {
		return err
	}
	s.mu.Lock()
	s.modeID = modeID
	s.launchConfig.ModeID = modeID
	s.mu.Unlock()
	return nil
}

func (s *ClaudeSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	s.mu.Lock()
	previousModel := s.model
	fast, _ := s.launchConfig.FeatureValues["fast_mode"].(bool)
	ultracode, configuredUltra := s.launchConfig.FeatureValues["ultracode"].(bool)
	if value, ok := s.launchConfig.ProviderOptions["ultracode"].(bool); ok {
		ultracode, configuredUltra = value, true
	}
	s.mu.Unlock()
	var nativeModel any = modelID
	if modelID == "" || modelID == "default" {
		nativeModel = nil
	}
	if _, err := s.control(ctx, "set_model", map[string]any{"model": nativeModel}); err != nil {
		return nil, err
	}
	selected := &sdk.Model{Provider: provider, ID: modelID}
	s.mu.Lock()
	s.model = modelID
	s.launchConfig.Model = modelID
	s.mu.Unlock()
	settings := map[string]any{}
	fastSupported := ClaudeModelSupportsFastMode(modelID)
	if fast {
		settings["fastMode"] = fastSupported
	}
	previousUltra := ultracode && ClaudeModelSupportsUltracode(previousModel)
	nextUltra := ultracode && ClaudeModelSupportsUltracode(modelID)
	if configuredUltra && previousUltra != nextUltra {
		settings["ultracode"] = nextUltra
	}
	if len(settings) > 0 {
		if _, err := s.control(ctx, "apply_flag_settings", map[string]any{"settings": settings}); err != nil {
			// The model was acknowledged even when a dependent flag was refused.
			return selected, err
		}
	}
	if fast && !fastSupported {
		s.mu.Lock()
		values := make(map[string]any, len(s.launchConfig.FeatureValues))
		for key, value := range s.launchConfig.FeatureValues {
			values[key] = value
		}
		values["fast_mode"] = false
		s.launchConfig.FeatureValues = values
		callbacks := make([]func(map[string]any), 0, len(s.eventSubscribers))
		for _, callback := range s.eventSubscribers {
			callbacks = append(callbacks, callback)
		}
		s.mu.Unlock()
		for _, callback := range callbacks {
			callback(map[string]any{"type": "feature_values_changed", "values": map[string]any{"fast_mode": false}})
		}
	}
	return selected, nil
}

func (s *ClaudeSession) SetThinkingLevel(ctx context.Context, level string) error {
	switch level {
	case "low", "medium", "high", "xhigh":
	default:
		return fmt.Errorf("%w: claude thinking level %q applies on the next session", ErrSettingNeedsRestart, level)
	}
	if _, err := s.control(ctx, "apply_flag_settings", map[string]any{
		"settings": map[string]any{"effortLevel": level},
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.thinking = level
	s.mu.Unlock()
	return nil
}

// GetCommands returns the commands the CLI announced at startup.
//
// The two entry answer is what a session shows before its init message arrives; the init message
// carries the provider's own list, including the user's skills.
func (s *ClaudeSession) GetCommands(ctx context.Context) ([]sdk.SlashCommand, error) {
	s.mu.Lock()
	announced := len(s.commands) > 0
	s.mu.Unlock()
	if !announced {
		// The init message follows process start by a moment. Reading before it answered the two
		// commands below — a draft listing would show those and no skills at all. Bounded so a CLI
		// that never sends init cannot hold the request open.
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-s.commandsReady:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.commands) > 0 {
		out := make([]sdk.SlashCommand, len(s.commands))
		copy(out, s.commands)
		return out, nil
	}
	return []sdk.SlashCommand{
		{Name: "compact", Description: "Compact conversation history", Source: "builtin"},
		{Name: "clear", Description: "Clear conversation context", Source: "builtin"},
	}, nil
}

func (s *ClaudeSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions))
	for _, p := range s.pendingPermissions {
		out = append(out, p)
	}
	return out
}

func (s *ClaudeSession) RespondToPermission(requestID string, resp map[string]any) error {
	return s.RespondToPendingPermission(requestID, resp, nil)
}

func (s *ClaudeSession) RespondToPendingPermission(requestID string, resp, expected map[string]any) error {
	s.mu.Lock()
	pending := s.pendingPermissions[requestID]
	s.mu.Unlock()
	if pending == nil || expected != nil && !sdk.SamePermission(expected, pending) {
		return fmt.Errorf("no pending Claude permission request with id %q", requestID)
	}
	if err := s.proc.SendRaw(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype": "success", "request_id": requestID,
			"response": claudePermissionControlPayload(pending, resp),
		},
	}); err != nil {
		return err
	}
	s.mu.Lock()
	if sdk.SamePermission(s.pendingPermissions[requestID], pending) {
		delete(s.pendingPermissions, requestID)
	}
	s.mu.Unlock()
	s.emitClaudePermissionResolved(requestID, pending, resp)
	return nil
}

func (s *ClaudeSession) ListSubagents(parentAgentID string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshClaudeSidecarsLocked()
	out := make([]sdk.SubagentDescriptor, 0, len(s.subagents))
	for _, sub := range s.subagents {
		sub.ParentAgentID = parentAgentID
		out = append(out, sub)
	}
	return out
}

func (s *ClaudeSession) GetSubagent(parentAgentID, subagentID string) (sdk.SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshClaudeSidecarsLocked()
	sub, ok := s.subagents[subagentID]
	if ok {
		sub.ParentAgentID = parentAgentID
	}
	return sub, ok
}

func (s *ClaudeSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	id := s.nextSubID
	s.nextSubID++
	s.eventSubscribers[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.eventSubscribers, id)
		s.mu.Unlock()
	}
}

func (s *ClaudeSession) Close() error {
	return s.proc.Close()
}

// ListClaudeSessions discovers importable ~/.claude/projects/<project>/*.jsonl transcripts.
func ListClaudeSessions(claudeDirOverride, cwdFilter string, limit int) ([]sdk.ImportableSession, error) {
	root := strings.TrimSpace(claudeDirOverride)
	if root == "" {
		root = strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	}
	if root == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return []sdk.ImportableSession{}, nil
		}
		root = filepath.Join(h, ".claude")
	}
	if info, err := os.Stat(root); err == nil && !info.IsDir() {
		return nil, fmt.Errorf("Claude config directory is not a directory: %s", root)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	projectsDir := filepath.Join(root, "projects")
	if info, err := os.Stat(projectsDir); err != nil {
		if os.IsNotExist(err) {
			return []sdk.ImportableSession{}, nil
		}
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("Claude projects directory is not a directory: %s", projectsDir)
	}

	// A cwd filter can be answered by reading exactly one project directory: the SDK names it after the
	// path, and ClaudeProjectDir reproduces that encoding. Falling back to the full project scan when
	// the directory is absent keeps a filter from hiding sessions whose dir was named by an older SDK.
	rootIsProjectDir := false
	searchRoot := projectsDir
	if strings.TrimSpace(cwdFilter) != "" {
		if encoded := ClaudeProjectDir(cwdFilter, root); encoded != projectsDir {
			if _, statErr := os.Stat(encoded); statErr == nil {
				searchRoot = encoded
				rootIsProjectDir = true
			}
		}
	}
	if limit <= 0 {
		limit = 50
	}

	type cand struct {
		path  string
		mtime time.Time
	}
	var files []cand
	var scanErr error
	collectProjectDir := func(projectDir string) {
		entries, err := os.ReadDir(projectDir)
		if err != nil {
			scanErr = err
			return
		}
		// Claude places subagent sidecars under <sessionId>/subagents/agent-*.jsonl; scanning only
		// direct *.jsonl files inside each project directory avoids loading subagent transcripts into
		// the import picker.
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			fullPath := filepath.Join(projectDir, entry.Name())
			if info, statErr := os.Stat(fullPath); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
				files = append(files, cand{path: fullPath, mtime: info.ModTime()})
			}
		}
	}
	if rootIsProjectDir {
		collectProjectDir(searchRoot)
	} else if projectDirs, err := os.ReadDir(searchRoot); err == nil {
		for _, dirEntry := range projectDirs {
			projectPath := filepath.Join(searchRoot, dirEntry.Name())
			if info, statErr := os.Stat(projectPath); statErr == nil && info.IsDir() {
				collectProjectDir(projectPath)
			}
		}
	} else {
		scanErr = err
	}
	if scanErr != nil {
		return nil, scanErr
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mtime.After(files[j].mtime)
	})

	var matchesCwd func(string) bool
	if strings.TrimSpace(cwdFilter) != "" {
		matchesCwd = pathutil.EquivalenceMatcher(cwdFilter)
	}

	out := make([]sdk.ImportableSession, 0, limit)
	for _, f := range files {
		if len(out) >= limit {
			break
		}
		meta := parseClaudeSessionMeta(f.path, f.mtime)
		if len(meta.entries) == 0 {
			continue
		}
		if matchesCwd != nil && meta.cwd != "" && !matchesCwd(meta.cwd) {
			continue
		}
		// The handle is the session id the transcript records, which is what importing and
		// deduplicating an already-imported session key off. The file path was both unstable (the
		// encoded project directory moves with CLAUDE_CONFIG_DIR) and meaningless to the client.
		if meta.handle == "" {
			continue
		}
		titleCopy := meta.displayTitle()
		out = append(out, sdk.ImportableSession{
			Provider:         "claude",
			ProviderLabel:    "Claude Code",
			ProviderHandleID: meta.handle,
			Cwd:              meta.cwd,
			Title:            titleCopy,
			LastActivityAt:   f.mtime.UTC().Format(time.RFC3339Nano),
		})
	}
	return out, nil
}

// Claude uses snake_case file arguments. Preserve the native input for permission
// responses and translate only the fields read by the shared card builder.
func claudeToolDetail(name string, input, result any) map[string]any {
	if args, ok := input.(map[string]any); ok && args["file_path"] != nil {
		switch name {
		case "Write", "Read", "Edit":
			input = map[string]any{
				"path": args["file_path"], "content": args["content"],
				"oldText": args["old_string"], "newText": args["new_string"],
			}
		}
	}
	return sdk.BuildToolCallDetail(name, input, result)
}

func applyClaudeToolResult(item *sdk.TimelineItem, input any, block map[string]any) {
	item.Status = "completed"
	item.Detail = claudeToolDetail(item.Name, input, block["content"])
	if block["is_error"] == true {
		item.Status = "failed"
		item.Error = fmt.Sprint(block["content"])
	}
}

// LoadClaudeTimelineFromJSONL parses a Claude Code transcript file into TimelineEntry items.
func LoadClaudeTimelineFromJSONL(filePath string) ([]sdk.TimelineEntry, error) {
	entries, _, _ := parseClaudeJSONLMeta(filePath, time.Now())
	return entries, nil
}

// LoadClaudeTranscript returns the replayable entries plus the cwd and title the transcript recorded.
//
// Importing needs all three at once: the entries seed the timeline, the cwd decides which workspace
// the agent belongs to, and the title is what the sidebar shows before the first turn.
func LoadClaudeTranscript(filePath string) ([]sdk.TimelineEntry, string, string, error) {
	entries, cwd, title := parseClaudeJSONLMeta(filePath, time.Now())
	return entries, cwd, title, nil
}

// ReadClaudeImport reads the native identity and replay from the same transcript.
// A caller-supplied filename is not a native session ID.
func ReadClaudeImport(filePath string) (sdk.ImportableSession, []sdk.TimelineEntry, error) {
	meta := parseClaudeSessionMeta(filePath, time.Now())
	if strings.TrimSpace(meta.handle) == "" {
		return sdk.ImportableSession{}, nil, fmt.Errorf("Claude transcript has no native session ID: %s", filePath)
	}
	return sdk.ImportableSession{Provider: "claude", ProviderLabel: "Claude", ProviderHandleID: meta.handle, Cwd: meta.cwd, Title: meta.displayTitle()}, meta.entries, nil
}

// claudeSessionMeta is everything the import sheet shows for one transcript.
//
// The handle is the session id, not the file path: the file lives under an encoded directory the
// client never sees, and importing by path made the picker row ids depend on where Claude happened
// to write the transcript.
type claudeSessionMeta struct {
	entries []sdk.TimelineEntry
	cwd     string
	// handle is the sessionId the transcript records. Empty when the file never carried one.
	handle string
	title  string
	// customTitle and aiTitle are the names Claude itself assigned; they win over the first prompt.
	customTitle string
	aiTitle     string
	firstPrompt string
}

func parseClaudeJSONLMeta(filePath string, fallbackTime time.Time) ([]sdk.TimelineEntry, string, string) {
	meta := parseClaudeSessionMeta(filePath, fallbackTime)
	return meta.entries, meta.cwd, meta.displayTitle()
}

// displayTitle is the name the import sheet shows: Claude's own title when the transcript has one,
// the first prompt otherwise. The file-reading pass finds the prompt first, so preferring the real
// title has to happen here rather than at the moment each line is read.
func (m claudeSessionMeta) displayTitle() string {
	for _, candidate := range []string{m.customTitle, m.aiTitle, m.firstPrompt} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	if m.handle != "" {
		short := m.handle
		if len(short) > 8 {
			short = short[:8]
		}
		return "Claude session " + short
	}
	return "Claude Session"
}

// parseClaudeSessionMeta reads one transcript into both the replayable entries and the descriptor
// the import sheet needs.
func parseClaudeSessionMeta(filePath string, fallbackTime time.Time) claudeSessionMeta {
	var meta claudeSessionMeta
	type pendingCall struct {
		index int
		input any
	}
	pending := make(map[string]pendingCall)
	f, err := os.Open(filePath)
	if err != nil {
		return meta
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var row map[string]any
		if json.Unmarshal(sc.Bytes(), &row) != nil {
			continue
		}
		if sidechain, _ := row["isSidechain"].(bool); sidechain {
			continue
		}
		if c, ok := row["cwd"].(string); ok && c != "" && meta.cwd == "" {
			meta.cwd = c
		}
		if id, ok := row["sessionId"].(string); ok && id != "" && meta.handle == "" {
			meta.handle = id
		}
		rType, _ := row["type"].(string)
		// Two record kinds carry a name and no message: they are how Claude stores the title the
		// user or the model gave the session.
		switch rType {
		case "custom-title":
			if t, ok := row["customTitle"].(string); ok && strings.TrimSpace(t) != "" {
				meta.customTitle = strings.TrimSpace(t)
			}
			continue
		case "ai-title":
			if t, ok := row["aiTitle"].(string); ok && strings.TrimSpace(t) != "" {
				meta.aiTitle = strings.TrimSpace(t)
			}
			continue
		}
		// The timestamp is not always a string: some transcripts carry an epoch number, and an
		// unparseable one used to be dropped silently — every message then got the same fallback time
		// and the imported transcript had no ordering.
		ts := replaytime.Normalize(row["timestamp"])
		if ts == "" {
			ts = fallbackTime.UTC().Format(time.RFC3339Nano)
		}
		msg, _ := row["message"].(map[string]any)
		if msg == nil {
			continue
		}
		switch rType {
		case "user":
			var txt string
			switch content := msg["content"].(type) {
			case string:
				txt = content
			case []any:
				parts := make([]string, 0, len(content))
				for _, rawBlock := range content {
					block, _ := rawBlock.(map[string]any)
					switch block["type"] {
					case "tool_result":
						id, _ := block["tool_use_id"].(string)
						if call, ok := pending[id]; ok {
							applyClaudeToolResult(&meta.entries[call.index].Item, call.input, block)
							delete(pending, id)
						}
					case "text":
						if text, _ := block["text"].(string); text != "" {
							parts = append(parts, text)
						}
					}
				}
				txt = strings.Join(parts, "\n")
			}
			txt = sdk.StripChatHistory(txt)
			if txt != "" {
				if meta.firstPrompt == "" {
					meta.firstPrompt = txt
				}
				messageID, _ := row["uuid"].(string)
				meta.entries = append(meta.entries, sdk.TimelineEntry{
					Seq:       len(meta.entries) + 1,
					Timestamp: ts,
					Item:      sdk.TimelineItem{Type: "user_message", MessageID: messageID, Text: txt},
				})
			}
		case "assistant":
			// The native transcript has the synthetic message but not the daemon's result row.
			failure := claudeSyntheticFailure(row, msg)
			if blocks, ok := msg["content"].([]any); ok {
				for _, bRaw := range blocks {
					b, ok := bRaw.(map[string]any)
					if !ok {
						continue
					}
					switch b["type"] {
					case "tool_use":
						id, _ := b["id"].(string)
						name, _ := b["name"].(string)
						if id == "" || name == "" {
							continue
						}
						pending[id] = pendingCall{index: len(meta.entries), input: b["input"]}
						meta.entries = append(meta.entries, sdk.TimelineEntry{
							Seq: len(meta.entries) + 1, Timestamp: ts,
							Item: sdk.TimelineItem{Type: "tool_call", CallID: id, Name: name, Status: "running",
								Detail: claudeToolDetail(name, b["input"], nil)},
						})
					case "text":
						if t, _ := b["text"].(string); t != "" {
							if failure {
								t = sdk.SystemErrorPrefix + " " + strings.TrimSpace(t)
							}
							meta.entries = append(meta.entries, sdk.TimelineEntry{
								Seq:       len(meta.entries) + 1,
								Timestamp: ts,
								Item:      sdk.TimelineItem{Type: "assistant_message", Text: t},
							})
						}
					}
				}
			}
		}
	}
	return meta
}

// parentToolUseID returns the subagent a message came from, or "".
//
// Claude's stream-json marks every message produced inside a subagent with the id of the Task
// call that spawned it. The node implementation routes those through a sidechain tracker for
// exactly this reason: without the marker they look like ordinary turns and the user sees a
// delegated task as the parent agent doing unrelated work.
func parentToolUseID(ev map[string]any) string {
	if raw, ok := ev["parent_tool_use_id"]; ok {
		if parent, isString := raw.(string); isString {
			return strings.TrimSpace(parent)
		}
	}
	if event, ok := ev["event"].(map[string]any); ok {
		if parent, isString := event["parent_tool_use_id"].(string); isString {
			return strings.TrimSpace(parent)
		}
	}
	// The field also appears inside the message body depending on the CLI version.
	if msg, ok := ev["message"].(map[string]any); ok {
		if parent, isString := msg["parent_tool_use_id"].(string); isString {
			return strings.TrimSpace(parent)
		}
	}
	return ""
}

// markSubagentActiveLocked keeps a subagent's status current without touching the main
// timeline. The caller holds s.mu.
//
// The Subagents panel needs to know the delegated task is still working; the conversation needs
// to not show it.
func (s *ClaudeSession) markSubagentActiveLocked(parentToolUseID string) *sdk.SubagentDescriptor {
	sub, exists := s.subagents[parentToolUseID]
	if !exists {
		// A subagent whose Task call we never saw start: record it so its activity is not lost,
		// with a placeholder title until something better arrives.
		title := "Subagent"
		sub = sdk.SubagentDescriptor{
			ID: parentToolUseID, Provider: "claude", Status: "running", Title: &title,
		}
	}
	if sub.Status != "running" {
		sub.Status = "running"
	}
	// The subtitle is rebuilt on every activity so it fills in as the subagent reports its model
	// and token usage; the first upsert only knows the title.
	sdk.RefreshSubagentSubtitle(&sub)
	s.subagents[parentToolUseID] = sub
	descriptor := sub
	return &descriptor
}

// materializeImageBlockLocked writes an inline provider image and returns markdown for it.
// The caller holds s.mu.
//
// Returns "" when the block is not a usable image: a broken block must not stop the turn, and an
// empty markdown image would render as a broken picture.
func (s *ClaudeSession) materializeImageBlockLocked(block map[string]any) string {
	source, _ := block["source"].(map[string]any)
	data, _ := source["data"].(string)
	mimeType, _ := source["media_type"].(string)
	// The renderer is shared with the other providers so the markdown escaping and the disk materialization
	// cannot drift between them — this code used to hand-roll both.
	markdown, ok := imageout.RenderAsMarkdown(imageout.ProviderImage{
		Data:     data,
		MimeType: mimeType,
		AltText:  imageAltText(mimeType),
	}, s.homeDir)
	if !ok {
		return ""
	}
	return markdown
}

// toArgMap reads a tool input as a map.
//
// Claude sends `input` as a JSON object; anything else (a null, a string) means the tool has no
// structured arguments, and the task-state observer simply sees an empty map.
func toArgMap(value any) map[string]any {
	if record, ok := value.(map[string]any); ok {
		return record
	}
	return map[string]any{}
}

// todoTimelineEvent records a task-list snapshot in the timeline and returns the event to broadcast.
//
// A snapshot replaces the previous one rather than appending: the panel shows one list, and a run of
// TodoWrite calls would otherwise leave a stack of stale lists in the transcript.
func (s *ClaudeSession) todoTimelineEvent(snapshot *taskstate.Snapshot) []map[string]any {
	items := make([]sdk.TaskItem, 0, len(snapshot.Items))
	for _, item := range snapshot.Items {
		items = append(items, sdk.TaskItem{
			Text:       item.Text,
			Completed:  item.Completed,
			ID:         item.ID,
			Status:     item.Status,
			ActiveForm: item.ActiveForm,
		})
	}

	index := len(s.timeline) - 1
	if index < 0 || s.timeline[index].Item.Type != "todo" {
		index = s.appendItemLocked(sdk.TimelineItem{Type: "todo", Items: items})
	} else {
		s.timeline[index].Item.Items = items
	}
	s.sealClaudeTimelineEntryLocked(index)
	entry := s.timeline[index]
	return []map[string]any{{
		"type": "timeline",
		// The protocol's todo branch carries `items`, not a nested `detail`. Sending detail made the
		// item fail validation, which drops the whole timeline response rather than just this row.
		"item": map[string]any{
			"type":      "todo",
			"items":     items,
			"seq":       entry.Seq,
			"turnId":    entry.TurnID,
			"timestamp": entry.Timestamp,
		},
	}}
}

// claudeStructuredToolResult reads the structured result Claude attaches to a tool_result message.
//
// `toolUseResult` (and the snake_case spelling in older transcripts) carries the task tools' parsed
// output; the text content of the block is the human-readable form and has no ids in it.
func claudeStructuredToolResult(row map[string]any) map[string]any {
	for _, key := range []string{"toolUseResult", "tool_use_result"} {
		if record, ok := row[key].(map[string]any); ok {
			return record
		}
	}
	return map[string]any{}
}

// subagentActivityEventsLocked turns a sub-agent message into activity lines and card updates.
//
// Ported from the sidechain tracker's handleMessage. Only the tool-using parts become lines: a child's
// assistant prose is not an action, and printing it would fill the log with the model's narration.
func (s *ClaudeSession) subagentActivityEventsLocked(parentToolUseID string, ev map[string]any) []map[string]any {
	msg, ok := ev["message"].(map[string]any)
	if !ok {
		return nil
	}
	content, ok := msg["content"].([]any)
	if !ok {
		return nil
	}

	var events []map[string]any
	for _, rawBlock := range content {
		block, ok := rawBlock.(map[string]any)
		if !ok {
			continue
		}
		if block["type"] == "tool_result" {
			continue
		}
		if block["type"] != "tool_use" {
			continue
		}
		name, _ := block["name"].(string)
		input, _ := block["input"].(map[string]any)
		// The same display model the parent's own cards use, so the trace reads consistently.
		display := activity.BuildDisplayModel(name, sdk.BuildToolCallDetail(name, input, nil), nil)
		summary := ""
		if display.HasSummary {
			summary = display.Summary
			// The parent card is not the tool card: it is a compact list of what the child did. A long
			// command or path would dominate it.
			if len(summary) > 120 {
				summary = summary[:117] + "..."
			}
		}
		log := s.subagentLogs.AppendTool(parentToolUseID, display.DisplayName, summary)
		events = append(events, s.subagentCardEventsLocked(parentToolUseID, log)...)
	}
	return events
}

// subagentCardEventsLocked updates the parent's Task card with the current log.
func (s *ClaudeSession) subagentCardEventsLocked(parentToolUseID, log string) []map[string]any {
	idx, ok := s.toolIndexByID[parentToolUseID]
	if !ok || idx < 0 || idx >= len(s.timeline) {
		return nil
	}
	item := &s.timeline[idx].Item
	detail, ok := item.Detail.(map[string]any)
	if !ok || detail == nil {
		detail = map[string]any{"type": "sub_agent"}
	}
	detail["log"] = log
	item.Detail = detail
	return []map[string]any{{
		"type": "timeline",
		"item": map[string]any{
			"type":      "tool_call",
			"name":      item.Name,
			"callId":    item.CallID,
			"status":    item.Status,
			"detail":    detail,
			"seq":       s.timeline[idx].Seq,
			"turnId":    s.timeline[idx].TurnID,
			"timestamp": s.timeline[idx].Timestamp,
		},
	}}
}

// imageAltText names an image for its alt text.
//
// The media type makes the alt useful to a screen reader and to a client that cannot load the image: "Generated png
// image" says more than "Generated image".
func imageAltText(mimeType string) string {
	if trimmed := strings.TrimSpace(strings.TrimPrefix(mimeType, "image/")); trimmed != "" && trimmed != mimeType {
		return "Generated " + trimmed + " image"
	}
	return "Generated image"
}

// RewindCapabilities reports what this provider can rewind.
func (s *ClaudeSession) RewindCapabilities() RewindCapabilities {
	return RewindCapabilities{Conversation: true, Files: true}
}

// RewindConversation forks the transcript up to a message and continues in the fork.
//
// Ported from claude/rewind.ts, but implemented at the file level: the SDK's `forkSession` is a JS function, not a daemon
// call, and the CLI protocol has no equivalent. What the function actually does is read the transcript, keep the entries
// up to the message, give each a fresh uuid, and write a new file — all of which is available here.
//
// The session id changes, because Claude identifies a conversation by its transcript file. Handing the client the new id
// is what makes the next prompt continue in the fork instead of appending to the original.
func (s *ClaudeSession) RewindConversation(ctx context.Context, messageID string) error {
	prepared, err := s.prepareClaudeConversationRewind(ctx, messageID)
	if err != nil {
		return sdk.RewindRefused{Err: err}
	}
	committed := false
	defer func() {
		if !committed {
			_ = prepared.proc.Close()
		}
	}()
	if err := s.commitClaudeConversationRewind(prepared); err != nil {
		return err
	}
	committed = true
	return nil
}

type claudePreparedConversationRewind struct {
	proc            *jsonl.Process
	sessionID       string
	sessionFile     string
	hasConversation bool
}

// prepareClaudeConversationRewind leaves the running process untouched until native file rewind
// has succeeded. Closing it first made a failed combined rewind destroy the still-valid session.
func (s *ClaudeSession) prepareClaudeConversationRewind(ctx context.Context, messageID string) (*claudePreparedConversationRewind, error) {
	trimmed := strings.TrimSpace(messageID)
	if trimmed == "" {
		return nil, errors.New("rewind needs a message id")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	sessionID := s.sessionID
	sessionFile := s.sessionFile
	configDir := s.configDir
	launch := s.launchConfig
	command := s.command
	s.mu.Unlock()
	if sessionID == "" {
		return nil, errors.New("Claude session is not ready for rewind")
	}
	forkedID, forkedFile, err := forkClaudeSession(configDir, sessionID, sessionFile, trimmed)
	if err != nil {
		return nil, err
	}
	hasConversation := claudeForkHasConversation(forkedFile)
	if hasConversation {
		launch.SessionHandle = forkedID
	} else {
		launch.SessionHandle = ""
	}
	args, err := buildClaudeLaunchArgs(launch)
	if err != nil {
		return nil, err
	}
	proc, err := jsonl.Start(jsonl.LaunchConfig{
		Command: command,
		Args:    args,
		Cwd:     launch.Cwd,
		Env: append(append([]string{}, launch.Env...),
			"CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true",
			"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1",
		),
	})
	if err != nil {
		return nil, err
	}
	proc.OnEvent(func(ev map[string]any) { s.handleProcessEvent(proc, ev) })
	return &claudePreparedConversationRewind{
		proc: proc, sessionID: forkedID, sessionFile: forkedFile, hasConversation: hasConversation,
	}, nil
}

func (s *ClaudeSession) commitClaudeConversationRewind(prepared *claudePreparedConversationRewind) error {
	s.mu.Lock()
	oldProc := s.proc
	sessionID := s.sessionID
	sessionFile := s.sessionFile
	s.interruptedTurn = 0
	s.proc = prepared.proc
	s.lastAccountUsage = nil
	s.accountUsageInvalid = false
	s.sessionID = prepared.sessionID
	s.sessionFile = prepared.sessionFile
	if !prepared.hasConversation {
		s.sessionFile = ""
	}
	s.status = "idle"
	s.queuedMessages = make(map[string]bool)
	s.mu.Unlock()
	if err := oldProc.Close(); err != nil {
		_ = prepared.proc.Close()
		s.mu.Lock()
		s.proc = oldProc
		s.sessionID = sessionID
		s.sessionFile = sessionFile
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *ClaudeSession) RewindConversationAndFiles(ctx context.Context, messageID string) error {
	prepared, err := s.prepareClaudeConversationRewind(ctx, messageID)
	if err != nil {
		return sdk.RewindRefused{Err: err}
	}
	committed := false
	defer func() {
		if !committed {
			_ = prepared.proc.Close()
		}
	}()
	if err := s.RewindFiles(ctx, messageID); err != nil {
		return err
	}
	if err := s.commitClaudeConversationRewind(prepared); err != nil {
		return err
	}
	committed = true
	return nil
}

// TreeEntryForMessage maps either BySpace message identity to Claude's transcript uuid.
func (s *ClaudeSession) TreeEntryForMessage(messageID string) (string, bool) {
	trimmed := strings.TrimSpace(messageID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if providerMessageID := s.providerMessageIDs[trimmed]; providerMessageID != "" {
		return providerMessageID, true
	}
	for _, entry := range s.timeline {
		if entry.Item.Type != "user_message" ||
			(entry.Item.MessageID != trimmed && entry.Item.OptimisticMessageID != trimmed) {
			continue
		}
		if providerMessageID := s.providerMessageIDs[entry.Item.OptimisticMessageID]; providerMessageID != "" {
			return providerMessageID, true
		}
		if providerMessageID := s.providerMessageIDs[entry.Item.MessageID]; providerMessageID != "" {
			return providerMessageID, true
		}
	}
	// Imported sessions already carry Claude's native uuid.
	return trimmed, trimmed != ""
}

// claudeEffortArg maps a thinking option onto Claude's --effort values.
//
// Claude's own scale is low..max. "off", "default" and "ultracode" are BySpace option ids, not
// effort levels: passing them as --effort makes the CLI reject the launch.
func claudeEffortArg(thinking string) string {
	switch strings.TrimSpace(thinking) {
	case "ultracode":
		return "xhigh"
	case "low", "medium", "high", "xhigh", "max":
		return strings.TrimSpace(thinking)
	}
	return ""
}

// captureClaudeUsageLocked stores the token accounting from one assistant message.
//
// The composer's context ring reads this. Claude reports it per message: the prompt the model just
// saw is fresh input plus cache creation plus cache read, and that sum is what "context used" means
// here — reading only input_tokens showed a full 1M window as almost empty.
//
// Caller holds s.mu.
func (s *ClaudeSession) captureClaudeUsageLocked(ev map[string]any) {
	message, _ := ev["message"].(map[string]any)
	usage, _ := message["usage"].(map[string]any)
	if usage == nil {
		return
	}
	prompt := intField(usage, "input_tokens") +
		intField(usage, "cache_creation_input_tokens") +
		intField(usage, "cache_read_input_tokens")
	output := intField(usage, "output_tokens")
	if prompt == 0 && output == 0 {
		return
	}
	used := prompt
	entry := &sdk.AgentUsage{
		InputTokens:             prompt,
		CachedInputTokens:       intField(usage, "cache_read_input_tokens"),
		OutputTokens:            output,
		ContextWindowUsedTokens: &used,
	}
	if max := claudeContextWindowMaxTokens(s.model); max > 0 {
		entry.ContextWindowMaxTokens = &max
	}
	if s.lastUsage != nil {
		entry.TotalCostUSD = s.lastUsage.TotalCostUSD
	}
	s.lastUsage = entry
}

// captureClaudeResultLocked reads the turn total the CLI prints on its result event.
//
// It carries the cost and, on a turn that produced no assistant message we could read, the usage
// itself; the per-message numbers win because they describe the last request rather than the sum of
// the turn.
//
// Caller holds s.mu.
func (s *ClaudeSession) captureClaudeResultLocked(ev map[string]any) {
	cost, _ := ev["total_cost_usd"].(float64)
	if s.lastUsage == nil {
		if usage, ok := ev["usage"].(map[string]any); ok {
			prompt := intField(usage, "input_tokens") +
				intField(usage, "cache_creation_input_tokens") +
				intField(usage, "cache_read_input_tokens")
			output := intField(usage, "output_tokens")
			if prompt > 0 || output > 0 {
				used := prompt
				entry := &sdk.AgentUsage{
					InputTokens:             prompt,
					CachedInputTokens:       intField(usage, "cache_read_input_tokens"),
					OutputTokens:            output,
					ContextWindowUsedTokens: &used,
				}
				if max := claudeContextWindowMaxTokens(s.model); max > 0 {
					entry.ContextWindowMaxTokens = &max
				}
				s.lastUsage = entry
			}
		}
	}
	if s.lastUsage != nil {
		s.lastUsage.TotalCostUSD = cost
	}
}

// claudeContextWindowMaxTokens returns the manifest's window for a model, or 0 when unknown.
func claudeContextWindowMaxTokens(modelID string) int {
	normalized := normalizeClaudeModelID(modelID)
	for _, entry := range claudeModelManifest {
		if entry.ID == normalized {
			return entry.ContextWindowMaxTokens
		}
	}
	return 0
}

// Usage reports the token accounting from the most recent request.
func (s *ClaudeSession) Usage(_ context.Context) *sdk.AgentUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastUsage == nil {
		return nil
	}
	usage := *s.lastUsage
	return &usage
}

// intField reads a numeric JSON field.
func intField(m map[string]any, key string) int {
	switch value := m[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	}
	return 0
}

// claudeRootOnlyCommands must run at the top level, so they stay out of inline autocomplete.
// Ported from claude/agent.ts CLAUDE_ROOT_ONLY_COMMANDS.
var claudeRootOnlyCommands = map[string]bool{
	"clear": true, "compact": true, "context": true, "debug": true, "extra-usage": true,
	"heapdump": true, "init": true, "loop": true, "schedule": true, "usage": true,
}

// claudeCommandsFromInit reads the slash commands the CLI announced on its init message.
//
// The init list also carries the CLI's internal commands: Claude Code reserves the `__` prefix for its
// own server-launched sessions, and a user cannot run those from a BySpace agent. The CLI exposes
// commands and skills as one flat list with no source metadata, so everything that is not a root-only
// command is treated as a skill — that is what the composer's inline "/" filter keys on.
func claudeCommandsFromInit(ev map[string]any) []sdk.SlashCommand {
	if subtype, _ := ev["subtype"].(string); subtype != "init" {
		return nil
	}
	names, _ := ev["slash_commands"].([]any)
	commands := make([]sdk.SlashCommand, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, raw := range names {
		name, ok := raw.(string)
		if !ok {
			continue
		}
		name = strings.TrimPrefix(strings.TrimSpace(name), "/")
		if name == "" || strings.HasPrefix(name, "__") || seen[name] {
			continue
		}
		seen[name] = true
		kind := "skill"
		if claudeRootOnlyCommands[name] {
			kind = "command"
		}
		commands = append(commands, sdk.SlashCommand{
			Name:   name,
			Kind:   kind,
			Source: "command",
		})
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	return commands
}

// claudeResultFailure reports whether a `result` event describes a failed turn.
//
// The CLI flags one with `is_error: true` and an error subtype (`error_during_execution`,
// `error_max_turns`); `result` then holds the provider's own message, which is what the user
// should see rather than a generic sentence.
func claudeResultFailure(ev map[string]any) (string, bool) {
	isError, _ := ev["is_error"].(bool)
	subtype, _ := ev["subtype"].(string)
	failed := isError || strings.HasPrefix(strings.ToLower(strings.TrimSpace(subtype)), "error")
	if !failed {
		return "", false
	}
	if text, _ := ev["result"].(string); strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text), true
	}
	if subtype != "" {
		return subtype, true
	}
	return "the model call failed", true
}
