package providers

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/msp"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type MuseSession struct {
	mu                 sync.Mutex
	conn               *msp.Connection
	id                 string
	model              string
	activeTurnID       string
	thinking           string
	status             string
	lastError          string
	seq                int
	timeline           []sdk.TimelineEntry
	subs               map[int]func(map[string]any)
	nextSub            int
	finish             chan struct{}
	closed             bool
	pendingQuestions   map[string]map[string]any
	pendingPermissions map[string]map[string]any
	commands           []sdk.SlashCommand
	usage              *sdk.AgentUsage
}

func StartMuseSession(cfg LaunchConfig, command string, args []string) (*MuseSession, error) {
	conn, err := msp.Start(command, append(append([]string{}, args...), "serve"), cfg.Cwd, cfg.Env)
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
	config := map[string]any{"mcpServers": museMCPServers(cfg.MCPServers)}
	params := map[string]any{"workspaceRoot": cfg.Cwd, "modelId": cfg.Model, "approvalMode": museApprovalMode(cfg.ModeID), "config": config}
	if cfg.SessionHandle != "" {
		method = "session/resume"
		params = map[string]any{"sessionId": cfg.SessionHandle, "config": config}
	}
	result, err := conn.Request(ctx, method, params)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var response struct {
		Session struct {
			SessionID  string `json:"sessionId"`
			ModelID    string `json:"modelId"`
			ProviderID string `json:"providerId"`
		} `json:"session"`
		History struct {
			Mode  string `json:"mode"`
			Items []struct {
				Role        string `json:"role"`
				Text        string `json:"text"`
				Message     string `json:"message"`
				DisplayText string `json:"displayText"`
			} `json:"items"`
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
	model := response.Session.ModelID
	if model == "" {
		model = cfg.Model
	}
	if cfg.SessionHandle != "" {
		if cfg.Model != "" {
			_, err = conn.Request(ctx, "session/setModel", map[string]any{"sessionId": id, "model": map[string]any{"providerId": response.Session.ProviderID, "modelId": cfg.Model}})
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
			model = cfg.Model
		}
		if cfg.ModeID != "" {
			_, err = conn.Request(ctx, "session/setApprovalMode", map[string]any{"sessionId": id, "mode": museApprovalMode(cfg.ModeID)})
			if err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
	}
	s := &MuseSession{conn: conn, id: id, model: model, thinking: cfg.ThinkingOptionID, status: "idle", finish: closedSignal(), subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}, pendingQuestions: map[string]map[string]any{}}
	for _, item := range response.History.Items {
		text := item.Text
		if text == "" {
			text = item.Message
		}
		if text == "" {
			text = item.DisplayText
		}
		if text == "" {
			continue
		}
		typ := "assistant_message"
		if item.Role == "user" {
			typ = "user_message"
		}
		s.seq++
		s.timeline = append(s.timeline, sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Item: sdk.TimelineItem{Type: typ, Text: text}})
	}
	conn.OnNotification(s.handleNotification)
	return s, nil
}
func (s *MuseSession) handleNotification(method string, raw any) {
	params, _ := raw.(map[string]any)
	if sid, _ := params["sessionId"].(string); sid != "" && sid != s.id {
		return
	}
	if method == "turn/started" {
		turnID, _ := params["turnId"].(string)
		s.mu.Lock()
		if s.status == "running" && turnID != "" {
			s.activeTurnID = turnID
		}
		s.mu.Unlock()
		return
	}
	if method == "userInput/requested" {
		id, _ := params["userInputId"].(string)
		if id != "" {
			s.mu.Lock()
			s.pendingQuestions[id] = params
			callbacks := s.subsValues()
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "permission_requested", "requestId": id, "request": map[string]any{"id": id, "kind": "question", "name": params["toolName"], "input": map[string]any{"questions": params["questions"]}}})
			}
		}
		return
	}
	if method == "userInput/settled" {
		id, _ := params["userInputId"].(string)
		s.mu.Lock()
		delete(s.pendingQuestions, id)
		callbacks := s.subsValues()
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(map[string]any{"type": "permission_resolved", "requestId": id})
		}
		return
	}
	if method == "approval/requested" || method == "approval/updated" {
		id, _ := params["approvalId"].(string)
		if id != "" {
			s.mu.Lock()
			s.pendingPermissions[id] = params
			callbacks := s.subsValues()
			s.mu.Unlock()
			for _, fn := range callbacks {
				fn(map[string]any{"type": "permission_requested", "requestId": id, "request": params})
			}
		}
		return
	}
	if method == "approval/resolved" {
		id, _ := params["approvalId"].(string)
		s.mu.Lock()
		delete(s.pendingPermissions, id)
		callbacks := s.subsValues()
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(map[string]any{"type": "permission_resolved", "requestId": id})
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
	if method == "turn/completed" {
		turnID, _ := params["turnId"].(string)
		s.mu.Lock()
		if turnID == "" || turnID != s.activeTurnID {
			s.mu.Unlock()
			return
		}
		s.activeTurnID = ""
		s.status = "idle"
		if s.finish != nil {
			close(s.finish)
		}
		callbacks := s.subsValues()
		s.mu.Unlock()
		for _, fn := range callbacks {
			fn(map[string]any{"type": "agent_end", "turnId": turnID})
		}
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
		delta, _ := params["delta"].(string)
		field, _ := params["field"].(string)
		if field == "" {
			field = "text"
		}
		s.mu.Lock()
		for i := range s.timeline {
			entry := &s.timeline[i]
			if entry.Item.MessageID == itemID && (entry.Item.Type == "assistant_message" || entry.Item.Type == "reasoning") {
				entry.Item.Text += delta
				callbacks := s.subsValues()
				copyEntry := *entry
				turnID := s.activeTurnID
				s.mu.Unlock()
				for _, fn := range callbacks {
					fn(map[string]any{"type": "byspace_stream_timeline", "seq": copyEntry.Seq, "turnId": turnID, "item": copyEntry.Item, "replace": true})
				}
				return
			}
		}
		s.mu.Unlock()
	}
}
func (s *MuseSession) applyMuseItem(item map[string]any) {
	id, _ := item["itemId"].(string)
	kind, _ := item["kind"].(string)
	text, _ := item["text"].(string)
	display, _ := item["displayText"].(string)
	if display != "" {
		text = display
	}
	status, _ := item["status"].(string)
	var normalized sdk.TimelineItem
	switch kind {
	case "userMessage":
		normalized = sdk.TimelineItem{Type: "user_message", Text: text, MessageID: id}
	case "agentMessage":
		normalized = sdk.TimelineItem{Type: "assistant_message", Text: text, MessageID: id}
	case "reasoning":
		summary, _ := item["summary"].([]any)
		parts := make([]string, 0, len(summary))
		for _, v := range summary {
			if value, ok := v.(string); ok {
				parts = append(parts, value)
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
		mappedStatus := "running"
		if status == "completed" || item["controlStatus"] == "resultReady" {
			mappedStatus = "completed"
		} else if status == "cancelled" {
			mappedStatus = "canceled"
		} else if status != "inProgress" && status != "" {
			mappedStatus = "failed"
		}
		normalized = sdk.TimelineItem{Type: "tool_call", CallID: callID, Name: tool, Status: mappedStatus, Error: nil, Detail: sdk.BuildToolCallDetail(tool, item["args"], item["visibleOutput"])}
	default:
		return
	}
	s.mu.Lock()
	for i := range s.timeline {
		if s.timeline[i].Item.MessageID == id || s.timeline[i].Item.CallID == id {
			s.timeline[i].Item = normalized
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
	s.seq++
	entry := sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Item: normalized}
	s.timeline = append(s.timeline, entry)
	callbacks := s.subsValues()
	turnID := s.activeTurnID
	s.mu.Unlock()
	for _, fn := range callbacks {
		fn(map[string]any{"type": "byspace_stream_timeline", "seq": entry.Seq, "turnId": turnID, "item": entry.Item})
	}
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

func museCommandID() string { return strconv.FormatInt(time.Now().UnixNano(), 10) }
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
func (s *MuseSession) TurnToken() string { return s.id }
func (s *MuseSession) LastError() string { s.mu.Lock(); defer s.mu.Unlock(); return s.lastError }
func (s *MuseSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.id, ""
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
func (s *MuseSession) SetNextOptimisticMessageID(string) {}
func (s *MuseSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	return s.sendTurn(ctx, message, images, "queue")
}
func (s *MuseSession) sendTurn(ctx context.Context, message string, images []sdk.ImageContent, delivery string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("Muse session is closed")
	}
	s.status = "running"
	s.finish = make(chan struct{})
	s.seq++
	s.timeline = append(s.timeline, sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Item: sdk.TimelineItem{Type: "user_message", Text: message}})
	s.mu.Unlock()
	s.mu.Lock()
	commands := append([]sdk.SlashCommand(nil), s.commands...)
	s.mu.Unlock()
	turnInput, displayText := museTurnInput(message, commands)
	input := []map[string]any{turnInput}
	for _, image := range images {
		input = append(input, map[string]any{"type": "image", "base64Data": image.Data, "mediaType": image.MimeType})
	}
	result, err := s.conn.Request(ctx, "turn/start", map[string]any{"commandId": museCommandID(), "sessionId": s.id, "input": input, "displayText": displayText, "ifBusy": delivery, "reasoningEffort": s.thinking})
	var response struct {
		TurnID      string `json:"turnId"`
		Disposition string `json:"disposition"`
	}
	if err == nil {
		if decodeErr := json.Unmarshal(result, &response); decodeErr == nil && response.TurnID != "" {
			s.mu.Lock()
			s.activeTurnID = response.TurnID
			s.mu.Unlock()
		}
	}
	if err != nil {
		s.mu.Lock()
		s.status = "idle"
		s.lastError = err.Error()
		close(s.finish)
		s.mu.Unlock()
	}
	return err
}
func (s *MuseSession) Steer(ctx context.Context, message string, images []sdk.ImageContent) error {
	return s.sendTurn(ctx, message, images, "steer")
}
func (s *MuseSession) Abort(ctx context.Context) error {
	_, err := s.conn.Request(ctx, "session/interrupt", map[string]any{"sessionId": s.id})
	s.mu.Lock()
	s.status = "idle"
	if s.finish != nil {
		close(s.finish)
	}
	s.mu.Unlock()
	return err
}
func (s *MuseSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	ch := s.finish
	s.mu.Unlock()
	select {
	case <-ch:
		return errors.New(s.lastError)
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *MuseSession) GetState(context.Context) (*sdk.SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &sdk.SessionState{SessionID: s.id, Model: &sdk.Model{Provider: "muse", ID: s.model}, ThinkingLevel: s.thinking, IsStreaming: s.status == "running"}, nil
}
func (s *MuseSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	_, err := s.conn.Request(ctx, "session/setModel", map[string]any{"sessionId": s.id, "model": map[string]any{"providerId": provider, "modelId": modelID}})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.model = modelID
	s.mu.Unlock()
	return &sdk.Model{Provider: provider, ID: modelID}, nil
}
func (s *MuseSession) SetThinkingLevel(_ context.Context, level string) error {
	s.mu.Lock()
	s.thinking = level
	s.mu.Unlock()
	return nil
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
func (s *MuseSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions)+len(s.pendingQuestions))
	for _, p := range s.pendingPermissions {
		out = append(out, p)
	}
	for _, p := range s.pendingQuestions {
		out = append(out, p)
	}
	return out
}
func (s *MuseSession) RespondToPermission(id string, resp map[string]any) error {
	s.mu.Lock()
	if question, ok := s.pendingQuestions[id]; ok {
		delete(s.pendingQuestions, id)
		s.mu.Unlock()
		if resp["behavior"] == "deny" {
			_, err := s.conn.Request(context.Background(), "userInput/cancel", map[string]any{"sessionId": s.id, "userInputId": id, "reason": resp["message"]})
			return err
		}
		updated, _ := resp["updatedInput"].(map[string]any)
		supplied, _ := updated["answers"].(map[string]any)
		rawQuestions, _ := question["questions"].([]any)
		answers := make([]map[string]any, 0, len(rawQuestions))
		for _, raw := range rawQuestions {
			q, _ := raw.(map[string]any)
			header, _ := q["header"].(string)
			qid, _ := q["id"].(string)
			answer, _ := supplied[header].(string)
			selection, _ := q["selection"].(map[string]any)
			if selection["mode"] == "multiple" {
				labels := strings.Split(answer, ",")
				trimmed := make([]string, 0, len(labels))
				for _, label := range labels {
					if v := strings.TrimSpace(label); v != "" {
						trimmed = append(trimmed, v)
					}
				}
				answers = append(answers, map[string]any{"questionId": qid, "selectedLabels": trimmed})
			} else {
				options, _ := q["options"].([]any)
				found := false
				for _, o := range options {
					opt, _ := o.(map[string]any)
					if opt["label"] == answer {
						found = true
					}
				}
				if found {
					answers = append(answers, map[string]any{"questionId": qid, "selectedLabel": answer})
				} else {
					answers = append(answers, map[string]any{"questionId": qid, "freeText": answer})
				}
			}
		}
		_, err := s.conn.Request(context.Background(), "userInput/answer", map[string]any{"sessionId": s.id, "userInputId": id, "answers": answers})
		return err
	}
	approval, ok := s.pendingPermissions[id]
	if !ok {
		s.mu.Unlock()
		return errors.New("unknown Muse permission")
	}
	delete(s.pendingPermissions, id)
	s.mu.Unlock()
	choiceID, _ := resp["selectedActionId"].(string)
	if choiceID == "" {
		behavior, _ := resp["behavior"].(string)
		choices, _ := approval["availableChoices"].([]any)
		for _, raw := range choices {
			choice, _ := raw.(map[string]any)
			decision, _ := choice["decision"].(string)
			scope, _ := choice["scope"].(string)
			if scope == "once" && ((behavior == "allow" && decision == "approved") || (behavior == "deny" && decision == "denied")) {
				choiceID, _ = choice["choiceId"].(string)
				break
			}
		}
	}
	if choiceID == "" {
		return errors.New("choose one of Muse's available approval actions")
	}
	_, err := s.conn.Request(context.Background(), "approval/decide", map[string]any{"sessionId": s.id, "approvalId": id, "choiceId": choiceID, "requirementId": approval["currentRequirementId"]})
	return err
}
func (s *MuseSession) ListSubagents(string) []sdk.SubagentDescriptor { return nil }
func (s *MuseSession) GetSubagent(string, string) (sdk.SubagentDescriptor, bool) {
	return sdk.SubagentDescriptor{}, false
}
func (s *MuseSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	e := sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, Item: item}
	s.timeline = append(s.timeline, e)
	return e
}
func (s *MuseSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.status = "idle"
	s.mu.Unlock()
	_, _ = s.conn.Request(context.Background(), "session/close", map[string]any{"sessionId": s.id})
	return s.conn.Close()
}
