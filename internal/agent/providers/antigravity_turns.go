package providers

import (
	"regexp"
	"strings"
	"time"
)

type antigravityTurnState struct {
	promptID           int64
	wireDone           bool
	crossedEnd         bool
	deferred           bool
	replyOpen          bool
	replySettled       bool
	replyWithOpenTools bool
	timer              *time.Timer
	generation         uint64
	canceledCalls      map[string]bool
}

var antigravityRelayedCall = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}:.+$`)

func (s *ACPSession) suppressAntigravityUpdateLocked(kind string) bool {
	if !isAntigravity(s.provider) || s.activeTurnID == "" || s.interruptTurnID != s.activeTurnID || s.antigravity.wireDone {
		return false
	}
	// The cancel notification does not stop already-buffered output. Only the
	// native prompt response proves that subsequent output belongs to new work.
	switch kind {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		return true
	default:
		return false
	}
}

func (s *ACPSession) skipAntigravityToolLocked(id string) bool {
	return isAntigravity(s.provider) && (antigravityRelayedCall.MatchString(id) || s.antigravity.canceledCalls[id])
}

func (s *ACPSession) rememberAntigravityCanceledRequestsLocked() {
	if s.antigravity.canceledCalls == nil {
		s.antigravity.canceledCalls = map[string]bool{}
	}
	for id, request := range s.pendingPermissions {
		if s.permissionTurns[id] != s.activeTurnID {
			continue
		}
		metadata, _ := request["metadata"].(map[string]any)
		if callID, _ := metadata["toolCallId"].(string); callID != "" {
			s.antigravity.canceledCalls[callID] = true
		}
	}
}

func (s *ACPSession) cancelAntigravityToolsLocked() []int {
	if s.antigravity.canceledCalls == nil {
		s.antigravity.canceledCalls = map[string]bool{}
	}
	var changed []int
	for index := range s.timeline {
		row := &s.timeline[index]
		if row.TurnID != s.activeTurnID || row.Item.Type != "tool_call" {
			continue
		}
		s.antigravity.canceledCalls[row.Item.CallID] = true
		if row.Item.Status == "running" {
			row.Item.Status = "canceled"
			row.Item.Error = nil
			changed = append(changed, index)
		}
	}
	return changed
}

func (s *ACPSession) resetAntigravityTurnLocked() {
	s.stopAntigravityTimerLocked()
	s.antigravity = antigravityTurnState{canceledCalls: s.antigravity.canceledCalls, generation: s.antigravity.generation}
}

func (s *ACPSession) stopAntigravityTimerLocked() {
	if s.antigravity.timer != nil {
		s.antigravity.timer.Stop()
		s.antigravity.timer = nil
	}
	s.antigravity.generation++
}

func (s *ACPSession) antigravityOpenToolsLocked() bool {
	for _, row := range s.timeline {
		item := row.Item
		if row.TurnID != s.activeTurnID || item.Type != "tool_call" || item.Status != "running" {
			continue
		}
		input, _ := item.Metadata["rawInput"].(map[string]any)
		if input["IsDaemon"] == true {
			continue
		}
		cron, _ := input["CronExpression"].(string)
		if item.Metadata["name"] == "schedule" && strings.TrimSpace(cron) != "" {
			continue
		}
		return true
	}
	return false
}

// Mark the wire boundary in the reader, not the waiting goroutine: a completed
// tool and its trailing reply can arrive before session/prompt resumes locally.
func (s *ACPSession) noteAntigravityPromptResponseLocked(id int64, message map[string]any) {
	if !isAntigravity(s.provider) || s.antigravity.promptID != id {
		return
	}
	s.antigravity.wireDone = true
	result, _ := message["result"].(map[string]any)
	s.antigravity.crossedEnd = result["stopReason"] == "end_turn" && s.antigravityOpenToolsLocked()
}

func (s *ACPSession) deferAntigravityPrompt(turnID, stopReason string, err error) bool {
	if !isAntigravity(s.provider) || stopReason != "end_turn" || err != nil {
		return false
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeTurnID != turnID || s.interruptTurnID == turnID || s.closed {
		return false
	}
	if !s.antigravity.crossedEnd && !s.antigravityOpenToolsLocked() {
		return false
	}
	s.antigravity.deferred = true
	s.scheduleAntigravitySettlementLocked()
	return true
}

func (s *ACPSession) noteAntigravityUpdateLocked(kind string) {
	if !isAntigravity(s.provider) || !s.antigravity.wireDone || s.activeTurnID == "" {
		return
	}
	switch kind {
	case "agent_message_chunk":
		s.antigravity.replyOpen = true
		s.antigravity.replySettled = false
		s.antigravity.replyWithOpenTools = false
	case "agent_thought_chunk":
		if !s.antigravity.replyOpen {
			s.antigravity.replySettled = false
		}
	case "usage_update":
		if s.antigravity.replyOpen {
			s.antigravity.replySettled = true
			s.antigravity.replyWithOpenTools = s.antigravityOpenToolsLocked()
		}
	case "tool_call", "tool_call_update":
		if s.antigravityOpenToolsLocked() || s.antigravity.replyWithOpenTools {
			s.antigravity.replyOpen = false
			s.antigravity.replySettled = false
		}
	}
	if s.antigravity.deferred {
		s.scheduleAntigravitySettlementLocked()
	}
}

func (s *ACPSession) scheduleAntigravitySettlementLocked() {
	s.stopAntigravityTimerLocked()
	if s.antigravityOpenToolsLocked() || len(s.pendingPermissions) > 0 {
		return
	}
	// Match the pinned ACP v1 shim: usage after the final reply gives a short
	// settling window; without that signal, allow the provider's delayed reply.
	delay := 120 * time.Second
	if s.antigravity.replySettled {
		delay = 500 * time.Millisecond
	}
	turnID, generation := s.activeTurnID, s.antigravity.generation
	s.antigravity.timer = time.AfterFunc(delay, func() {
		s.emitMu.Lock()
		defer s.emitMu.Unlock()
		s.mu.Lock()
		if s.closed || s.activeTurnID != turnID || !s.antigravity.deferred || s.antigravity.generation != generation || s.antigravityOpenToolsLocked() || len(s.pendingPermissions) > 0 {
			s.mu.Unlock()
			return
		}
		s.finishPromptLocked(turnID, s.antigravityTurnErrorLocked())
	})
}
