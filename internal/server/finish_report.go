package server

import (
	"maps"
	"strings"
)

// Track only daemon-authenticated origins. Prompt text and client-chosen
// optimistic message IDs are not proof that a turn came from another Agent.
type finishOrigins struct {
	trail  []string
	direct map[string]int
}

// A synchronous provider may publish its entire turn before Prompt returns.
func (r *recentTurns) beginNotification(trail []string) func() {
	r.mu.Lock()
	r.notification = trail
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.notification = nil
		r.mu.Unlock()
	}
}

// Bind a direct send to the caller's current turn before provider I/O. A
// receipt replay returns before this hook, and a refused prompt never marks it.
func (s *Server) directReport(caller, recipient string) func() {
	if caller == "" || caller == recipient {
		return nil
	}
	snap, ok := s.snapshotAgentRuntime(caller)
	if !ok {
		return nil
	}
	mp := snap.runtime
	turn, _ := mp.turns.lookup("")
	if turn.state != turnRunning {
		return nil
	}
	boundary := len(mp.runtimeTimeline())
	return func() {
		r := &mp.turns
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.turns) == 0 {
			return
		}
		current := &r.turns[len(r.turns)-1]
		if current.id != turn.id || current.state != turnRunning {
			return
		}
		current.origins.direct = maps.Clone(current.origins.direct)
		if current.origins.direct == nil {
			current.origins.direct = make(map[string]int)
		}
		current.origins.direct[recipient] = boundary
	}
}

func (mp *managedAgent) finishOrigins(id string) finishOrigins {
	turn, _ := mp.turns.lookup(id)
	result := turn.origins
	if len(turn.origins.direct) == 0 {
		return result
	}
	rows := mp.runtimeTimeline()
	// Tool completion frames for the send itself are part of the report.
	// A subsequent tool means the caller has a new outcome to share.
	lastWork := -1
	for i, row := range rows {
		if row.TurnID != "" && row.TurnID != turn.id || row.Item.Type != "tool_call" {
			continue
		}
		name := strings.ToLower(row.Item.Name)
		if name != "send_agent_prompt" && !strings.HasSuffix(name, "__send_agent_prompt") && !strings.HasSuffix(name, ".send_agent_prompt") {
			lastWork = i
		}
	}
	result.direct = maps.Clone(result.direct)
	maps.DeleteFunc(result.direct, func(_ string, boundary int) bool { return lastWork >= boundary })
	return result
}
