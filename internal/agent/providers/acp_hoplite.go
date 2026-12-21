package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// Hoplite provisions remotely. A global catalog must not open a throwaway workspace;
// discovery is allowed only when the caller supplies the user's selected workspace.
func (s *ACPSession) handleHopliteRunPhase(method string, params map[string]any) bool {
	if s.provider != "hoplite" || method != "_hoplite/run_phase" {
		return false
	}
	runID, ok := params["runId"].(string)
	if !ok || runID == "" {
		return true
	}
	phase, phaseOK := params["phase"].(string)
	label, labelOK := params["label"].(string)
	_, hasPhase := params["phase"]
	_, hasLabel := params["label"]
	if !hasPhase || !hasLabel || (!phaseOK && params["phase"] != nil) || (!labelOK && params["label"] != nil) {
		return true
	}
	status := "running"
	if params["phase"] == nil {
		status, label = "completed", "Workspace ready"
	} else if !labelOK {
		label = phase
	}
	id := "hoplite-run-phase:" + runID
	s.mu.Lock()
	if sessionID, ok := params["sessionId"].(string); ok && s.sessionID != "" && sessionID != s.sessionID {
		s.mu.Unlock()
		return true
	}
	item := sdk.TimelineItem{Type: "tool_call", CallID: id, Name: "Hoplite workspace", Status: status, Detail: map[string]any{"type": "plain_text", "label": label, "icon": "wrench"}}
	idx, exists := s.toolIndexByID[id]
	if !exists {
		idx = s.appendItemLocked(item)
		s.toolIndexByID[id] = idx
	} else {
		s.timeline[idx].Item = item
	}
	// Provisioning phases are sparse status transitions. Flush each one through the
	// ordinary frame path so each visible change receives an authoritative sequence.
	s.frames.AddToolCall(idx, item, s.activeTurnID, s.sentItemLocked(idx))
	events := s.flushFramesLocked()
	subscribers := s.copySubscribersLocked()
	s.mu.Unlock()
	s.deliverEvents(subscribers, events)
	return true
}
