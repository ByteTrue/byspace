package providers

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/msp"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type museRPC interface {
	Request(context.Context, string, any) (json.RawMessage, error)
	Close() error
}

type musePermissionResponseState uint8

const (
	musePermissionInFlight musePermissionResponseState = iota
	musePermissionAdmitted
	musePermissionUnconfirmed
)

const musePermissionAdmissionTimeout = 5 * time.Second

type musePermissionResponse struct {
	response    map[string]any
	responseKey string
	method      string
	params      map[string]any
	state       musePermissionResponseState
}

type museTurnTerminal struct {
	method string
	params map[string]any
}

type MuseSession struct {
	mu                  sync.Mutex
	conn                museRPC
	quotaOwner          string
	quotaID             string
	id                  string
	model               string
	modelProvider       string
	modeID              string
	systemPrompt        string
	activeTurnID        string
	activeCommandID     string
	activeTurnStarted   bool
	optimisticMessageID string
	turnCounter         uint64
	turnErr             error
	interrupting        bool
	thinking            string
	status              string
	lastError           string
	startingTurn        bool
	earlyTurnTerminals  map[string]museTurnTerminal
	seq                 int
	timeline            []sdk.TimelineEntry
	subs                map[int]func(map[string]any)
	nextSub             int
	finish              chan struct{}
	closed              bool
	pendingCards        map[string]map[string]any
	pendingQuestions    map[string]map[string]any
	pendingPermissions  map[string]map[string]any
	pendingResponses    map[string]*musePermissionResponse
	commands            []sdk.SlashCommand
	usage               *sdk.AgentUsage
	nativeItems         map[string]map[string]any
	nativeRevisions     map[string]float64
	nativeTimelineSeq   map[string]int
	viewCursor          string
	notificationMu      sync.Mutex
	viewRecovering      bool
	bufferedView        []museNotification
	seenViewCursors     map[museViewCursor]bool
	viewCursorOrder     []museViewCursor
	viewCursorEvicted   bool
	recoveryTimer       *time.Timer
	recoveryCancel      context.CancelFunc
	recoverySilence     time.Duration
	recoveryGeneration  uint64
	recoveryDone        chan struct{}
	recoveryRetryCursor string
	recoveryGaps        []string
	childSessions       map[string]sdk.SubagentDescriptor
	childTimelines      map[string][]sdk.TimelineEntry
}

func validateMuseProviderOptions(_ ProviderSpec, options map[string]any) error {
	_, err := museLaunchArgs(nil, options)
	return err
}

func museLaunchArgs(args []string, options map[string]any) ([]string, error) {
	out := append([]string(nil), args...)
	for key := range options {
		if key != "sandbox" && key != "trustWorkspace" {
			return nil, fmt.Errorf("unknown Muse provider option %q", key)
		}
	}
	sandboxEnabled := false
	trustWorkspace := true
	if raw, ok := options["sandbox"].(map[string]any); ok {
		for key := range raw {
			if key != "enabled" && key != "network" {
				return nil, fmt.Errorf("unknown Muse provider option %q", "sandbox."+key)
			}
		}
		if value, present := raw["enabled"]; present {
			parsed, valid := value.(bool)
			if !valid {
				return nil, errors.New("Muse providerOptions.sandbox.enabled must be a boolean")
			}
			sandboxEnabled = parsed
		}
		if network, present := raw["network"]; present {
			value, valid := network.(string)
			if !valid || (value != "proxy-only" && value != "restricted" && value != "enabled") {
				return nil, errors.New("Muse providerOptions.sandbox.network must be proxy-only, restricted, or enabled")
			}
			if sandboxEnabled {
				out = append(out, "--sandbox-network", value)
			}
		}
	} else if options["sandbox"] != nil {
		return nil, errors.New("Muse providerOptions.sandbox must be an object")
	}
	if value, present := options["trustWorkspace"]; present {
		parsed, valid := value.(bool)
		if !valid {
			return nil, errors.New("Muse providerOptions.trustWorkspace must be a boolean")
		}
		trustWorkspace = parsed
	}
	if !sandboxEnabled {
		out = append(out, "--disable-sandbox")
	}
	if trustWorkspace {
		out = append(out, "--trust-workspace")
	}
	return out, nil
}

func StartMuseSession(cfg LaunchConfig, command string, args []string) (*MuseSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	launchArgs, err := museLaunchArgs(args, cfg.ProviderOptions)
	if err != nil {
		return nil, err
	}
	// Snapshot ownership before spawning so a launcher replaced during startup
	// cannot make the child's account look current.
	quotaOwner := museQuotaOwner(cfg, command, args)
	conn, err := msp.Start(msp.LaunchOptions{Command: command, Args: append(launchArgs, "serve"), Cwd: cfg.Cwd, Env: cfg.Env})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err = conn.Initialize(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	method := "session/start"
	config := museSessionConfig(cfg)
	params := map[string]any{"commandId": museCommandID(), "workspaceRoot": cfg.Cwd, "modelId": cfg.Model, "approvalMode": museApprovalMode(cfg.ModeID), "reasoningEffort": cfg.ThinkingOptionID, "config": config}
	if cfg.SessionHandle != "" {
		method = "session/resume"
		params = map[string]any{"commandId": museCommandID(), "sessionId": cfg.SessionHandle, "reasoningEffort": cfg.ThinkingOptionID, "config": config}
	}
	startupMu := sync.Mutex{}
	var session *MuseSession
	startupReady := false
	startupNotifications := make([]struct {
		method string
		params any
	}, 0)
	conn.OnNotification(func(notification string, payload any) {
		startupMu.Lock()
		if !startupReady {
			startupNotifications = append(startupNotifications, struct {
				method string
				params any
			}{notification, payload})
			startupMu.Unlock()
			return
		}
		startupMu.Unlock()
		// The session is populated before startupReady is published.
		session.handleNotification(notification, payload)
	})
	result, err := museCommand(ctx, conn, method, params)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var response struct {
		ViewCursor string `json:"viewCursor"`
		Session    struct {
			SessionID  string `json:"sessionId"`
			ModelID    string `json:"modelId"`
			ProviderID string `json:"providerId"`
		} `json:"session"`
		PendingRequests []map[string]any `json:"pendingRequests"`
		History         struct {
			Mode  string           `json:"mode"`
			Items []map[string]any `json:"items"`
		} `json:"history"`
	}
	if err = json.Unmarshal(result, &response); err != nil {
		_ = conn.Close()
		return nil, err
	}
	id := response.Session.SessionID
	if id == "" {
		_ = conn.Close()
		return nil, errors.New("Muse session/start returned no sessionId")
	}
	if response.ViewCursor == "" {
		_ = conn.Close()
		return nil, errors.New("Muse session returned no viewCursor; reopen the session")
	}
	model := response.Session.ModelID
	if model == "" {
		model = cfg.Model
	}
	if cfg.SessionHandle != "" {
		if cfg.Model != "" {
			_, err = museCommand(ctx, conn, "session/setModel", map[string]any{"commandId": museCommandID(), "sessionId": id, "model": map[string]any{"providerId": response.Session.ProviderID, "modelId": cfg.Model}})
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
			model = cfg.Model
		}
		if cfg.ModeID != "" {
			_, err = museCommand(ctx, conn, "session/setApprovalMode", map[string]any{"commandId": museCommandID(), "sessionId": id, "mode": museApprovalMode(cfg.ModeID)})
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
	}
	session = &MuseSession{quotaID: rand.Text(), quotaOwner: quotaOwner, conn: conn, id: id, model: model, modelProvider: response.Session.ProviderID, modeID: museApprovalMode(cfg.ModeID), systemPrompt: cfg.SystemPrompt, thinking: cfg.ThinkingOptionID, status: "idle", finish: closedSignal(), subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}, pendingQuestions: map[string]map[string]any{}, viewCursor: response.ViewCursor}
	s := session
	for _, pending := range response.PendingRequests {
		kind := museString(pending["kind"])
		if kind != "approval" && kind != "userInput" {
			continue
		}
		raw, pendingErr := conn.Request(ctx, "approval/listPending", map[string]any{"sessionId": id})
		var snapshot struct {
			Approvals  []map[string]any `json:"approvals"`
			UserInputs []map[string]any `json:"userInputs"`
		}
		if pendingErr == nil {
			pendingErr = json.Unmarshal(raw, &snapshot)
		}
		if pendingErr != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("restore Muse pending requests: %w", pendingErr)
		}
		response.PendingRequests = append(snapshot.Approvals, snapshot.UserInputs...)
		break
	}
	for _, pending := range response.PendingRequests {
		if id := museString(pending["approvalId"]); id != "" {
			s.pendingPermissions[id] = pending
		} else if id := museString(pending["userInputId"]); id != "" {
			s.pendingQuestions[id] = pending
		}
	}
	for _, item := range response.History.Items {
		if museString(item["itemId"]) != "" && museString(item["kind"]) != "" {
			s.applyMuseItem(item)
			continue
		}
		text := museString(item["text"])
		if text == "" {
			text = museString(item["message"])
		}
		if text == "" {
			text = museString(item["displayText"])
		}
		if text == "" {
			continue
		}
		typ := "assistant_message"
		if museString(item["role"]) == "user" {
			typ = "user_message"
		}
		s.seq++
		s.timeline = append(s.timeline, sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Timestamp: museString(item["timestamp"]), Item: sdk.TimelineItem{Type: typ, Text: text, MessageID: museString(item["itemId"])}})
	}
	// Repair the notification suffix before publishing the session, even for a new session.
	s.recoverMuseView(ctx, "")
	// Replay notifications received while resume/read was in flight after the inline snapshot.
	startupMu.Lock()
	for _, notification := range startupNotifications {
		s.handleNotification(notification.method, notification.params)
	}
	startupNotifications = nil
	startupReady = true
	startupMu.Unlock()
	s.refreshMuseChildren()
	conn.OnExit(s.handleProcessExit)
	return s, nil
}
func museSessionConfig(cfg LaunchConfig) map[string]any {
	// MSP SessionConfig currently admits mcpServers only. System instructions have no native
	// system-role channel; they are carried as text input on each turn below. Provider options are
	// not an MSP wire field and are not forwarded as unknown session config keys.
	return map[string]any{"mcpServers": museMCPServers(cfg.MCPServers)}
}

func (s *MuseSession) handleProcessExit(processErr error) {
	s.notificationMu.Lock()
	defer s.notificationMu.Unlock()
	s.stopMuseRecovery()
	s.failMuseRuntime(processErr)
}

// Caller serializes this with notification projection.
func (s *MuseSession) failMuseRuntime(processErr error) {
	s.mu.Lock()
	if s.closed || s.status == "closed" {
		s.mu.Unlock()
		return
	}
	message := "Muse process exited"
	if processErr != nil {
		message = processErr.Error()
	}
	wasRunning := s.status == "running"
	turnID := s.activeTurnID
	turnToken := s.activeCommandID
	s.status = "closed"
	s.startingTurn = false
	s.earlyTurnTerminals = nil
	s.lastError = message
	callbacks := s.subsValues()
	if wasRunning {
		s.turnErr = errors.New(message)
		s.activeTurnID = ""
		close(s.finish)
	}
	s.mu.Unlock()
	if wasRunning {
		for _, fn := range callbacks {
			fn(map[string]any{"type": "byspace_turn_failed", "turnId": turnID, "turnToken": turnToken, "error": message})
		}
	}
}

func (s *MuseSession) processMuseNotification(method string, raw any) {
	params, _ := raw.(map[string]any)
	if sid, _ := params["sessionId"].(string); sid != "" && sid != s.id {
		return
	}
	if strings.HasPrefix(method, "view/") {
		return
	}
	if method == "turn/started" {
		turnID, _ := params["turnId"].(string)
		commandID, _ := params["commandId"].(string)
		s.mu.Lock()
		var callbacks []func(map[string]any)
		var event map[string]any
		if s.status == "running" && turnID != "" && (commandID == "" || commandID == s.activeCommandID) && (s.activeTurnID == "" || s.activeTurnID == turnID) {
			s.activeTurnID = turnID
			if !s.activeTurnStarted {
				s.activeTurnStarted = true
				callbacks = s.subsValues()
				event = map[string]any{"type": "byspace_turn_started", "turnId": turnID, "turnToken": s.activeCommandID}
			}
		}
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(event)
		}
		return
	}
	if method == "userInput/requested" {
		id, _ := params["userInputId"].(string)
		if id != "" {
			request := normalizeMuseQuestion(params)
			s.mu.Lock()
			s.pendingQuestions[id] = params
			s.keepPendingCard(id, request)
			callbacks := s.subsValues()
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "permission_requested", "requestId": id, "request": request})
			}
		}
		return
	}
	if method == "userInput/settled" {
		id, _ := params["userInputId"].(string)
		if s.museSettlementMatchesTurn(params, true) {
			s.resolveMusePermission(id, true)
		}
		return
	}
	if method == "approval/requested" || method == "approval/updated" {
		choices, _ := params["availableChoices"].([]any)
		if len(choices) == 0 && params["status"] == "resolved" {
			return
		}
		id, _ := params["approvalId"].(string)
		if id != "" {
			s.mu.Lock()
			if previous := s.pendingPermissions[id]; !reflect.DeepEqual(previous["currentRequirementId"], params["currentRequirementId"]) {
				delete(s.pendingResponses, id)
			}
			request := normalizeMuseApproval(params)
			s.pendingPermissions[id] = params
			s.keepPendingCard(id, request)
			callbacks := s.subsValues()
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "permission_requested", "requestId": id, "request": request})
			}
		}
		return
	}
	if method == "approval/resolved" {
		id, _ := params["approvalId"].(string)
		if s.museSettlementMatchesTurn(params, false) {
			s.resolveMusePermission(id, false)
		}
		return
	}
	if method == "subagent/updated" || method == "session/childUpdated" {
		s.upsertMuseChild(params)
		return
	}
	if method == "skill/changed" {
		go func() {
			commands, err := s.GetCommands(context.Background())
			if err != nil {
				return
			}
			s.mu.Lock()
			callbacks := s.subsValues()
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "commands_updated", "commands": commands})
			}
		}()
		return
	}
	if method == "session/modelChanged" || method == "session/approvalModeChanged" || method == "session/reasoningEffortChanged" {
		s.mu.Lock()
		event := map[string]any{}
		switch method {
		case "session/modelChanged":
			if modelID := museString(params["modelId"]); modelID != "" {
				s.model = modelID
			}
			if providerID := museString(params["providerId"]); providerID != "" {
				s.modelProvider = providerID
			}
			event = map[string]any{"type": "model_changed", "provider": s.modelProvider, "modelId": s.model}
		case "session/approvalModeChanged":
			if mode := museString(params["mode"]); mode != "" {
				s.modeID = mode
			}
			event = map[string]any{"type": "mode_changed", "currentModeId": s.modeID}
		case "session/reasoningEffortChanged":
			if effort := museString(params["reasoningEffort"]); effort != "" {
				s.thinking = effort
			}
			event = map[string]any{"type": "thinking_option_changed", "thinkingOptionId": s.thinking}
		}
		callbacks := s.subsValues()
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(event)
		}
		return
	}
	if method == "session/tokenUsage" || method == "session/contextUsage" {
		s.mu.Lock()
		if s.usage == nil {
			s.usage = &sdk.AgentUsage{}
		}
		if cumulative, ok := params["cumulative"].(map[string]any); ok {
			if v, ok := cumulative["promptTokens"].(float64); ok {
				s.usage.InputTokens = int(v)
			}
			if v, ok := cumulative["outputTokens"].(float64); ok {
				s.usage.OutputTokens = int(v)
			}
			if v, ok := cumulative["cacheReadTokens"].(float64); ok {
				s.usage.CachedInputTokens = int(v)
			}
			if cost, ok := cumulative["cost"].(map[string]any); ok {
				partial, _ := cost["partial"].(bool)
				if !partial {
					if v, ok := cost["usd"].(float64); ok {
						s.usage.TotalCostUSD = v
					}
				}
			}
		}
		if usage, ok := params["usage"].(map[string]any); ok {
			if v, ok := usage["cachedTokens"].(float64); ok && s.usage.CachedInputTokens == 0 {
				s.usage.CachedInputTokens = int(v)
			}
		}
		if v, ok := params["usedTokens"].(float64); ok {
			x := int(v)
			s.usage.ContextWindowUsedTokens = &x
		}
		if v, ok := params["windowTokens"].(float64); ok {
			x := int(v)
			s.usage.ContextWindowMaxTokens = &x
		}
		usage := *s.usage
		callbacks := s.subsValues()
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(map[string]any{"type": "usage_updated", "usage": usage})
		}
		return
	}
	if method == "turn/completed" || method == "turn/failed" || method == "turn/cancelled" || method == "turn/canceled" {
		turnID, _ := params["turnId"].(string)
		s.finishMuseTurn(turnID, method, params)
		return
	}
	if method == "item/started" || method == "item/updated" || method == "item/completed" {
		item, ok := params["item"].(map[string]any)
		if !ok {
			return
		}
		s.applyMuseItem(item)
		return
	}
	if method == "item/delta" {
		itemID, _ := params["itemId"].(string)
		field, _ := params["field"].(string)
		if field == "" {
			field = "text"
		}
		delta, _ := params["delta"].(string)
		index, hasIndex := museNumber(params["index"])
		s.mu.Lock()
		item := s.nativeItems[itemID]
		if item == nil {
			s.mu.Unlock()
			return
		}
		switch field {
		case "text", "displayText", "visibleOutput", "patch":
			current, _ := item[field].(string)
			item[field] = current + delta
		case "summary":
			if !hasIndex || index < 0 {
				s.mu.Unlock()
				return
			}
			summary, _ := item["summary"].([]any)
			for len(summary) <= index {
				summary = append(summary, "")
			}
			current, _ := summary[index].(string)
			summary[index] = current + delta
			item["summary"] = summary
		default:
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		s.applyMuseItem(item)
	}

}
func (s *MuseSession) finishMuseTurn(turnID, method string, params map[string]any) {
	s.mu.Lock()
	if turnID == "" {
		s.mu.Unlock()
		return
	}
	if turnID != s.activeTurnID {
		if s.startingTurn && s.status == "running" && s.activeTurnID == "" {
			eventCommand, _ := params["commandId"].(string)
			if eventCommand == "" || eventCommand == s.activeCommandID {
				if s.earlyTurnTerminals == nil {
					s.earlyTurnTerminals = make(map[string]museTurnTerminal)
				}
				s.earlyTurnTerminals[turnID] = museTurnTerminal{method: method, params: params}
			}
		}
		s.mu.Unlock()
		return
	}
	commandID := s.activeCommandID
	if eventCommand, _ := params["commandId"].(string); eventCommand != "" && eventCommand != commandID {
		s.mu.Unlock()
		return
	}
	errText, _ := params["error"].(string)
	if detail, ok := params["error"].(map[string]any); ok {
		errText = museString(detail["message"])
	}
	var outcome error
	event := map[string]any{"type": "agent_end", "turnId": turnID, "turnToken": commandID}
	terminal := museString(params["terminal"])
	if method == "turn/failed" || terminal == "failed" || params["error"] != nil {
		if errText == "" {
			errText = "Muse turn failed"
		}
		outcome = errors.New(errText)
		event = map[string]any{"type": "byspace_turn_failed", "turnId": turnID, "turnToken": commandID, "error": errText}
	}
	if method == "turn/cancelled" || method == "turn/canceled" || terminal == "cancelled" || terminal == "canceled" {
		event = map[string]any{"type": "byspace_turn_canceled", "turnId": turnID, "turnToken": commandID, "reason": "Interrupted"}
	}
	s.turnErr = outcome
	s.activeTurnID = ""
	s.status = "idle"
	s.interrupting = false
	if s.finish != nil {
		close(s.finish)
	}
	callbacks := s.subsValues()
	s.mu.Unlock()
	for _, fn := range callbacks {
		fn(event)
	}
}

func museNumber(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		return int(number), true
	case int:
		return number, true
	default:
		return 0, false
	}
}

func (s *MuseSession) applyMuseItem(item map[string]any) {
	id, _ := item["itemId"].(string)
	if id == "" {
		return
	}
	revision, _ := museNumber(item["revision"])
	kind, _ := item["kind"].(string)
	text, _ := item["text"].(string)
	display, _ := item["displayText"].(string)
	if display != "" {
		text = display
	}
	status, _ := item["status"].(string)
	if kind == "subagent" || kind == "workflow" {
		s.upsertMuseChild(item)
	}
	var normalized sdk.TimelineItem
	switch kind {
	case "userMessage":
		normalized = sdk.TimelineItem{Type: "user_message", Text: sdk.StripChatHistory(text), MessageID: id}
	case "agentMessage":
		normalized = sdk.TimelineItem{Type: "assistant_message", Text: text, MessageID: id}
	case "reasoning":
		summary, _ := item["summary"].([]any)
		parts := make([]string, 0, len(summary))
		for _, value := range summary {
			if part, ok := value.(string); ok {
				parts = append(parts, part)
			}
		}
		normalized = sdk.TimelineItem{Type: "reasoning", Text: strings.Join(parts, "\n"), MessageID: id}
	case "toolCall", "workflow", "subagent":
		tool, _ := item["tool"].(string)
		if tool == "" {
			tool = kind
		}
		callID, _ := item["callId"].(string)
		if callID == "" {
			callID = id
		}
		mappedStatus := museItemStatus(status, item["controlStatus"], item["result"])
		output := item["visibleOutput"]
		if output == nil {
			output = item["result"]
		}
		normalized = sdk.TimelineItem{Type: "tool_call", CallID: callID, Name: tool, Status: mappedStatus, Detail: sdk.BuildToolCallDetail(tool, item["args"], output)}
	case "compaction":
		trigger, _ := item["trigger"].(string)
		preTokens, _ := museNumber(item["preTokens"])
		mappedStatus := status
		if mappedStatus == "inProgress" {
			mappedStatus = "running"
		}
		normalized = sdk.TimelineItem{Type: "compaction", Status: mappedStatus, Trigger: trigger, PreTokens: preTokens}
	case "notification":
		level, _ := item["level"].(string)
		normalized = sdk.TimelineItem{Type: "notification", Level: level, Message: text}
	case "error":
		normalized = sdk.TimelineItem{Type: "error", Message: text}
	case "customMessage":
		customType, _ := item["customType"].(string)
		visible, _ := item["display"].(bool)
		content, _ := item["content"].(string)
		normalized = sdk.TimelineItem{Type: "custom_message", CustomType: customType, Display: visible, Content: content, Details: item["details"]}
	default:
		return
	}

	s.mu.Lock()
	if s.nativeItems == nil {
		s.nativeItems = map[string]map[string]any{}
		s.nativeRevisions = map[string]float64{}
		s.nativeTimelineSeq = map[string]int{}
	}
	if revision > 0 && float64(revision) < s.nativeRevisions[id] {
		s.mu.Unlock()
		return
	}
	if revision > 0 {
		s.nativeRevisions[id] = float64(revision)
	}
	s.nativeItems[id] = item
	commandID, _ := item["commandId"].(string)
	timestamp := firstString(item, "recordedAt", "timestamp")
	if seq, exists := s.nativeTimelineSeq[id]; exists {
		index := seq - 1
		s.timeline[index].Item = normalized
		if timestamp != "" {
			s.timeline[index].Timestamp = timestamp
		}
		entry := s.timeline[index]
		callbacks := s.subsValues()
		turnID := s.activeTurnID
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(map[string]any{"type": "byspace_stream_timeline", "seq": entry.Seq, "turnId": turnID, "item": entry.Item, "replace": true})
		}
		return
	}
	for i := range s.timeline {
		correlatedPrompt := normalized.Type == "user_message" && commandID != "" && commandID == s.activeCommandID && s.timeline[i].Item.Type == "user_message" && s.timeline[i].Item.MessageID == ""
		if correlatedPrompt || s.timeline[i].Item.MessageID == id || s.timeline[i].Item.CallID == id {
			if correlatedPrompt {
				normalized.OptimisticMessageID = s.timeline[i].Item.OptimisticMessageID
			}
			s.nativeTimelineSeq[id] = i + 1
			s.timeline[i].Item = normalized
			if timestamp != "" {
				s.timeline[i].Timestamp = timestamp
			}
			entry := s.timeline[i]
			callbacks := s.subsValues()
			turnID := s.activeTurnID
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "byspace_stream_timeline", "seq": entry.Seq, "turnId": turnID, "item": entry.Item, "replace": true})
			}
			return
		}
	}
	if timestamp == "" {
		timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	s.seq++
	entry := sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, TurnID: s.activeTurnID, Timestamp: timestamp, Item: normalized}
	s.timeline = append(s.timeline, entry)
	s.nativeTimelineSeq[id] = len(s.timeline)
	callbacks := s.subsValues()
	turnID := s.activeTurnID
	s.mu.Unlock()
	for _, fn := range callbacks {
		fn(map[string]any{"type": "byspace_stream_timeline", "seq": entry.Seq, "turnId": turnID, "item": entry.Item})
	}
}

func museItemStatus(status string, controlStatus any, result any) string {
	if outcome, ok := result.(map[string]any); ok {
		if failed, _ := outcome["isError"].(bool); failed {
			return "failed"
		}
		if resultStatus, _ := outcome["status"].(string); resultStatus == "failed" || resultStatus == "error" {
			return "failed"
		}
	}
	if status == "completed" || controlStatus == "resultReady" {
		return "completed"
	}
	if status == "cancelled" || status == "canceled" || controlStatus == "cancelled" || controlStatus == "canceled" {
		return "canceled"
	}
	if status == "failed" || status == "error" || controlStatus == "failed" || controlStatus == "error" {
		return "failed"
	}
	return "running"
}

func (s *MuseSession) subsValues() []func(map[string]any) {
	out := make([]func(map[string]any), 0, len(s.subs))
	for _, fn := range s.subs {
		out = append(out, fn)
	}
	return out
}
func (s *MuseSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = fn
	s.mu.Unlock()
	return func() { s.mu.Lock(); delete(s.subs, id); s.mu.Unlock() }
}

func museCommandID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(fmt.Errorf("generate Muse command UUID: %w", err))
	}
	// MSP command ids are UUIDv7. Preserve the millisecond timestamp and set the UUID
	// version/variant bits so retries remain identifiable to Muse's idempotency layer.
	now := uint64(time.Now().UnixMilli())
	for i := 5; i >= 0; i-- {
		id[i] = byte(now)
		now >>= 8
	}
	id[6] = (id[6] & 0x0f) | 0x70
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
}
func museMCPServers(servers map[string]sdk.MCPServerConfig) map[string]any {
	out := make(map[string]any, len(servers))
	for id, server := range servers {
		switch server.Type {
		case "stdio":
			out[id] = map[string]any{"transport": "stdio", "command": server.Command, "args": server.Args, "env": server.Env, "framing": "lineDelimitedJson"}
		case "http", "streamableHttp":
			out[id] = map[string]any{"transport": "streamableHttp", "url": server.URL, "headers": server.Headers}
		}
	}
	return out
}

func museTurnInput(message string, commands []sdk.SlashCommand) (map[string]any, string) {
	if strings.HasPrefix(message, "/") {
		parts := strings.Fields(message[1:])
		if len(parts) > 0 {
			for _, cmd := range commands {
				if cmd.Name == parts[0] && cmd.Kind == "skill" {
					return map[string]any{"type": "skill", "selector": cmd.Name, "arguments": strings.TrimSpace(strings.TrimPrefix(message[1:], parts[0]))}, message
				}
			}
		}
	}
	return map[string]any{"type": "text", "text": message}, message
}
func museApprovalMode(mode string) string {
	switch mode {
	case "", "onRequest":
		return "onRequest"
	case "promptUnmatched", "denyUnmatched", "allowAll":
		return mode
	default:
		return "onRequest"
	}
}

func (s *MuseSession) Status() string { s.mu.Lock(); defer s.mu.Unlock(); return s.status }
func (s *MuseSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.TimelineEntry(nil), s.timeline...)
}
func (s *MuseSession) SeedTimeline(e []sdk.TimelineEntry) {
	s.mu.Lock()
	s.timeline = append([]sdk.TimelineEntry(nil), e...)
	for _, x := range e {
		if x.SeqEnd > s.seq {
			s.seq = x.SeqEnd
		}
	}
	s.mu.Unlock()
}
func (s *MuseSession) StreamSeq() int { s.mu.Lock(); defer s.mu.Unlock(); return s.seq }
func (s *MuseSession) Usage(context.Context) *sdk.AgentUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage == nil {
		return nil
	}
	copy := *s.usage
	return &copy
}
func (s *MuseSession) TurnToken() string { s.mu.Lock(); defer s.mu.Unlock(); return s.activeCommandID }
func (s *MuseSession) LastError() string { s.mu.Lock(); defer s.mu.Unlock(); return s.lastError }
func (s *MuseSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.activeTurnID, ""
}
func (s *MuseSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}
func (s *MuseSession) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.optimisticMessageID = id
	s.mu.Unlock()
}
func (s *MuseSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	if sdk.ChatHistoryText(ctx) == "" && len(images) == 0 && strings.HasPrefix(message, "/compact") && (message == "/compact" || strings.HasPrefix(message, "/compact ")) {
		return s.compact(ctx, strings.TrimSpace(strings.TrimPrefix(message, "/compact")))
	}
	return s.sendTurn(ctx, message, images, "queue")
}
func (s *MuseSession) compact(ctx context.Context, _ string) error {
	params := map[string]any{"commandId": museCommandID(), "sessionId": s.id}
	_, err := museCommand(ctx, s.conn, "session/compact", params)
	return err
}
func (s *MuseSession) sendTurn(ctx context.Context, message string, images []sdk.ImageContent, delivery string) error {
	defer func() {
		s.notificationMu.Lock()
		s.armMuseRecovery()
		s.notificationMu.Unlock()
	}()
	s.mu.Lock()
	if s.closed || s.status == "closed" {
		s.mu.Unlock()
		return errors.New("Muse session is closed")
	}
	if s.status == "running" {
		s.mu.Unlock()
		return errors.New("Muse turn is already running")
	}
	s.turnCounter++
	epoch := s.turnCounter
	commandID := museCommandID()
	s.activeCommandID = commandID
	s.activeTurnID = ""
	s.activeTurnStarted = false
	s.turnErr = nil
	s.interrupting = false
	s.status = "running"
	s.finish = make(chan struct{})
	s.startingTurn = true
	s.earlyTurnTerminals = nil
	optimisticID := s.optimisticMessageID
	s.optimisticMessageID = ""
	s.seq++
	s.timeline = append(s.timeline, sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Item: sdk.TimelineItem{Type: "user_message", Text: message, OptimisticMessageID: optimisticID}})
	commands := append([]sdk.SlashCommand(nil), s.commands...)
	s.mu.Unlock()
	turnInput, displayText := museTurnInput(message, commands)
	input := make([]map[string]any, 0, len(images)+3)
	if history := sdk.ChatHistoryText(ctx); history != "" {
		turnInput = map[string]any{"type": "text", "text": message}
		displayText = message
		input = append(input, map[string]any{"type": "text", "text": history})
	}
	if instructions := strings.TrimSpace(s.systemPrompt); instructions != "" {
		input = append(input, map[string]any{"type": "text", "text": "Instructions from the host:\n" + instructions})
	}
	input = append(input, turnInput)
	for _, image := range images {
		input = append(input, map[string]any{"type": "image", "base64Data": image.Data, "mediaType": image.MimeType})
	}
	params := map[string]any{"commandId": commandID, "sessionId": s.id, "input": input, "displayText": displayText, "ifBusy": delivery, "reasoningEffort": s.currentThinking()}
	result, err := museCommand(ctx, s.conn, "turn/start", params)
	var response struct {
		TurnID      string `json:"turnId"`
		Disposition string `json:"disposition"`
		CommandID   string `json:"commandId"`
	}
	if err == nil {
		err = json.Unmarshal(result, &response)
		if err == nil && response.TurnID == "" {
			err = errors.New("Muse turn/start returned no turnId")
		}
		if err == nil && response.CommandID != "" && response.CommandID != commandID {
			err = errors.New("Muse turn/start returned a different commandId")
		}
	}
	s.mu.Lock()
	s.startingTurn = false
	earlyTerminals := s.earlyTurnTerminals
	s.earlyTurnTerminals = nil
	if err != nil {
		if s.turnCounter == epoch && s.status == "running" {
			s.status = "idle"
			s.lastError = err.Error()
			s.turnErr = err
			close(s.finish)
		}
		s.mu.Unlock()
		return err
	}
	var replay *museTurnTerminal
	if s.turnCounter == epoch && s.status == "running" {
		if s.activeTurnID == "" {
			s.activeTurnID = response.TurnID
		} else if s.activeTurnID != response.TurnID {
			s.mu.Unlock()
			return errors.New("Muse turn/start returned a different active turn")
		}
		if response.Disposition == "rejected" || response.Disposition == "dropped" {
			s.status = "idle"
			s.activeTurnID = ""
			s.turnErr = errors.New("Muse did not accept the turn")
			s.lastError = s.turnErr.Error()
			close(s.finish)
			err = s.turnErr
		} else if early, ok := earlyTerminals[response.TurnID]; ok && s.status == "running" {
			copy := early
			replay = &copy
		}
	}
	s.mu.Unlock()
	if replay != nil {
		s.finishMuseTurn(response.TurnID, replay.method, replay.params)
	}
	return err
}
func museRetryable(err error) bool {
	var response *msp.ResponseError
	if !errors.As(err, &response) {
		return false
	}
	kind, _ := response.Data["kind"].(string)
	return kind == "overloaded" || kind == "backpressured"
}
func (s *MuseSession) Steer(ctx context.Context, message string, images []sdk.ImageContent) error {
	return s.sendTurn(ctx, message, images, "steer")
}
func (s *MuseSession) Abort(ctx context.Context) error {
	defer func() {
		s.notificationMu.Lock()
		s.armMuseRecovery()
		s.notificationMu.Unlock()
	}()
	s.mu.Lock()
	turnID := s.activeTurnID
	if s.status != "running" {
		s.mu.Unlock()
		return nil
	}
	if s.interrupting {
		ch := s.finish
		s.mu.Unlock()
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.interrupting = true
	commandID := s.activeCommandID
	finish := s.finish
	s.mu.Unlock()
	interruptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := museCommand(interruptCtx, s.conn, "turn/interrupt", map[string]any{"sessionId": s.id, "turnId": turnID, "commandId": museCommandID()})
	if err != nil {
		s.mu.Lock()
		if s.activeCommandID == commandID {
			s.interrupting = false
		}
		s.mu.Unlock()
		return err
	}
	select {
	case <-finish:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.activeCommandID == commandID {
			return s.turnErr
		}
		return nil
	case <-interruptCtx.Done():
		failure := errors.New("Muse did not confirm cancellation; reopen the session before sending another prompt")
		s.handleProcessExit(failure)
		_ = s.conn.Close()
		return failure
	}
}
func (s *MuseSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	ch := s.finish
	s.mu.Unlock()
	select {
	case <-ch:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.turnErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *MuseSession) GetState(context.Context) (*sdk.SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &sdk.SessionState{SessionID: s.id, Model: &sdk.Model{Provider: s.modelProvider, ID: s.model}, ThinkingLevel: s.thinking, IsStreaming: s.status == "running"}, nil
}
func (s *MuseSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	_, err := museCommand(ctx, s.conn, "session/setModel", map[string]any{"commandId": museCommandID(), "sessionId": s.id, "model": map[string]any{"providerId": provider, "modelId": modelID}})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.model, s.modelProvider = modelID, provider
	s.mu.Unlock()
	return &sdk.Model{Provider: provider, ID: modelID}, nil
}
func (s *MuseSession) SetMode(ctx context.Context, modeID string) error {
	mode := museApprovalMode(modeID)
	if mode != modeID {
		return errors.New("unsupported Muse approval mode")
	}
	_, err := museCommand(ctx, s.conn, "session/setApprovalMode", map[string]any{"commandId": museCommandID(), "sessionId": s.id, "mode": mode})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.modeID = mode
	s.mu.Unlock()
	return nil
}
func (s *MuseSession) SetThinkingLevel(ctx context.Context, level string) error {
	_, err := museCommand(ctx, s.conn, "session/setReasoningEffort", map[string]any{"commandId": museCommandID(), "sessionId": s.id, "reasoningEffort": level})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.thinking = level
	s.mu.Unlock()
	return nil
}
func (s *MuseSession) currentThinking() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinking
}
func (s *MuseSession) GetCommands(ctx context.Context) ([]sdk.SlashCommand, error) {
	raw, err := s.conn.Request(ctx, "skill/list", map[string]any{"sessionId": s.id})
	if err != nil {
		return nil, err
	}
	var response struct {
		Skills []struct {
			Selector     string `json:"selector"`
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
		} `json:"skills"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	commands := []sdk.SlashCommand{{Name: "compact", Description: "Compact conversation context", ArgumentHint: ""}}
	for _, skill := range response.Skills {
		if skill.Selector != "compact" {
			commands = append(commands, sdk.SlashCommand{Name: skill.Selector, Description: skill.Description, ArgumentHint: skill.ArgumentHint, Kind: "skill"})
		}
	}
	s.mu.Lock()
	s.commands = commands
	s.mu.Unlock()
	return append([]sdk.SlashCommand(nil), commands...), nil
}
func (s *MuseSession) keepPendingCard(id string, card map[string]any) {
	if s.pendingCards == nil {
		s.pendingCards = make(map[string]map[string]any)
	}
	s.pendingCards[id] = card
}

func (s *MuseSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions)+len(s.pendingQuestions))
	for id, p := range s.pendingPermissions {
		if s.pendingCards[id] == nil {
			s.keepPendingCard(id, normalizeMuseApproval(p))
		}
		out = append(out, s.pendingCards[id])
	}
	for id, p := range s.pendingQuestions {
		if s.pendingCards[id] == nil {
			s.keepPendingCard(id, normalizeMuseQuestion(p))
		}
		out = append(out, s.pendingCards[id])
	}
	return out
}

// Permission responses are admissions; only the native view settles a request.
func (s *MuseSession) PermissionResponsesAreAdmissions() bool { return true }

func (s *MuseSession) RespondToPermission(id string, resp map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), musePermissionAdmissionTimeout)
	defer cancel()
	return s.respondToPermission(ctx, id, resp)
}

func (s *MuseSession) respondToPermission(ctx context.Context, id string, resp map[string]any) error {
	return s.replyPending(ctx, id, resp, nil)
}
func (s *MuseSession) RespondToPendingPermission(id string, resp, expected map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), musePermissionAdmissionTimeout)
	defer cancel()
	return s.replyPending(ctx, id, resp, expected)
}
func (s *MuseSession) replyPending(ctx context.Context, id string, resp, expected map[string]any) error {
	encoded, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("invalid Muse permission response: %w", err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(encoded, &snapshot); err != nil {
		return fmt.Errorf("invalid Muse permission response: %w", err)
	}
	responseKey := string(encoded)
	s.mu.Lock()
	question, isQuestion := s.pendingQuestions[id]
	approval, isApproval := s.pendingPermissions[id]
	missing := !isQuestion && !isApproval
	replaced := expected != nil && !sdk.SamePermission(s.pendingCards[id], expected)
	if missing || replaced {
		s.mu.Unlock()
		return errors.New("unknown Muse permission")
	}
	if isApproval {
		metadata, _ := resp["metadata"].(map[string]any)
		expected, supplied := metadata["requirementId"]
		if !supplied || expected == nil {
			s.mu.Unlock()
			return errors.New("Muse approval requires the displayed requirementId; inspect the pending request before deciding")
		}
		if !reflect.DeepEqual(expected, approval["currentRequirementId"]) {
			s.mu.Unlock()
			return errors.New("Muse approval requirement changed; review the current request")
		}
	}
	claim := s.pendingResponses[id]
	if claim != nil {
		if claim.state != musePermissionUnconfirmed {
			s.mu.Unlock()
			return errors.New("Muse response already admitted or in progress; awaiting native settlement")
		}
		if responseKey != claim.responseKey {
			s.mu.Unlock()
			return errors.New("Muse admission is unconfirmed; retry the original response or wait for native settlement")
		}
		claim.state = musePermissionInFlight
	} else {
		params := map[string]any{"sessionId": s.id, "commandId": museCommandID()}
		method := "approval/decide"
		var err error
		if isQuestion {
			params["userInputId"] = id
			if snapshot["behavior"] == "deny" {
				method = "userInput/cancel"
				if reason, ok := snapshot["message"].(string); ok {
					params["reason"] = reason
				}
			} else {
				method = "userInput/answer"
				params["answers"], err = museQuestionAnswers(question, snapshot)
			}
		} else {
			params["approvalId"] = id
			params["choiceId"], params["requirementId"], err = museApprovalChoice(approval, snapshot)
		}
		if err != nil {
			s.mu.Unlock()
			return err
		}
		claim = &musePermissionResponse{response: snapshot, responseKey: responseKey, method: method, params: params, state: musePermissionInFlight}
		if s.pendingResponses == nil {
			s.pendingResponses = make(map[string]*musePermissionResponse)
		}
		s.pendingResponses[id] = claim
	}
	s.mu.Unlock()
	result, err := museCommand(ctx, s.conn, claim.method, claim.params)
	if err == nil {
		var ack struct {
			CommandID string `json:"commandId"`
			Status    string `json:"status"`
		}
		if decodeErr := json.Unmarshal(result, &ack); decodeErr != nil {
			err = fmt.Errorf("invalid Muse admission: %w", decodeErr)
		} else if ack.CommandID != claim.params["commandId"] || ack.Status != "accepted" {
			err = errors.New("invalid Muse command admission acknowledgement")
		}
	}
	s.mu.Lock()
	if s.pendingResponses[id] == claim {
		var rejection *msp.ResponseError
		switch {
		case err == nil:
			claim.state = musePermissionAdmitted
		case errors.As(err, &rejection) && rejection.Code != -1:
			delete(s.pendingResponses, id)
		default:
			// A timeout, exit or invalid ACK does not prove that intake rejected the
			// command. Explicit retry must replay its original ID and payload.
			claim.state = musePermissionUnconfirmed
		}
	}
	s.mu.Unlock()
	return err
}

func (s *MuseSession) museSettlementMatchesTurn(params map[string]any, question bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.pendingPermissions[museString(params["approvalId"])]
	if question {
		pending = s.pendingQuestions[museString(params["userInputId"])]
	}
	turn := museString(params["turnId"])
	owner := museString(pending["turnId"])
	return turn == "" || owner == "" || turn == owner
}

func (s *MuseSession) resolveMusePermission(id string, question bool) {
	s.mu.Lock()
	var pending map[string]map[string]any
	if question {
		pending = s.pendingQuestions
	} else {
		pending = s.pendingPermissions
	}
	if _, ok := pending[id]; !ok {
		s.mu.Unlock()
		return
	}
	delete(pending, id)
	delete(s.pendingCards, id)
	// Native settlement may race the command acknowledgement on the reader.
	// Preserve the user's actual decision while it is in flight.
	var resolution map[string]any
	if claim := s.pendingResponses[id]; claim != nil {
		resolution = claim.response
	}
	delete(s.pendingResponses, id)
	if resolution == nil {
		resolution = map[string]any{"behavior": "deny", "message": "Request closed by Muse."}
	}
	callbacks := s.subsValues()
	s.mu.Unlock()
	for _, fn := range callbacks {
		fn(map[string]any{"type": "permission_resolved", "requestId": id, "resolution": resolution})
	}
}

func normalizeMuseApproval(native map[string]any) map[string]any {
	id := museString(native["approvalId"])
	name := museString(native["toolName"])
	if name == "" {
		name = museString(native["name"])
	}
	choices, _ := native["availableChoices"].([]any)
	actions := make([]any, 0, len(choices))
	for _, raw := range choices {
		choice, _ := raw.(map[string]any)
		if choice == nil {
			continue
		}
		decision := museString(choice["decision"])
		behavior := "deny"
		if decision == "approved" {
			behavior = "allow"
		}
		label := museString(choice["label"])
		if label == "" {
			label = museString(choice["description"])
		}
		if label == "" {
			label = behavior
		}
		actions = append(actions, map[string]any{"id": choice["choiceId"], "label": label, "behavior": behavior, "scope": choice["scope"]})
	}
	metadata := map[string]any{"nativeApprovalId": id, "requirementId": native["currentRequirementId"]}
	request := map[string]any{"id": id, "provider": "muse", "kind": "tool", "name": name, "title": name, "input": native["toolInput"], "actions": actions, "metadata": metadata}
	return request
}

func normalizeMuseQuestion(native map[string]any) map[string]any {
	id := museString(native["userInputId"])
	questions, _ := native["questions"].([]any)
	normalized := make([]any, 0, len(questions))
	for _, raw := range questions {
		q, _ := raw.(map[string]any)
		if q == nil {
			continue
		}
		selection, _ := q["selection"].(map[string]any)
		options, _ := q["options"].([]any)
		item := map[string]any{"id": q["id"], "header": q["header"], "question": q["question"], "options": options, "optional": q["optional"] == true, "selectionMode": selection["mode"], "allowFreeText": selection["allowFreeText"] == true, "multiSelect": selection["mode"] == "multiple", "allowOther": selection["allowFreeText"] == true, "allowEmpty": selection["minSelections"] == float64(0) || q["optional"] == true}
		if item["allowEmpty"] == true && len(options) == 0 {
			item["submitOnDismiss"] = true
		}
		normalized = append(normalized, item)
	}
	return map[string]any{"id": id, "provider": "muse", "kind": "question", "name": native["toolName"], "title": native["toolName"], "input": map[string]any{"questions": normalized}, "metadata": map[string]any{"nativeUserInputId": id}}
}

func museApprovalChoice(approval, response map[string]any) (string, any, error) {
	choices, _ := approval["availableChoices"].([]any)
	requested := museString(response["selectedActionId"])
	behavior := museString(response["behavior"])
	var selected map[string]any
	for _, raw := range choices {
		choice, _ := raw.(map[string]any)
		if choice == nil {
			continue
		}
		if requested != "" && museString(choice["choiceId"]) == requested {
			selected = choice
			break
		}
	}
	if requested != "" && selected == nil {
		return "", nil, errors.New("choose one of Muse's available approval actions")
	}
	if selected == nil {
		for _, raw := range choices {
			choice, _ := raw.(map[string]any)
			if choice == nil {
				continue
			}
			decision := museString(choice["decision"])
			if (behavior == "allow" && decision != "approved") || (behavior == "deny" && decision != "denied") {
				continue
			}
			if selected == nil || museScopeRank(choice["scope"]) > museScopeRank(selected["scope"]) {
				selected = choice
			}
		}
	}
	if selected == nil || (behavior != "allow" && behavior != "deny" && requested == "") {
		return "", nil, errors.New("choose one of Muse's available approval actions")
	}
	return museString(selected["choiceId"]), approval["currentRequirementId"], nil
}

func museScopeRank(value any) int {
	switch museString(value) {
	case "always", "all", "session":
		return 2
	case "once":
		return 1
	}
	return 0
}
func museString(value any) string { text, _ := value.(string); return text }

func museQuestionAnswers(question map[string]any, response map[string]any) ([]map[string]any, error) {
	updated, _ := response["updatedInput"].(map[string]any)
	supplied, _ := updated["answers"].(map[string]any)
	rawQuestions, _ := question["questions"].([]any)
	answers := make([]map[string]any, 0, len(rawQuestions))
	for _, raw := range rawQuestions {
		q, _ := raw.(map[string]any)
		if q == nil {
			continue
		}
		header, _ := q["header"].(string)
		qid, _ := q["id"].(string)
		value, exists := supplied[qid]
		if !exists {
			value, exists = supplied[header]
		}
		if !exists || value == nil || value == "" {
			if q["optional"] == true {
				continue
			}
			return nil, errors.New("answer required Muse question: " + header)
		}
		selection, _ := q["selection"].(map[string]any)
		mode := museString(selection["mode"])
		options, _ := q["options"].([]any)
		labels := make(map[string]bool, len(options))
		for _, optRaw := range options {
			opt, _ := optRaw.(map[string]any)
			if opt != nil {
				labels[museString(opt["label"])] = true
			}
		}
		if mode == "multiple" {
			selected, ok := museStringSlice(value)
			if text, isText := value.(string); isText {
				selected = strings.Split(text, ",")
				for i := range selected {
					selected[i] = strings.TrimSpace(selected[i])
				}
				ok = true
			}
			if !ok {
				return nil, errors.New("Muse multiple-choice answer must be a list")
			}
			for _, label := range selected {
				if !labels[label] {
					return nil, errors.New("answer is not an offered choice for Muse question: " + header)
				}
			}
			answers = append(answers, map[string]any{"questionId": qid, "selectedLabels": selected})
			continue
		}
		answer, ok := value.(string)
		if !ok {
			return nil, errors.New("Muse question answer must be text")
		}
		if labels[answer] {
			answers = append(answers, map[string]any{"questionId": qid, "selectedLabel": answer})
		} else if selection["allowFreeText"] == true {
			answers = append(answers, map[string]any{"questionId": qid, "freeText": answer})
		} else {
			return nil, errors.New("answer is not an offered choice for Muse question: " + header)
		}
	}
	return answers, nil
}
func museStringSlice(value any) ([]string, bool) {
	switch items := value.(type) {
	case []string:
		return items, true
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	}
	return nil, false
}

func (s *MuseSession) ListSubagents(parentAgentID string) []sdk.SubagentDescriptor {
	// Timeline subscribers read this snapshot on the MSP reader. A request here blocks
	// that reader from delivering its own response. Startup and native items populate it.
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.SubagentDescriptor, 0, len(s.childSessions))
	for _, child := range s.childSessions {
		if child.ParentAgentID == "" {
			child.ParentAgentID = parentAgentID
		}
		out = append(out, child)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}
func (s *MuseSession) GetSubagent(parentAgentID, id string) (sdk.SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	child, ok := s.childSessions[id]
	if ok && child.ParentAgentID == "" {
		child.ParentAgentID = parentAgentID
	}
	return child, ok
}

func (s *MuseSession) refreshMuseChildren() {
	if s.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := s.conn.Request(ctx, "session/list", map[string]any{"parentSessionId": s.id, "limit": 100})
	if err != nil {
		return
	}
	var response struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return
	}
	for _, row := range response.Sessions {
		if museString(row["parentSessionId"]) != s.id && museString(row["parentId"]) != s.id {
			continue
		}
		row["sessionId"] = museString(row["sessionId"])
		row["kind"] = "subagent"
		if row["status"] == nil {
			row["status"] = "running"
		}
		s.upsertMuseChild(row)
	}
}

func (s *MuseSession) upsertMuseChild(item map[string]any) {
	id := museString(item["sessionId"])
	if id == "" {
		id = museString(item["childSessionId"])
	}
	if id == "" {
		id = museString(item["subagentId"])
	}
	if id == "" {
		return
	}
	now := museString(item["timestamp"])
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339Nano)
	}
	status := "running"
	switch strings.ToLower(museString(item["status"])) {
	case "completed", "complete":
		status = "completed"
	case "failed", "error":
		status = "failed"
	case "cancelled", "canceled":
		status = "canceled"
	}
	title := museString(item["title"])
	if title == "" {
		title = museString(item["tool"])
	}
	description := museString(item["description"])
	tool := museString(item["callId"])
	if tool == "" {
		tool = museString(item["itemId"])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.childSessions == nil {
		s.childSessions = map[string]sdk.SubagentDescriptor{}
	}
	prior := s.childSessions[id]
	if prior.CreatedAt == "" {
		prior.CreatedAt = now
	}
	prior.ID = id
	prior.Provider = "muse"
	prior.Status = status
	prior.UpdatedAt = now
	prior.SessionID = id
	if title != "" {
		prior.Title = &title
	}
	if description != "" {
		prior.Description = &description
	}
	if tool != "" {
		prior.ToolCallID = &tool
	}
	s.childSessions[id] = prior
}

func (s *MuseSession) SubagentTimeline(parentAgentID, id string) ([]sdk.TimelineEntry, error) {
	s.mu.Lock()
	child, ok := s.childSessions[id]
	entries := append([]sdk.TimelineEntry(nil), s.childTimelines[id]...)
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("subagent not found: %s", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := s.conn.Request(ctx, "session/read", map[string]any{"sessionId": child.SessionID, "cursor": "", "limit": 1000})
	if err != nil {
		if len(entries) > 0 {
			return entries, nil
		}
		return nil, err
	}
	var response struct {
		Items   []map[string]any `json:"items"`
		History struct {
			Items []map[string]any `json:"items"`
		} `json:"history"`
		Session struct {
			Status string `json:"status"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return entries, err
	}
	items := response.Items
	if len(items) == 0 {
		items = response.History.Items
	}
	childSession := &MuseSession{id: id, timeline: entries, subs: map[int]func(map[string]any){}, nativeItems: map[string]map[string]any{}, nativeRevisions: map[string]float64{}, nativeTimelineSeq: map[string]int{}}
	for i, entry := range entries {
		nativeID := entry.Item.MessageID
		if nativeID == "" {
			nativeID = entry.Item.CallID
		}
		if nativeID != "" {
			childSession.nativeTimelineSeq[nativeID] = i + 1
		}
	}
	for _, item := range items {
		childSession.applyMuseItem(item)
	}
	loaded := childSession.Timeline()
	if len(loaded) > 0 {
		entries = loaded
	}
	s.mu.Lock()
	s.childTimelines[id] = append([]sdk.TimelineEntry(nil), entries...)
	if response.Session.Status != "" {
		descriptor := s.childSessions[id]
		descriptor.Status = museChildStatus(response.Session.Status)
		descriptor.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		s.childSessions[id] = descriptor
	}
	s.mu.Unlock()
	return entries, nil
}
func museChildStatus(status string) string {
	switch strings.ToLower(status) {
	case "running", "active":
		return "running"
	case "failed", "error":
		return "failed"
	case "cancelled", "canceled":
		return "canceled"
	default:
		return "completed"
	}
}
func (s *MuseSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	e := sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, TurnID: s.activeTurnID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Item: item}
	s.timeline = append(s.timeline, e)
	return e
}
func (s *MuseSession) Close() error {
	s.notificationMu.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.notificationMu.Unlock()
		return nil
	}
	s.closed = true
	s.stopMuseRecovery()
	done := s.recoveryDone
	if s.status == "running" {
		s.status = "closed"
		s.turnErr = errors.New("Muse session closed")
		if s.finish != nil {
			close(s.finish)
		}
	} else {
		s.status = "closed"
	}
	s.mu.Unlock()
	s.notificationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, _ = museCommand(ctx, s.conn, "session/close", map[string]any{"sessionId": s.id})
	err := s.conn.Close()
	if done != nil {
		<-done
	}
	return err
}
