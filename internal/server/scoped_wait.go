package server

import (
	"context"
	"sync"
	"time"
)

// Empty selects the current (or most recently started) foreground turn once.
type turnSelector struct {
	MessageID string `json:"messageId"`
	TurnID    string `json:"turnId"`
}

type turnOutcome struct {
	id        string
	state     string
	problem   string
	messageID string
}

// Timeline rows identify the prompt and answer but do not preserve lifecycle
// events. Keep only recent outcomes for this runtime. Once the runtime or an
// outcome is gone, a caller must get unknown, even if the agent is idle.
type recentTurns struct {
	mu      sync.Mutex
	turns   []turnOutcome
	changed chan struct{}
}

// A provider may start a turn before it echoes the user row. Bind the
// accepted prompt while the daemon still owns the turn transition.
func (r *recentTurns) bind(previousID, messageID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.turns); n > 0 && r.turns[n-1].id != previousID {
		r.turns[n-1].messageID = messageID
		return
	}
	// Locally handled commands can succeed without starting a turn. An
	// unqualified wait must not return the preceding answer in that case.
	r.append(turnOutcome{state: "unknown"})
}

func (r *recentTurns) byMessage(messageID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.turns) - 1; i >= 0; i-- {
		if r.turns[i].messageID == messageID {
			return r.turns[i].id
		}
	}
	return ""
}

func (r *recentTurns) notify() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notifyLocked()
}

func (r *recentTurns) notifyLocked() {
	if r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
}

func (s *Server) currentTurn(agentID string) turnOutcome {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp == nil {
		return turnOutcome{state: "unknown"}
	}
	t, _ := mp.turns.lookup("")
	return mp.withRequests(t)
}

func (mp *managedPi) withRequests(t turnOutcome) turnOutcome {
	if t.state != "running" {
		return t
	}
	if latest, _ := mp.turns.lookup(""); latest.id != t.id {
		return turnOutcome{id: t.id, state: "unknown"}
	}
	for _, p := range mp.session.PendingPermissions() {
		if p["kind"] != "question" {
			t.state = "waiting_approval"
			break
		}
		t.state = "waiting_input"
	}
	return t
}

func (r *recentTurns) append(t turnOutcome) {
	if len(r.turns) == 128 {
		r.turns = r.turns[1:]
	}
	r.turns = append(r.turns, t)
}

func (r *recentTurns) record(id, state, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notifyLocked()
	if state == "running" {
		r.append(turnOutcome{id: id, state: state})
		return
	}
	for i := len(r.turns) - 1; i >= 0; i-- {
		if r.turns[i].id == id {
			r.turns[i].state = state
			r.turns[i].problem = problem
			return
		}
	}
}

func (r *recentTurns) lookup(id string) (turnOutcome, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.turns) - 1; i >= 0; i-- {
		t := r.turns[i]
		if id == "" || id == t.id {
			if t.id == "" {
				break
			}
			if r.changed == nil {
				r.changed = make(chan struct{})
			}
			return t, r.changed
		}
	}
	return turnOutcome{id: id, state: "unknown"}, nil
}

func (mp *managedPi) waitTurn(ctx context.Context, target turnSelector) turnOutcome {
	id := target.TurnID
	if target.MessageID != "" {
		for _, entry := range mp.session.Timeline() {
			if entry.Item.Type == "user_message" && entry.Item.OptimisticMessageID == target.MessageID && entry.TurnID != "" {
				if id != "" && id != entry.TurnID {
					return turnOutcome{state: "unknown"}
				}
				id = entry.TurnID
			}
		}
		if id == "" {
			id = mp.turns.byMessage(target.MessageID)
		}
		if id == "" {
			return turnOutcome{state: "unknown"}
		}
	}
	for {
		t, changed := mp.turns.lookup(id)
		t = mp.withRequests(t)
		if t.state != "running" {
			return t
		}
		id = t.id
		select {
		case <-changed:
		case <-ctx.Done():
			return turnOutcome{id: id, state: "timeout"}
		}
	}
}

func (s *Server) handleScopedWait(ctx context.Context, sink frameSink, requestID, agentID string, target turnSelector, timeoutMs int) {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	outcome := turnOutcome{id: target.TurnID, state: "unknown"}
	if mp != nil {
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
		outcome = mp.waitTurn(waitCtx, target)
	}
	var lastMessage, problem any
	status := "error"
	switch outcome.state {
	case "completed":
		status = "idle"
		for _, entry := range mp.session.Timeline() {
			if entry.TurnID == outcome.id && entry.Item.Type == "assistant_message" && entry.Item.Text != "" {
				lastMessage = entry.Item.Text
			}
		}
	case "timeout":
		status = "timeout"
	case "waiting_input", "waiting_approval":
		status = "permission"
	}
	if outcome.problem != "" {
		problem = outcome.problem
	}
	_ = sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
		"requestId":   requestID,
		"status":      status,
		"final":       s.getAgentPayload(agentID),
		"lastMessage": lastMessage,
		"error":       problem,
		"turnId":      outcome.id,
		"state":       outcome.state,
	})
}
