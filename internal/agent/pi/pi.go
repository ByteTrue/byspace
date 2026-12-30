package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/activity"
	"github.com/ByteTrue/byspace/internal/agent/jsonl"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/execres"
)

var leadingMagicTagRe = regexp.MustCompile(`^§[0-9]+§[ \t]*`)

// stripLeadingSectionTag removes a leading "§<digits>§ " prefix if present.
// It returns (cleaned, true) only while s is still an unclosed prefix like "§" or "§12".
func stripLeadingSectionTag(s string) (string, bool) {
	const prefix = "§"
	if !strings.HasPrefix(s, prefix) {
		return s, false
	}
	rest := s[len(prefix):]
	if rest == "" {
		return "", true
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 {
		return s, false
	}
	if i == len(rest) {
		return "", true
	}
	if !strings.HasPrefix(rest[i:], prefix) {
		return s, false
	}
	after := rest[i+len(prefix):]
	if len(after) > 0 && after[0] == ' ' {
		after = after[1:]
	}
	return after, false
}

// The agent-facing types live in internal/agent/sdk so every provider shares one definition;
// these aliases keep the pi-local spelling for call sites that predate the move.
type (
	ImageContent       = sdk.ImageContent
	PromptImage        = sdk.PromptImage
	Model              = sdk.Model
	SessionState       = sdk.SessionState
	SessionStats       = sdk.SessionStats
	AgentUsage         = sdk.AgentUsage
	SlashCommand       = sdk.SlashCommand
	TimelineItem       = sdk.TimelineItem
	TimelineEntry      = sdk.TimelineEntry
	SubagentDescriptor = sdk.SubagentDescriptor
)

// LaunchOptions configures how the Pi subprocess is started.
type LaunchOptions struct {
	Command          string
	Args             []string
	Cwd              string
	Env              []string
	ProtocolMode     string // "rpc" (default) or "rpc-ui"
	Model            string
	ThinkingOptionID string
	Session          string
	NoSession        bool
	RequireStop      bool
	RequireToolGuard bool
	ExtensionPaths   []string
	HomeDir          string
	RPCTimeout       time.Duration
	ExtensionTimeout time.Duration
}

const (
	defaultPiRPCTimeout       = 60 * time.Second
	defaultPiExtensionTimeout = 30 * time.Second
)

// BuildLaunchArgs constructs the command and argument slice matching buildPiLaunch in runtime.ts.
func BuildLaunchArgs(opts LaunchOptions) (string, []string) {
	cmd := strings.TrimSpace(opts.Command)
	if cmd == "" {
		cmd = strings.TrimSpace(os.Getenv("PI_COMMAND"))
	}
	if cmd == "" {
		cmd = strings.TrimSpace(os.Getenv("PI_ACP_PI_COMMAND"))
	}
	if cmd == "" {
		cmd = "pi"
	}
	// A desktop daemon does not inherit the shell PATH, and Pi 1.5.1+ installs its launcher under
	// ~/.pi. Resolve a bare name through the standard install dirs so the catalog probe, auto-naming
	// and direct launches find the same binary that availability detection reports.
	if resolved := execres.LookupEnv(cmd, opts.Env); resolved != "" {
		cmd = resolved
	}

	argv := append([]string(nil), opts.Args...)
	mode := opts.ProtocolMode
	if mode == "" {
		mode = "rpc"
	}
	if !hasModeFlag(argv) {
		argv = append(argv, "--mode", mode)
	}
	if opts.Model != "" && opts.Model != "default" {
		argv = append(argv, "--model", opts.Model)
	}
	if opts.ThinkingOptionID != "" {
		argv = append(argv, "--thinking", opts.ThinkingOptionID)
	}
	if opts.NoSession {
		argv = append(argv, "--no-session")
	} else if opts.Session != "" {
		argv = append(argv, "--session", opts.Session)
	}
	for _, ext := range opts.ExtensionPaths {
		if ext != "" {
			argv = append(argv, "--extension", ext)
		}
	}
	// Pi's --approve trusts project resources (including tool approval extensions) for this run.
	if !hasApproveFlag(argv) {
		argv = append(argv, "--approve")
	}
	return cmd, argv
}

func hasModeFlag(argv []string) bool {
	for _, a := range argv {
		if a == "--mode" || strings.HasPrefix(a, "--mode=") {
			return true
		}
	}
	return false
}

func hasApproveFlag(argv []string) bool {
	for _, a := range argv {
		switch a {
		case "--approve", "-a", "--no-approve", "-na":
			return true
		}
	}
	return false
}

type piTreeEntryCapture struct {
	id   string
	text string
}

// Session wraps a running Pi RPC process and tracks its live timeline and run state.
type Session struct {
	proc *jsonl.Process

	mu                      sync.Mutex
	status                  string // "idle" | "running" | "error" | "closed"
	lastError               string
	turnCounter             int
	streamSeq               int
	activeTurnID            string
	turnToken               string
	turnStartedAt           string
	activeMessageID         string
	nextOptimisticMessageID string
	streamedInTurn          bool
	reviewTurn              bool
	reviewText              string
	// turnError is the failure carried by the last assistant message of the running turn, if any.
	turnError            string
	requireStop          bool
	guardDescription     string
	abortRequested       bool
	pendingPromptID      string
	promptSawAgent       bool
	modelInput           []string
	promptImages         sdk.PromptImages
	activeCompactionID   int
	homeDir              string
	timeline             []TimelineEntry
	activeTextIdx        int
	activeThinkIdx       int
	activeThinkStart     time.Time
	toolIndexByID        map[string]int
	toolArgsByID         map[string]any
	pendingPermissions   map[string]map[string]any
	subagents            map[string]SubagentDescriptor
	subagentRunIDs       map[string]string
	subagentActiveRuns   map[string]string
	subagentTerminalRuns map[string]string
	backgroundTasks      []BackgroundTerminalTask
	backgroundError      string
	backgroundChecked    bool
	backgroundStopMu     sync.Mutex
	commandWaiters       map[string]chan commandResult
	treeEntryCaptures    []piTreeEntryCapture
	ready                bool
	rpcTimeout           time.Duration
	extensionTimeout     time.Duration
	cleanup              func()
	finishWaiters        []chan error
	eventSubscribers     map[int]func(map[string]any)
	nextSubID            int
	// frames holds streamed updates until they go out, merged as Node merged them; an update gets its
	// seq when it goes out, so consecutive frames carry consecutive seqs (see sdk.StreamFrames).
	frames *sdk.StreamFrames
	// emitMu keeps deliveries to subscribers in seq order: a raw event's handling and a trailing
	// flush from the frames' timer each hold it from taking seqs until they have delivered.
	emitMu sync.Mutex
}

// StartSession launches a Pi RPC subprocess and initializes timeline tracking.
func StartSession(opts LaunchOptions) (*Session, error) {
	if opts.RequireToolGuard && len(opts.ExtensionPaths) != 1 {
		return nil, errors.New("Pi tool policy requires one guarded extension")
	}
	cmd, argv := BuildLaunchArgs(opts)
	proc, err := jsonl.Start(jsonl.LaunchConfig{
		Command: cmd,
		Args:    argv,
		Cwd:     opts.Cwd,
		Env:     opts.Env,
	})
	if err != nil {
		return nil, err
	}

	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = defaultPiRPCTimeout
	}
	extensionTimeout := opts.ExtensionTimeout
	if extensionTimeout <= 0 {
		extensionTimeout = defaultPiExtensionTimeout
	}
	s := &Session{
		proc:               proc,
		status:             "idle",
		activeTextIdx:      -1,
		activeThinkIdx:     -1,
		toolIndexByID:      make(map[string]int),
		toolArgsByID:       make(map[string]any),
		pendingPermissions: make(map[string]map[string]any),
		subagents:          make(map[string]SubagentDescriptor),
		commandWaiters:     make(map[string]chan commandResult),
		eventSubscribers:   make(map[int]func(map[string]any)),
		activeCompactionID: -1,
		homeDir:            opts.HomeDir,
		requireStop:        opts.RequireStop,
		rpcTimeout:         rpcTimeout,
		extensionTimeout:   extensionTimeout,
	}
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	if !opts.NoSession && filepath.IsAbs(opts.Session) && strings.HasSuffix(opts.Session, ".jsonl") {
		s.restoreSubagents(opts.Session)
	}
	proc.OnEvent(s.handleRawEvent)
	if opts.RequireToolGuard {
		s.guardDescription = guardedCaptureDescription(opts.ExtensionPaths[0])
		if err := s.checkToolGuard(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}

	return s, nil
}

func (s *Session) handleRawEvent(ev map[string]any) {
	evType, _ := ev["type"].(string)
	var extraEvents []map[string]any
	var cancelDialog string
	completeNoTurn := false
	noTurnID, noTurnToken := "", ""

	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	// Streamed text and tool calls merge into frames; anything else is a boundary the frames must
	// not be overtaken by, so what is pending goes out ahead of it.
	var preEvents []map[string]any
	if evType != "message_update" && !strings.HasPrefix(evType, "tool_execution_") {
		preEvents = s.flushFramesLocked()
	}
	switch evType {
	case "agent_start", "turn_start":
		s.ready = true
		s.status = "running"
		s.turnError = ""
		if evType == "agent_start" {
			s.promptSawAgent = true
		}
		if s.activeTurnID == "" {
			s.turnCounter++
			s.activeTurnID = fmt.Sprintf("turn_%d", s.turnCounter)
		}

	case "message_start":
		if msg, ok := ev["message"].(map[string]any); ok {
			if role, _ := msg["role"].(string); role == "assistant" {
				s.activeTextIdx = -1
				s.finalizeThinkLocked(0)
				s.activeThinkIdx = -1
				s.streamedInTurn = false
				s.activeMessageID = fmt.Sprintf("msg_%d_%d", s.turnCounter, len(s.timeline)+1)
			}
		}

	case "message_update":
		if s.reviewTurn {
			break
		}
		if ame, ok := ev["assistantMessageEvent"].(map[string]any); ok {
			ameType, _ := ame["type"].(string)
			delta, _ := ame["delta"].(string)
			switch ameType {
			case "text_delta":
				if delta != "" {
					s.finalizeThinkLocked(0)
					s.activeThinkIdx = -1
					if s.activeMessageID == "" {
						s.activeMessageID = fmt.Sprintf("msg_%d_%d", s.turnCounter, len(s.timeline)+1)
					}
					if s.activeTextIdx < 0 || s.activeTextIdx >= len(s.timeline) {
						s.activeTextIdx = s.appendItemWithSeqLocked(0, TimelineItem{
							Type:      "assistant_message",
							Text:      "",
							MessageID: s.activeMessageID,
						})
					}
					var emitDelta string
					if !s.streamedInTurn {
						combined := s.timeline[s.activeTextIdx].Item.Text + delta
						cleaned, incomplete := stripLeadingSectionTag(combined)
						if incomplete {
							s.timeline[s.activeTextIdx].Item.Text = combined
							break
						}
						s.timeline[s.activeTextIdx].Item.Text = cleaned
						emitDelta = cleaned
						if cleaned != "" {
							s.streamedInTurn = true
						}
					} else {
						if s.timeline[s.activeTextIdx].Item.Text == "" && strings.HasPrefix(delta, " ") {
							delta = delta[1:]
						}
						s.timeline[s.activeTextIdx].Item.Text += delta
						emitDelta = delta
					}
					if emitDelta != "" && s.frames.AddText(s.activeTextIdx, TimelineItem{
						Type:      "assistant_message",
						Text:      emitDelta,
						MessageID: s.activeMessageID,
					}, s.activeTurnID) {
						extraEvents = append(extraEvents, s.flushFramesLocked()...)
					}
				}
			case "thinking_delta":
				if delta != "" {
					if s.activeThinkIdx < 0 || s.activeThinkIdx >= len(s.timeline) {
						s.activeThinkStart = time.Now()
						s.activeThinkIdx = s.appendItemWithSeqLocked(0, TimelineItem{
							Type: "reasoning",
							Text: delta,
						})
					} else {
						s.timeline[s.activeThinkIdx].Item.Text += delta
					}
					if s.frames.AddText(s.activeThinkIdx, TimelineItem{Type: "reasoning", Text: delta}, s.activeTurnID) {
						extraEvents = append(extraEvents, s.flushFramesLocked()...)
					}
				}
			}
		}

	case "message_end":
		// Only handle assistant message_end; ignore user message_end so previous turns never leak.
		if msg, ok := ev["message"].(map[string]any); ok {
			role, _ := msg["role"].(string)
			if role == "custom" {
				// An extension's context message (CustomMessage). subagent-exit is how the subagent
				// tool reports the child's outcome after the launch already returned.
				if customType, _ := msg["customType"].(string); isSubagentExit(customType) {
					for _, sub := range s.applySubagentExitLocked(msg["details"], "") {
						extraEvents = append(extraEvents, map[string]any{
							"type":     "byspace_provider_subagents",
							"subagent": sub,
						})
					}
				}
				if event := s.appendCustomMessageLocked(msg); event != nil {
					extraEvents = append(extraEvents, event)
				}
			}
			if role == "assistant" {
				var msgDur int64
				if d, ok := msg["durationMs"].(float64); ok && d > 0 {
					msgDur = int64(d)
				}
				s.finalizeThinkLocked(msgDur)
				s.activeThinkIdx = -1
				s.turnError = assistantErrorMessage(msg)
				// A partial answer is displayable in chat, but cannot complete a background
				// task. Each continuation replaces this result until Pi settles the turn.
				if (s.requireStop || s.reviewTurn) && s.turnError == "" && msg["stopReason"] != "stop" && msg["stopReason"] != "aborted" {
					s.turnError = fmt.Sprintf("pi: incomplete response (stop reason: %v)", msg["stopReason"])
				}
				if s.reviewTurn {
					s.reviewText = extractAssistantText(msg)
					break
				}
				if !s.streamedInTurn {
					rawText := extractAssistantText(msg)
					cleaned, _ := stripLeadingSectionTag(rawText)
					if cleaned != "" {
						msgID := s.activeMessageID
						if msgID == "" {
							msgID = fmt.Sprintf("msg_%d_%d", s.turnCounter, len(s.timeline)+1)
						}
						s.streamSeq++
						if s.activeTextIdx >= 0 && s.activeTextIdx < len(s.timeline) {
							s.timeline[s.activeTextIdx].Item.Text = cleaned
							s.timeline[s.activeTextIdx].Seq = s.streamSeq
							s.timeline[s.activeTextIdx].SeqEnd = s.streamSeq
							extraEvents = append(extraEvents, map[string]any{
								"type":   "byspace_stream_timeline",
								"seq":    s.streamSeq,
								"turnId": s.activeTurnID,
								"item":   s.timeline[s.activeTextIdx].Item,
							})
						} else {
							idx := s.appendItemWithSeqLocked(s.streamSeq, TimelineItem{
								Type:      "assistant_message",
								Text:      cleaned,
								MessageID: msgID,
							})
							extraEvents = append(extraEvents, map[string]any{
								"type":   "byspace_stream_timeline",
								"seq":    s.timeline[idx].SeqEnd,
								"turnId": s.activeTurnID,
								"item":   s.timeline[idx].Item,
							})
						}
					}
				}
				s.activeTextIdx = -1
				s.activeThinkIdx = -1
				s.activeMessageID = ""
				s.streamedInTurn = false
			}
		}

	case "tool_execution_start":
		callID, _ := ev["toolCallId"].(string)
		toolName, _ := ev["toolName"].(string)
		if callID != "" {
			s.toolArgsByID[callID] = ev["args"]
		}
		s.activeTextIdx = -1
		s.finalizeThinkLocked(0)
		s.activeThinkIdx = -1
		s.activeMessageID = ""
		// A tool the provider renders elsewhere gets no card. Decided here, before the placeholder is
		// appended, rather than removed afterwards: the client has already been sent nothing at this
		// point, so there is no stale entry to retract.
		startDetail := s.buildToolDetail(toolName, ev["args"], nil)
		if startDetail == nil {
			break
		}
		idx := s.appendItemWithSeqLocked(0, TimelineItem{
			Type:   "tool_call",
			CallID: callID,
			Name:   toolName,
			Status: "running",
			Detail: startDetail,
			Error:  nil,
		})
		if callID != "" {
			s.toolIndexByID[callID] = idx
		}
		if s.frames.AddToolCall(idx, s.timeline[idx].Item, s.activeTurnID, nil) {
			extraEvents = append(extraEvents, s.flushFramesLocked()...)
		}

	case "tool_execution_update":
		callID, _ := ev["toolCallId"].(string)
		toolName, _ := ev["toolName"].(string)
		if idx, ok := s.toolIndexByID[callID]; ok && idx >= 0 && idx < len(s.timeline) {
			args := s.toolArgsByID[callID]
			visible := s.sentItemLocked(idx)
			item := s.timeline[idx].Item
			item.Detail = BuildToolCallDetail(toolName, args, ev["partialResult"])
			item = sdk.LimitTimelineItemContent(item)
			s.timeline[idx].Item = item
			if s.frames.AddToolCall(idx, item, s.activeTurnID, visible) {
				extraEvents = append(extraEvents, s.flushFramesLocked()...)
			}
		}

	case "tool_execution_end":
		callID, _ := ev["toolCallId"].(string)
		toolName, _ := ev["toolName"].(string)
		isErr, _ := ev["isError"].(bool)
		status := "completed"
		if isErr {
			status = "failed"
		}
		args := s.toolArgsByID[callID]
		sanitizedResult, imageMarkdown := sanitizeToolResult(ev["result"], s.homeDir)
		ev["result"] = sanitizedResult
		detail := s.buildToolDetail(toolName, args, sanitizedResult)
		if detail == nil {
			// The provider says this tool produces no card. The placeholder was never appended (see
			// the start handler), so there is nothing to do here.
			break
		}
		// A command's stdout is whatever it printed — a build log, a minified bundle, a `cat` of a
		// large file — and it travels to every client on every timeline fetch. Capping it here means
		// the oversized body never reaches the transcript, so it is not re-sent on every fetch.
		limitedDetail, limitedError := limitToolCall(detail, status, sanitizedResult, isErr)
		detail = limitedDetail
		var targetIdx int
		var visible *TimelineItem
		if idx, ok := s.toolIndexByID[callID]; ok && idx >= 0 && idx < len(s.timeline) {
			visible = s.sentItemLocked(idx)
			s.timeline[idx].Item.Status = status
			s.timeline[idx].Item.Detail = detail
			if isErr {
				s.timeline[idx].Item.Error = limitedError
			}
			targetIdx = idx
		} else {
			var errVal any
			if isErr {
				errVal = limitedError
			}
			targetIdx = s.appendItemWithSeqLocked(0, TimelineItem{
				Type:   "tool_call",
				CallID: callID,
				Name:   toolName,
				Status: status,
				Detail: detail,
				Error:  errVal,
			})
		}
		// A finished call goes out at once, with whatever streamed ahead of it.
		s.frames.AddToolCall(targetIdx, s.timeline[targetIdx].Item, s.activeTurnID, visible)
		extraEvents = append(extraEvents, s.flushFramesLocked()...)
		if imageMarkdown != "" {
			idx := s.appendItemLocked(TimelineItem{Type: "assistant_message", Text: imageMarkdown})
			extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item})
		}
		if strings.HasPrefix(toolName, "subagent") {
			for _, sub := range ParseSubagentDetails(callID, args, ev["result"], "") {
				if updated, ok := s.upsertSubagentLocked(sub); ok {
					extraEvents = append(extraEvents, map[string]any{
						"type":     "byspace_provider_subagents",
						"subagent": updated,
					})
				}
			}
		}

	case "prompt_result":
		id, _ := ev["id"].(string)
		invoked, hasInvoked := ev["agentInvoked"].(bool)
		completeNoTurn = hasInvoked && !invoked && id != "" && id == s.pendingPromptID && !s.promptSawAgent
		noTurnID, noTurnToken = s.activeTurnID, s.turnToken

	case "command_output":
		text, _ := ev["text"].(string)
		if text != "" {
			idx := s.appendItemLocked(TimelineItem{Type: "assistant_message", Text: text, MessageID: fmt.Sprintf("command_%d_%d", s.turnCounter, len(s.timeline)+1)})
			extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item})
		}

	case "custom_message":
		// The persisted form of the same extension message (session entry type custom_message).
		if customType, _ := ev["customType"].(string); isSubagentExit(customType) {
			for _, sub := range s.applySubagentExitLocked(ev["details"], "") {
				extraEvents = append(extraEvents, map[string]any{
					"type":     "byspace_provider_subagents",
					"subagent": sub,
				})
			}
		}
		if event := s.appendCustomMessageLocked(ev); event != nil {
			extraEvents = append(extraEvents, event)
		}

	case "extension_ui_request":
		method, _ := ev["method"].(string)
		if method == "setStatus" {
			if key, _ := ev["statusKey"].(string); key == "background-terminal" {
				text, _ := ev["statusText"].(string)
				s.applyBackgroundTerminalStatusLocked(text)
			}
			break
		}
		// `ctx.ui.notify` is how an extension reports data back to its host: the integration
		// extension uses it to deliver entry captures and tree-navigation results. Those are
		// ours to consume, not user-facing UI requests.
		if method == "notify" {
			if message, _ := ev["message"].(string); message != "" {
				if token := s.handleExtensionNotification(message); token != "" {
					extraEvents = append(extraEvents, map[string]any{
						"type": "byspace_provider_turn_started", "requestToken": token,
					})
				}
			}
			break
		}
		if perm := MapExtensionUIRequestToPermission(ev); perm != nil {
			if id, _ := perm["id"].(string); id != "" {
				s.pendingPermissions[id] = perm
				// A follow-up dialog can arrive while Pi is waiting for idle in abort.
				if s.abortRequested {
					cancelDialog = id
				}
			}
		}

	case "extension_error":
		if path, _ := ev["extensionPath"].(string); path == "command:background" {
			errMsg, _ := ev["error"].(string)
			s.backgroundError = strings.TrimSpace(errMsg)
		}

	case "compaction_start", "compaction_end":
		reason, _ := ev["reason"].(string)
		trigger := "auto"
		if reason == "manual" {
			trigger = "manual"
		}
		if evType == "compaction_start" {
			idx := s.appendItemLocked(TimelineItem{Type: "compaction", Status: "loading", Trigger: trigger})
			s.activeCompactionID = idx
			extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item})
		} else {
			// A compaction that ended on the provider's own threshold or on an overflow is the
			// moment the session lost its older context; the row carries the reason so the Chief
			// archiver can checkpoint. A compaction that failed or was aborted compacted nothing.
			compactedReason := reason
			if message, _ := ev["errorMessage"].(string); message != "" {
				compactedReason = ""
			}
			if aborted, _ := ev["aborted"].(bool); aborted {
				compactedReason = ""
			}
			idx := s.activeCompactionID
			if idx < 0 || idx >= len(s.timeline) {
				idx = s.appendItemLocked(TimelineItem{Type: "compaction", Status: "completed", Trigger: trigger, CompactionReason: compactedReason})
			} else {
				s.timeline[idx].Item.Status = "completed"
				s.timeline[idx].Item.Trigger = trigger
				s.timeline[idx].Item.CompactionReason = compactedReason
			}
			s.activeCompactionID = -1
			extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item})
			if message, _ := ev["errorMessage"].(string); message != "" {
				errIdx := s.appendItemLocked(TimelineItem{Type: "assistant_message", Text: "[Error] Failed to compact context: " + message})
				extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[errIdx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[errIdx].Item})
			}
		}

	case "auto_retry_start":
		attempt, _ := ev["attempt"].(float64)
		message, _ := ev["errorMessage"].(string)
		if message == "" {
			message = "Provider retry"
		}
		idx := s.appendItemLocked(TimelineItem{Type: "error", Message: fmt.Sprintf("Provider retry (attempt %d): %s", int(attempt), message)})
		extraEvents = append(extraEvents, map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item})

	case "agent_end", "agent_settled":
		// Pi RPC ends each low-level run with agent_end. Even willRetry=false
		// allows compaction or queued follow-ups before agent_settled. Preserve
		// immediate completion for bare agent_end from end-only peers.
		if _, hasRetryFlag := ev["willRetry"].(bool); evType == "agent_end" && hasRetryFlag {
			break
		}
		// A settle interrupted by the user carries `aborted` and no new assistant message, and only
		// `agent_end` carries `willRetry`. Stopping during a retry backoff therefore reaches this
		// branch with the previous attempt's error still in turnError, and reporting that as a
		// failed turn would blame the model for a cancellation.
		aborted, _ := ev["aborted"].(bool)
		// An abort request can still be rejected after the model has failed.
		aborted = aborted || (s.abortRequested && s.turnError == "")
		if s.status == "running" {
			// Pi silently resolves dialogs on timeout or abort signal. Only settlement,
			// not an intermediate agent_end, ends the turn that owned them.
			for id := range s.pendingPermissions {
				extraEvents = append(extraEvents, piQuestionCanceled(id))
				delete(s.pendingPermissions, id)
			}
			finishedTurnID := s.activeTurnID
			failure := s.turnError
			s.abortRequested = false
			s.turnError = ""
			s.status = "idle"
			s.resetTurnLocked()
			if failure != "" && !aborted {
				// A failed model call is a failed turn, not one that said nothing: the daemon turns it
				// into `turn_failed`, a `[System Error]` row, and an "error" agent status.
				s.notifyFinishLocked(errors.New(failure))
				extraEvents = append(extraEvents, map[string]any{
					"type":      "byspace_turn_failed",
					"turnId":    finishedTurnID,
					"error":     failure,
					"turnToken": s.turnToken,
				})
				break
			}
			s.notifyFinishLocked(nil)
			eventType := "byspace_turn_completed"
			if aborted {
				eventType = "byspace_turn_canceled"
			}
			extraEvents = append(extraEvents, map[string]any{
				"type":   eventType,
				"turnId": finishedTurnID,
				"reason": "interrupted",
				// The token lets the daemon drop a completion that arrives after a newer
				// turn has already started.
				"turnToken": s.turnToken,
			})
		}

	case "process_exit":
		_ = s.promptImages.Close()
		errMsg, _ := ev["error"].(string)
		s.status = "closed"
		s.lastError = errMsg
		s.activeTurnID = ""
		s.notifyFinishLocked(fmt.Errorf("pi process exited: %s", errMsg))
	}

	subs := s.subscribersLocked()
	s.mu.Unlock()
	if completeNoTurn {
		s.completePromptWithoutAgent(noTurnID, noTurnToken)
	}
	canceled := cancelDialog != "" && s.RespondToPermission(cancelDialog, map[string]any{"behavior": "deny"}) == nil

	for _, fn := range subs {
		for _, pre := range preEvents {
			fn(pre)
		}
		if !canceled {
			fn(ev)
		}
		for _, ex := range extraEvents {
			fn(ex)
		}
	}
}

func (s *Session) subscribersLocked() []func(map[string]any) {
	subs := make([]func(map[string]any), 0, len(s.eventSubscribers))
	for _, fn := range s.eventSubscribers {
		subs = append(subs, fn)
	}
	return subs
}

// finalizeThinkLocked records how long the open reasoning block ran, on the row itself. It does not
// send an update: the row's text already went out, and a repeat carrying the whole text would be
// appended to the client's copy a second time. The live client measures the same span from the
// deltas it receives; this field is what a timeline fetch (reload, another device) reads.
func (s *Session) finalizeThinkLocked(explicitDur int64) {
	if s.activeThinkIdx < 0 || s.activeThinkIdx >= len(s.timeline) {
		return
	}
	dur := explicitDur
	if dur <= 0 && !s.activeThinkStart.IsZero() {
		dur = time.Since(s.activeThinkStart).Milliseconds()
	}
	if dur > 0 {
		s.timeline[s.activeThinkIdx].Item.DurationMs = &dur
	}
}

// flushFramesLocked sends the pending frames: each takes the next seq, which becomes the end of the
// range its row occupies, and the first seq of a row never sent before. Caller holds s.mu.
func (s *Session) flushFramesLocked() []map[string]any {
	frames := s.frames.Take()
	if len(frames) == 0 {
		return nil
	}
	events := make([]map[string]any, 0, len(frames))
	for _, frame := range frames {
		if frame.Row < 0 || frame.Row >= len(s.timeline) {
			continue
		}
		s.streamSeq++
		entry := &s.timeline[frame.Row]
		if entry.Seq == 0 {
			entry.Seq = s.streamSeq
		}
		entry.SeqEnd = s.streamSeq
		item := frame.Item
		if frame.Kind == "tool_call" {
			item = entry.Item
		}
		events = append(events, map[string]any{
			"type":   "byspace_stream_timeline",
			"seq":    s.streamSeq,
			"turnId": frame.TurnID,
			"item":   item,
		})
	}
	return events
}

// flushFramesOnTimer is the trailing flush at the end of a burst's window.
func (s *Session) flushFramesOnTimer() {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	events := s.flushFramesLocked()
	subs := s.subscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		for _, ev := range events {
			fn(ev)
		}
	}
}

// sentItemLocked is a tool call row as it was last sent, for readers while a newer snapshot is
// pending; nil when the row has not been sent. Caller holds s.mu.
func (s *Session) sentItemLocked(idx int) *TimelineItem {
	for _, frame := range s.frames.Pending() {
		if frame.Kind == "tool_call" && frame.Row == idx {
			return frame.Visible
		}
	}
	if s.timeline[idx].Seq == 0 {
		return nil
	}
	item := s.timeline[idx].Item
	return &item
}

func extractAssistantText(msg map[string]any) string {
	content, ok := msg["content"].([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, item := range content {
		if block, ok := item.(map[string]any); ok {
			if block["type"] == "text" {
				if t, ok := block["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
	}
	return strings.Join(parts, "")
}

// assistantErrorMessage reads the failure a model call left in its assistant message.
//
// pi does not report a failed model call as an error: it ends the turn with an empty assistant
// message carrying stopReason "error" and the provider's text in errorMessage, so a host that only
// reads content sees a turn that said nothing and succeeded. "aborted" is excluded — pi puts
// "Operation aborted" in errorMessage too, and a stop the user pressed is a cancellation, not a
// failure the transcript should show as one.
func assistantErrorMessage(msg map[string]any) string {
	if reason, _ := msg["stopReason"].(string); reason != "error" {
		return ""
	}
	text, _ := msg["errorMessage"].(string)
	return strings.TrimSpace(text)
}

func (s *Session) appendItemLocked(item TimelineItem) int {
	s.streamSeq++
	return s.appendItemWithSeqLocked(s.streamSeq, item)
}

func (s *Session) appendItemWithSeqLocked(seq int, item TimelineItem) int {
	entry := TimelineEntry{
		Seq:    seq,
		SeqEnd: seq,
		TurnID: s.activeTurnID,
		// Bound tool output on the way in: the row is stored and re-sent on every timeline
		// fetch, so an unbounded `cat` result makes every later refresh multi-megabyte.
		Item:      sdk.LimitTimelineItemContent(item),
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}
	s.timeline = append(s.timeline, entry)
	return len(s.timeline) - 1
}

// resetTurnLocked clears the per-turn state once a turn settles, so the next prompt starts clean.
// Caller holds s.mu.
func (s *Session) resetTurnLocked() {
	s.activeTurnID = ""
	s.pendingPromptID = ""
	s.reviewTurn = false
	s.turnStartedAt = ""
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	s.activeMessageID = ""
	s.streamedInTurn = false
}

func (s *Session) notifyFinishLocked(err error) {
	waiters := s.finishWaiters
	s.finishWaiters = nil
	for _, ch := range waiters {
		ch <- err
		close(ch)
	}
}

// OnEvent subscribes to raw Pi runtime events.
func (s *Session) OnEvent(fn func(map[string]any)) func() {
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

// Status returns the current lifecycle state ("idle", "running", "closed").
func (s *Session) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Timeline returns a snapshot copy of the accumulated timeline entries, as the frames sent so far
// describe it: a streamed update still waiting for its frame is left out, so a timeline fetch lines
// up with the frames that follow it.
func (s *Session) Timeline() []TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sdk.VisibleTimeline(s.timeline, s.frames.Pending())
}

// AppendTimelineItem stores one item in the session's own timeline and returns the entry.
//
// It does not broadcast: the daemon emits the timeline event itself, so a provider cannot re-enter
// its own event loop. The entry deliberately carries no turn id — the daemon uses this for rows that
// belong to no turn, such as the system-error row a failed turn leaves behind.
func (s *Session) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streamSeq++
	entry := sdk.TimelineEntry{
		Seq:       s.streamSeq,
		SeqEnd:    s.streamSeq,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Item:      sdk.LimitTimelineItemContent(item),
	}
	s.timeline = append(s.timeline, entry)
	return entry
}

// SeedTimeline populates the session timeline from a restored .jsonl history file.
func (s *Session) SeedTimeline(entries []TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeline = make([]TimelineEntry, len(entries))
	copy(s.timeline, entries)
	maxSeq := 0
	for i := range s.timeline {
		if s.timeline[i].SeqEnd < s.timeline[i].Seq {
			s.timeline[i].SeqEnd = s.timeline[i].Seq
		}
		if s.timeline[i].SeqEnd > maxSeq {
			maxSeq = s.timeline[i].SeqEnd
		}
		if s.timeline[i].Item.Type == "user_message" {
			s.turnCounter++
		}
	}
	s.streamSeq = maxSeq
}

// LastError returns the provider's last fatal error message, if any.
func (s *Session) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastError
}

// StreamSeq returns the highest emitted sequence number.
func (s *Session) StreamSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamSeq
}

// ActiveTurn returns the active turnId and startedAt ISO timestamp when status is "running".
func (s *Session) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" || s.activeTurnID == "" {
		return "", ""
	}
	return s.activeTurnID, s.turnStartedAt
}

// TurnToken identifies the turn that currently owns the session.
//
// The daemon compares it against the token on a completion event: a completion that carries a
// token from an older turn must not flip the newer turn to idle.
func (s *Session) TurnToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnToken
}

// ReviewText is the draft produced by the current internal review, before publication.
func (s *Session) ReviewText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reviewText
}

// LastAssistantText returns the text of the most recent assistant_message in the timeline.
func (s *Session) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}

// SetNextOptimisticMessageID records the optimistic identity the connection supplied for the next user prompt.
func (s *Session) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.nextOptimisticMessageID = strings.TrimSpace(id)
	s.mu.Unlock()
}

func (s *Session) rpcTimeoutDuration() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rpcTimeout <= 0 {
		return defaultPiRPCTimeout
	}
	return s.rpcTimeout
}

func (s *Session) extensionTimeoutDuration() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.extensionTimeout <= 0 {
		return defaultPiExtensionTimeout
	}
	return s.extensionTimeout
}

// request bounds control-plane RPCs with the configured rpcTimeoutMs while preserving a
// shorter caller deadline. Prompt and compaction are deliberately not bounded by this
// control-plane timeout; they can legitimately wait for a user dialog or long model work.
func (s *Session) request(ctx context.Context, command map[string]any) (json.RawMessage, error) {
	timeout := s.rpcTimeoutDuration()
	started := time.Now()
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := s.proc.Request(rctx, command)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && rctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		phase, _ := command["type"].(string)
		return nil, fmt.Errorf("Pi RPC request timed out phase=%s elapsedMs=%d timeoutMs=%d", phase, time.Since(started).Milliseconds(), timeout.Milliseconds())
	}
	return raw, err
}

// A process may ignore --extension or unload it. Check the generated
// bridge before accepting the session and before submitting further work.
func (s *Session) checkToolGuard(ctx context.Context) error {
	if s.guardDescription == "" {
		return nil
	}
	raw, err := s.request(ctx, map[string]any{"type": "get_commands"})
	var result struct {
		Commands []piRPCCommand `json:"commands"`
	}
	if err == nil && json.Unmarshal(raw, &result) == nil {
		for _, cmd := range result.Commands {
			if cmd.Source == "extension" && cmd.Name == CaptureExtensionCommand && cmd.Description == s.guardDescription {
				return nil
			}
		}
	}
	return errors.New("Pi tool policy guard unavailable")
}

// Prompt sends a user prompt to Pi and appends the user_message to the timeline.
func (s *Session) Prompt(ctx context.Context, message string, images []ImageContent) error {
	if err := s.checkToolGuard(ctx); err != nil {
		return err
	}
	var checkpoint string
	if sdk.RequestToken(ctx) != "" {
		message, checkpoint = sdk.SplitCheckpointSuffix(message)
	}
	if len(images) > 0 {
		// A newly resumed runtime may receive an image before the first state sync.
		if known, _ := s.imageInputSupport(); !known {
			if _, err := s.GetState(ctx); err != nil {
				return fmt.Errorf("resolve Pi image input: %w", err)
			}
		}
		message, images = s.promptImages.Prepare(message, images, s.supportsImages())
	}
	// Held until the prompt's row is delivered, so its seq reaches subscribers in order with the
	// frames around it. What is still merging goes out first: it arrived before the prompt.
	s.emitMu.Lock()
	s.mu.Lock()
	preEvents := s.flushFramesLocked()
	s.turnCounter++
	// A turn token makes a late event from the previous turn identifiable. Pi emits one
	// `turn_end` per model step, and a second prompt can start before the first turn's
	// completion event is fully processed; without a token, the stale completion would flip
	// the new turn to idle and the UI would stop showing it as running.
	s.turnToken = fmt.Sprintf("tok_%d", s.turnCounter)
	s.activeTurnID = fmt.Sprintf("turn_%d", s.turnCounter)
	s.turnStartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	s.activeMessageID = ""
	s.streamedInTurn = false
	s.status = "running"
	s.promptSawAgent = false
	s.abortRequested = false
	requestID := s.proc.NextRequestID()
	s.pendingPromptID = requestID

	optimisticMsgID := s.nextOptimisticMessageID
	s.nextOptimisticMessageID = ""
	msgID := optimisticMsgID
	if msgID == "" {
		msgID = fmt.Sprintf("user_%d_%d", s.turnCounter, len(s.timeline)+1)
	}
	userItem := TimelineItem{
		Type:                "user_message",
		Text:                message,
		MessageID:           msgID,
		OptimisticMessageID: optimisticMsgID,
	}
	s.reviewTurn = sdk.IsReviewPrompt(message)
	s.reviewText = ""
	var seq int
	if !s.reviewTurn {
		idx := s.appendItemLocked(userItem)
		seq = s.timeline[idx].SeqEnd
	}
	turnID := s.activeTurnID

	subs := s.subscribersLocked()
	s.mu.Unlock()

	for _, fn := range subs {
		for _, pre := range preEvents {
			fn(pre)
		}
		fn(map[string]any{
			"type":   "byspace_turn_started",
			"turnId": turnID,
		})
		if seq != 0 {
			fn(map[string]any{
				"type": "byspace_stream_timeline", "seq": seq, "turnId": turnID, "item": userItem,
			})
		}
	}
	s.emitMu.Unlock()

	cmd := map[string]any{
		"type":    "prompt",
		"message": sdk.ChatPromptText(ctx, message+checkpoint),
	}
	if len(images) > 0 {
		cmd["images"] = images
	}
	go func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		data, err := s.proc.RequestWithID(rctx, requestID, cmd)
		if err == nil {
			var result struct {
				AgentInvoked *bool `json:"agentInvoked"`
			}
			_ = json.Unmarshal(data, &result)
			if result.AgentInvoked != nil && !*result.AgentInvoked {
				s.completePromptWithoutAgent(turnID, s.TurnToken())
			} else if result.AgentInvoked == nil && strings.HasPrefix(strings.TrimSpace(message), "/") {
				if state, stateErr := s.GetState(rctx); stateErr == nil && !state.IsStreaming {
					s.completePromptWithoutAgent(turnID, s.TurnToken())
				}
			}
		}
		if err != nil {
			s.handlePromptRequestError(requestID, turnID, err)
		}
	}()
	return nil
}

func (s *Session) handlePromptRequestError(requestID, turnID string, err error) {
	s.mu.Lock()
	if s.status != "running" || s.pendingPromptID != requestID || s.activeTurnID != turnID {
		s.mu.Unlock()
		return
	}
	// A prompt the runtime refuses is a failed turn with no model message behind it.
	// Settling only the waiters left the daemon's record running and wrote no row.
	finishedTurnID := s.activeTurnID
	errorText := err.Error()
	turnToken := s.turnToken
	s.status = "idle"
	s.turnError = ""
	s.resetTurnLocked()
	s.notifyFinishLocked(err)
	subs := s.subscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		fn(map[string]any{
			"type": "byspace_turn_failed", "turnId": finishedTurnID,
			"error": errorText, "turnToken": turnToken,
		})
	}
}

func (s *Session) Capabilities() sdk.AgentCapabilities {
	caps := sdk.DefaultAgentCapabilities()
	// These describe accepted composer input, not the model's native content blocks.
	caps.SupportsImages = true
	caps.SupportsAttachments = true
	caps.SupportsHistoryImport = true
	caps.SupportsSessionListing = true
	caps.SupportsNativeSubagents = true
	return caps
}

func (s *Session) supportsImages() bool {
	_, supported := s.imageInputSupport()
	return supported
}

func cloneModelInput(input []string) []string {
	if input == nil {
		return nil
	}
	return append([]string{}, input...)
}

func (s *Session) imageInputSupport() (known, supported bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	known = s.modelInput != nil
	for _, input := range s.modelInput {
		if input == "image" {
			return known, true
		}
	}
	return known, false
}

// Pi handles some slash commands locally and successfully answers without starting an agent turn.
// Complete on the next scheduling turn so command_output can arrive between the RPC response and settlement.
func (s *Session) completePromptWithoutAgent(turnID, turnToken string) {
	time.AfterFunc(0, func() {
		s.emitMu.Lock()
		defer s.emitMu.Unlock()
		s.mu.Lock()
		if s.status != "running" || s.activeTurnID != turnID || s.turnToken != turnToken || s.promptSawAgent {
			s.mu.Unlock()
			return
		}
		preEvents := s.flushFramesLocked()
		s.status = "idle"
		s.resetTurnLocked()
		s.notifyFinishLocked(nil)
		subs := s.subscribersLocked()
		s.mu.Unlock()
		for _, fn := range subs {
			for _, pre := range preEvents {
				fn(pre)
			}
			fn(map[string]any{"type": "byspace_turn_completed", "turnId": turnID, "turnToken": turnToken})
		}
	})
}

// Compact asks Pi to compact the session without routing custom instructions through slash parsing.
func (s *Session) Compact(ctx context.Context, instructions string) error {
	cmd := map[string]any{"type": "compact"}
	if instructions = strings.TrimSpace(instructions); instructions != "" {
		cmd["customInstructions"] = instructions
	}
	_, err := s.proc.Request(ctx, cmd)
	return err
}

// Steer sends a steering message during an active turn.
func (s *Session) Steer(ctx context.Context, message string, images []ImageContent) error {
	if err := s.checkToolGuard(ctx); err != nil {
		return err
	}
	message, images = s.promptImages.Prepare(message, images, s.supportsImages())
	cmd := map[string]any{
		"type":    "steer",
		"message": message,
	}
	if len(images) > 0 {
		cmd["images"] = images
	}
	_, err := s.request(ctx, cmd)
	return err
}

// Abort cancels the active Pi turn.
func (s *Session) Abort(ctx context.Context) error {
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()
	if _, err := s.request(ctx, map[string]any{"type": "clear_queue"}); err != nil && err.Error() != "Unknown command: clear_queue" {
		return err
	}
	// The turn may settle while Pi drains its queue. Never interrupt its successor.
	s.mu.Lock()
	if s.activeTurnID != turnID {
		s.mu.Unlock()
		return nil
	}
	requested := s.abortRequested
	s.abortRequested = s.status == "running"
	dialogs := slices.Collect(maps.Keys(s.pendingPermissions))
	s.mu.Unlock()
	// Pi waits for idle before acknowledging abort. An extension awaiting a dialog
	// without an AbortSignal cannot reach idle until it receives a response.
	for _, id := range dialogs {
		if err := s.RespondToPermission(id, map[string]any{"behavior": "deny"}); err == nil {
			s.handleRawEvent(piQuestionCanceled(id))
		}
	}
	s.mu.Lock()
	settled := s.activeTurnID != turnID
	s.mu.Unlock()
	if settled {
		return nil
	}
	_, err := s.request(ctx, map[string]any{"type": "abort"})
	if err != nil {
		s.mu.Lock()
		if s.activeTurnID == turnID {
			s.abortRequested = requested
		}
		s.mu.Unlock()
	}
	return err
}

// WaitForFinish blocks until the current turn settles (status becomes "idle") or ctx expires.
// errSessionClosed is what a waiter receives when the agent is closed mid-turn.
var errSessionClosed = errors.New("agent closed")

func (s *Session) WaitForFinish(ctx context.Context) error {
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

// Ready reports whether pi has finished starting up.
//
// pi does not answer get_state until its runtime is listening, and a request sent earlier sits
// unread: the daemon's startup persistence sync ran ahead of the first prompt and left the stdio
// queue stuck, so the agent accepted an initialPrompt and then produced nothing.
func (s *Session) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready && s.status != "closed"
}

// GetState queries Pi's current session state.
func (s *Session) GetState(ctx context.Context) (*SessionState, error) {
	raw, err := s.request(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return nil, err
	}
	var st SessionState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.ready = true
	s.modelInput = nil
	if st.Model != nil {
		s.modelInput = cloneModelInput(st.Model.Input)
	}
	s.mu.Unlock()
	return &st, nil
}

// GetSessionStats queries token and cost accounting for the session.
// Older pi builds lack this command; callers fall back to GetState.
func (s *Session) GetSessionStats(ctx context.Context) (*SessionStats, error) {
	raw, err := s.request(ctx, map[string]any{"type": "get_session_stats"})
	if err != nil {
		return nil, err
	}
	var stats *SessionStats
	if err := json.Unmarshal(raw, &stats); err != nil {
		return nil, err
	}
	return stats, nil
}

// Usage returns the composer-facing usage snapshot for this session.
func (s *Session) Usage(ctx context.Context) *AgentUsage {
	stats, err := s.GetSessionStats(ctx)
	if err != nil {
		return nil
	}
	return usageFromStats(stats)
}

// usageFromStats converts session stats into the shape the composer renders, or nil when
// there is nothing to show. Mirrors toAgentUsage in archive/.../pi/usage-poller.ts.
func usageFromStats(st *SessionStats) *AgentUsage {
	if st == nil {
		return nil
	}
	usage := AgentUsage{
		InputTokens:       st.Tokens["input"],
		CachedInputTokens: st.Tokens["cacheRead"],
		OutputTokens:      st.Tokens["output"],
		TotalCostUSD:      st.Cost,
	}
	if st.ContextUsage != nil {
		usage.ContextWindowMaxTokens = st.ContextUsage.ContextWindow
		usage.ContextWindowUsedTokens = st.ContextUsage.Tokens
	}
	if usage.InputTokens == 0 && usage.CachedInputTokens == 0 && usage.OutputTokens == 0 &&
		usage.TotalCostUSD == 0 && usage.ContextWindowMaxTokens == nil && usage.ContextWindowUsedTokens == nil {
		return nil
	}
	return &usage
}

// GetAvailableModels queries Pi's model catalog.
func (s *Session) GetAvailableModels(ctx context.Context) ([]Model, error) {
	raw, err := s.request(ctx, map[string]any{"type": "get_available_models"})
	if err != nil {
		return nil, err
	}
	var wrapper struct {
		Models []Model `json:"models"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Models, nil
}

// SetModel changes Pi's active provider and model.
func (s *Session) SetModel(ctx context.Context, provider, modelID string) (*Model, error) {
	raw, err := s.request(ctx, map[string]any{
		"type":     "set_model",
		"provider": provider,
		"modelId":  modelID,
	})
	if err != nil {
		return nil, err
	}
	var m Model
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.modelInput = cloneModelInput(m.Input)
	s.mu.Unlock()
	return &m, nil
}

// SetThinkingLevel updates Pi's reasoning effort level.
func (s *Session) SetThinkingLevel(ctx context.Context, level string) error {
	_, err := s.request(ctx, map[string]any{
		"type":  "set_thinking_level",
		"level": level,
	})
	return err
}

// piBuiltinSlashCommands are the commands pi answers itself, so they never appear in get_commands.
var piBuiltinSlashCommands = []SlashCommand{
	{Name: "compact", Description: "Manually compact the session context", ArgumentHint: "[instructions]", Kind: "command"},
	{Name: "autocompact", Description: "Toggle automatic context compaction", ArgumentHint: "[on|off|toggle]", Kind: "command"},
}

// GetCommands lists Pi's available slash commands and skills.
//
// Pi answers in its own shape — `source` (extension | prompt | skill) and `input.hint` — not the
// protocol's `kind` and `argumentHint`, so the mapping happens here. Decoding straight into
// SlashCommand dropped `source`, which labelled every skill a command and left the composer's inline
// skill filter empty. Pi also omits commands it handles itself, so they are seeded first.
func (s *Session) GetCommands(ctx context.Context) ([]SlashCommand, error) {
	raw, err := s.request(ctx, map[string]any{"type": "get_commands"})
	if err != nil {
		return nil, err
	}
	var wrapper struct {
		Commands []piRPCCommand `json:"commands"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, err
	}
	return mapPiCommands(wrapper.Commands), nil
}

// piRPCCommand is one entry of get_commands: pi's shape, not the protocol's.
type piRPCCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input"`
	SourceInfo *struct {
		Scope string `json:"scope"`
		Path  string `json:"path"`
	} `json:"sourceInfo"`
}

func mapPiCommands(entries []piRPCCommand) []SlashCommand {
	// The protocol requires description and argumentHint on every command. An empty description fails
	// the whole agent.commands.list.response, which empties the palette for every provider rather than for
	// one — so the defaults are filled here rather than left to the client.
	commands := make([]SlashCommand, 0, len(entries)+len(piBuiltinSlashCommands))
	seen := make(map[string]bool, len(entries)+len(piBuiltinSlashCommands))
	for _, command := range piBuiltinSlashCommands {
		seen[command.Name] = true
		commands = append(commands, command)
	}
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		kind := "command"
		if entry.Source == "skill" {
			kind = "skill"
			name = strings.TrimPrefix(name, "skill:")
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		description := strings.TrimSpace(entry.Description)
		if description == "" {
			// Pi's own fallback: the source says more than repeating the name.
			description = entry.Source
		}
		hint := ""
		if entry.Input != nil {
			hint = entry.Input.Hint
		}
		command := SlashCommand{Name: name, Description: description, ArgumentHint: hint, Kind: kind, Source: entry.Source}
		if entry.SourceInfo != nil {
			command.Scope = entry.SourceInfo.Scope
			command.Path = entry.SourceInfo.Path
		}
		commands = append(commands, command)
	}
	return commands
}

// subagentListLocked copies the tracked descriptors. Caller holds s.mu.
func (s *Session) subagentListLocked() []SubagentDescriptor {
	out := make([]SubagentDescriptor, 0, len(s.subagents))
	for _, sub := range s.subagents {
		out = append(out, sub)
	}
	return out
}

// applySubagentExitLocked folds a subagent-exit custom message onto the tracked descriptors.
//
// Normalize execution ids before joining completions to their native child session. Older
// extensions identify only the session; later runs must not inherit a prior execution's exit.
func (s *Session) applySubagentExitLocked(details any, now string) []SubagentDescriptor {
	records := s.currentSubagentExitsLocked(details)
	for _, rec := range subagentRecords(records) {
		id, _ := rec["id"].(string)
		executionID, _ := rec["executionId"].(string)
		status, _ := rec["status"].(string)
		if id != "" && executionID != "" && isSubagentTerminalStatus(mapSubagentStatus(status)) {
			if s.subagentTerminalRuns == nil {
				s.subagentTerminalRuns = make(map[string]string)
			}
			s.subagentTerminalRuns[id] = executionID
		}
	}
	updates := SubagentExitUpdates(s.subagentListLocked(), records, now)
	for i, sub := range updates {
		s.mergeSubagentLocked(sub)
		updates[i] = s.subagents[sub.ID]
	}
	return updates
}

func (s *Session) upsertSubagentLocked(sub SubagentDescriptor) (SubagentDescriptor, bool) {
	runID := sub.ID
	id, current := s.trackSubagentRunLocked(sub)
	if !current {
		return SubagentDescriptor{}, false
	}
	sub.ID = id
	if existing, ok := s.subagents[id]; ok && sub.Status == "running" && s.subagentTerminalRuns[id] == runID {
		sub.Status = existing.Status
		if existing.UpdatedAt != "" {
			sub.UpdatedAt = existing.UpdatedAt
		}
	}
	s.mergeSubagentLocked(sub)
	return s.subagents[id], true
}

func (s *Session) mergeSubagentLocked(sub SubagentDescriptor) {
	if existing, ok := s.subagents[sub.ID]; ok {
		if active := s.subagentActiveRuns[sub.ID]; active != "" && active != sub.ID {
			if existing.Title != nil {
				sub.Title = existing.Title
			}
			if existing.Description != nil {
				sub.Description = existing.Description
			}
		}
		if existing.ToolCallID != nil {
			sub.ToolCallID = existing.ToolCallID
		}
		sub.CreatedAt = existing.CreatedAt
		if sub.Title == nil {
			sub.Title = existing.Title
		}
		if sub.Description == nil {
			sub.Description = existing.Description
		}
		if sub.Cwd == nil {
			sub.Cwd = existing.Cwd
		}
		if sub.SessionID == "" {
			sub.SessionID = existing.SessionID
		}
		if sub.SessionFile == "" {
			sub.SessionFile = existing.SessionFile
		}
	}
	s.subagents[sub.ID] = sub
}

func isSubagentTerminalStatus(status string) bool {
	switch status {
	case "completed", "failed", "canceled":
		return true
	default:
		return false
	}
}

func piQuestionCanceled(id string) map[string]any {
	return map[string]any{"type": "permission_resolved", "requestId": id, "resolution": map[string]any{"behavior": "deny"}}
}

// PendingPermissions returns a snapshot of currently pending extension_ui_request permissions.
func (s *Session) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions))
	for _, p := range s.pendingPermissions {
		out = append(out, p)
	}
	return out
}

// RespondToPermission resolves a pending extension_ui_request and writes extension_ui_response to Pi stdin.
func (s *Session) RespondToPermission(requestID string, resp map[string]any) error {
	return s.RespondToPendingPermission(requestID, resp, nil)
}

func (s *Session) RespondToPendingPermission(requestID string, resp, expected map[string]any) error {
	s.mu.Lock()
	req, ok := s.pendingPermissions[requestID]
	if !ok || expected != nil && !sdk.SamePermission(expected, req) {
		s.mu.Unlock()
		return fmt.Errorf("no pending Pi question %q", requestID)
	}
	uiResp := BuildExtensionUIResponse(requestID, req, resp)
	if uiResp == nil {
		s.mu.Unlock()
		return fmt.Errorf("invalid answer for Pi question %q", requestID)
	}
	// Claim the question before writing so concurrent replies cannot both reach Pi.
	delete(s.pendingPermissions, requestID)
	s.mu.Unlock()
	if err := s.proc.SendRaw(uiResp); err != nil {
		s.mu.Lock()
		if _, replaced := s.pendingPermissions[requestID]; !replaced {
			s.pendingPermissions[requestID] = req
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

// ListSubagents returns all tracked subagents for this Pi session, stamped with parentAgentID.
func (s *Session) ListSubagents(parentAgentID string) []SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SubagentDescriptor, 0, len(s.subagents))
	for _, sub := range s.subagents {
		sub.ParentAgentID = parentAgentID
		out = append(out, sub)
	}
	return out
}

// GetSubagent looks up a tracked subagent by ID.
func (s *Session) GetSubagent(parentAgentID, subagentID string) (SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.subagentRunIDs[subagentID]; ok {
		subagentID = id
	}
	sub, ok := s.subagents[subagentID]
	if !ok {
		return SubagentDescriptor{}, false
	}
	sub.ParentAgentID = parentAgentID
	return sub, true
}

// Close shuts down the underlying Pi subprocess.
func (s *Session) Close() error {
	// Wake every wait_for_finish waiter before tearing down: a close mid-turn would otherwise
	// leave `byspace wait` blocked until its own timeout, long after the agent is gone.
	s.mu.Lock()
	if s.status == "running" {
		s.status = "idle"
	}
	waiters := s.finishWaiters
	s.finishWaiters = nil
	// The tail still merging goes out rather than vanishing with the session. Not under emitMu: a
	// subscriber may close the session while a delivery holds it.
	frames := s.flushFramesLocked()
	s.frames.Stop()
	subs := s.subscribersLocked()
	s.mu.Unlock()
	for _, fn := range subs {
		for _, ev := range frames {
			fn(ev)
		}
	}
	for _, ch := range waiters {
		select {
		case ch <- errSessionClosed:
		default:
		}
	}

	err := s.proc.Close()
	// The generated extension lives in a temp dir; leaving it behind leaks one directory per
	// agent over a long-running daemon.
	s.mu.Lock()
	cleanup := s.cleanup
	s.cleanup = nil
	s.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
	return errors.Join(err, s.promptImages.Close())
}

// limitToolCall applies the timeline content limits to a freshly built tool call.
//
// The whole item goes through the limiter, not just the detail: a failed shell call keeps its stderr
// in the item's error field, and that is the field with the largest realistic body — a failing build
// writes everything there. Capping only the detail would bound stdout and leave stderr unbounded.
//
// Returns the detail and the error text, both possibly truncated.
func limitToolCall(detail map[string]any, status string, result any, failed bool) (map[string]any, any) {
	errorText := ""
	if failed {
		errorText = extractResultText(result)
	}
	if detail == nil {
		return nil, errorText
	}

	item := map[string]any{"type": "tool_call", "detail": detail, "status": status}
	if errorText != "" {
		// The one error shape the limiter knows: an object with a content string, which is what a
		// failed shell call produces.
		item["error"] = map[string]any{"content": errorText}
	}
	limited := activity.LimitTimelineItemContent(item)

	limitedDetail, ok := limited["detail"].(map[string]any)
	if !ok {
		limitedDetail = detail
	}
	if record, ok := limited["error"].(map[string]any); ok {
		if content, ok := record["content"].(string); ok {
			errorText = content
		}
	}
	return limitedDetail, errorText
}

// buildToolDetail builds a tool card.
//
// A nil detail means "this tool produces no card". The caller treats nil as "skip the card" rather
// than as an error.
func (s *Session) buildToolDetail(toolName string, args, result any) map[string]any {
	return BuildToolCallDetail(toolName, args, result)
}
