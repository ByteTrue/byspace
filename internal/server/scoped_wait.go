package server

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Empty selects the current (or most recently started) foreground turn once.
type turnSelector struct {
	MessageID string `json:"messageId"`
	TurnID    string `json:"turnId"`
}

type turnState string

const (
	turnRunning         turnState = "running"
	turnCompleted       turnState = "completed"
	turnFailed          turnState = "failed"
	turnCanceled        turnState = "canceled"
	turnWaitingInput    turnState = "waiting_input"
	turnWaitingApproval turnState = "waiting_approval"
	turnTimeout         turnState = "timeout"
	turnUnknown         turnState = "unknown"
)

type turnOutcome struct {
	id        string
	state     turnState
	problem   string
	messageID string
	origins   finishOrigins
}

// Timeline rows identify the prompt and answer but do not preserve lifecycle
// events. Keep only recent outcomes for this runtime. Once the runtime or an
// outcome is gone, a caller must get unknown, even if the agent is idle.
type recentTurns struct {
	mu           sync.Mutex
	turns        []turnOutcome
	changed      chan struct{}
	historyRows  int
	notification []string
}

// Restored rows keep their native turn IDs for history and can share those
// IDs with a new turn. Only rows appended in this runtime can identify it.
func (mp *managedAgent) runtimeTimeline() []sdk.TimelineEntry {
	mp.turns.mu.Lock()
	defer mp.turns.mu.Unlock()
	rows := mp.session.Timeline()
	return rows[min(mp.turns.historyRows, len(rows)):]
}

func (mp *managedAgent) seedHistory(rows []sdk.TimelineEntry) {
	mp.turns.mu.Lock()
	defer mp.turns.mu.Unlock()
	mp.session.SeedTimeline(rows)
	mp.turns.historyRows = len(rows)
}

// A rewind may cut into restored history or keep part of the live timeline.
func (mp *managedAgent) retainTimeline(rows []sdk.TimelineEntry) {
	mp.turns.mu.Lock()
	defer mp.turns.mu.Unlock()
	mp.session.SeedTimeline(rows)
	mp.turns.historyRows = min(mp.turns.historyRows, len(rows))
}

// A provider may start a turn before it echoes the user row. Bind the
// accepted prompt while the daemon still owns the turn transition.
func (mp *managedAgent) bindPrompt(previousID, messageID string) {
	activeID, _ := mp.session.ActiveTurn()
	r := &mp.turns
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.turns); n > 0 && r.turns[n-1].id != previousID {
		r.turns[n-1].messageID = messageID
		return
	}
	// The provider can accept a prompt before delivering its start event.
	if activeID != "" && activeID != previousID {
		r.append(turnOutcome{id: activeID, state: turnRunning, messageID: messageID})
		return
	}
	// Locally handled commands can succeed without starting a turn. An
	// unqualified wait must not return the preceding answer in that case.
	r.append(turnOutcome{state: turnUnknown})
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

// Provider turn IDs can repeat after a restart. Only qualify the IDs used by
// inspect and scoped waits; events and history use the provider's native ID.
func (mp *managedAgent) scopedTurnID(id string) string {
	if id == "" {
		return ""
	}
	return mp.runtimeID + ":" + id
}

func (s *Server) currentTurn(agentID string) turnOutcome {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp == nil {
		return turnOutcome{state: turnUnknown}
	}
	t, _ := mp.turns.lookup("")
	t.id = mp.scopedTurnID(t.id)
	return mp.withRequests(t)
}

func (mp *managedAgent) withRequests(t turnOutcome) turnOutcome {
	if t.state != turnRunning {
		return t
	}
	for _, p := range mp.session.PendingPermissions() {
		if !isClarification(p) {
			t.state = turnWaitingApproval
			break
		}
		t.state = turnWaitingInput
	}
	return t
}

func (r *recentTurns) append(t turnOutcome) {
	r.notifyLocked()
	if len(r.turns) == 128 {
		r.turns = r.turns[1:]
	}
	if t.state == turnRunning {
		t.origins.trail = r.notification
	}
	r.turns = append(r.turns, t)
}

func (r *recentTurns) record(id string, state turnState, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state == turnRunning {
		if n := len(r.turns); n == 0 || r.turns[n-1].id != id {
			r.append(turnOutcome{id: id, state: state})
		}
		return
	}
	for i := len(r.turns) - 1; i >= 0; i-- {
		if r.turns[i].id == id && r.turns[i].state == turnRunning {
			r.notifyLocked()
			r.turns[i].state = state
			r.turns[i].problem = problem
			return
		}
	}
}

// An exit carries no turn ID. Release callers already waiting on this runtime
// without changing the outcome of a turn that ended before the process did.
func (r *recentTurns) endRuntime(state turnState, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.turns); n > 0 && r.turns[n-1].state == turnRunning {
		r.turns[n-1].state = state
		r.turns[n-1].problem = problem
		r.notifyLocked()
	}
}

func (r *recentTurns) lookup(id string) (turnOutcome, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.turns) - 1; i >= 0; i-- {
		t := r.turns[i]
		if id == "" || id == t.id {
			// Only the latest running turn can own pending requests. A completed
			// turn stays addressable even when a new one starts before the waiter wakes.
			if t.id == "" || (t.state == turnRunning && i != len(r.turns)-1) {
				break
			}
			if r.changed == nil {
				r.changed = make(chan struct{})
			}
			return t, r.changed
		}
	}
	return turnOutcome{id: id, state: turnUnknown}, nil
}

func (mp *managedAgent) waitTurn(ctx context.Context, target turnSelector) turnOutcome {
	var id string
	if target.TurnID != "" {
		var ok bool
		id, ok = strings.CutPrefix(target.TurnID, mp.runtimeID+":")
		if !ok || id == "" || target.MessageID != "" {
			return turnOutcome{state: turnUnknown}
		}
	}
	if target.MessageID != "" {
		for _, entry := range mp.runtimeTimeline() {
			if entry.Item.Type == "user_message" && entry.Item.OptimisticMessageID == target.MessageID && entry.TurnID != "" {
				if id != "" && id != entry.TurnID {
					return turnOutcome{state: turnUnknown}
				}
				id = entry.TurnID
			}
		}
		if id == "" {
			id = mp.turns.byMessage(target.MessageID)
		}
		if id == "" {
			return turnOutcome{state: turnUnknown}
		}
	}
	for {
		t, changed := mp.turns.lookup(id)
		t = mp.withRequests(t)
		if t.state != turnRunning {
			return t
		}
		id = t.id
		select {
		case <-changed:
		case <-ctx.Done():
			return turnOutcome{id: id, state: turnTimeout}
		}
	}
}

func (s *Server) handleScopedWait(ctx context.Context, sink frameSink, requestID, agentID string, target turnSelector, timeoutMs int) {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	outcome := turnOutcome{state: turnUnknown}
	turnID := target.TurnID
	if mp != nil {
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
		outcome = mp.waitTurn(waitCtx, target)
		if outcome.id != "" {
			turnID = mp.scopedTurnID(outcome.id)
		}
	}
	var lastMessage, problem any
	status := "error"
	switch outcome.state {
	case turnCompleted:
		status = "idle"
		for _, entry := range mp.runtimeTimeline() {
			if entry.TurnID == outcome.id && entry.Item.Type == "assistant_message" && entry.Item.Text != "" {
				lastMessage = entry.Item.Text
			}
		}
	case turnTimeout:
		status = "timeout"
	case turnWaitingInput, turnWaitingApproval:
		status = "permission"
	}
	if outcome.problem != "" {
		problem = outcome.problem
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.wait_for_finish.response", map[string]any{
		"requestId":   requestID,
		"status":      status,
		"final":       s.getAgentPayload(agentID),
		"lastMessage": lastMessage,
		"error":       problem,
		"turnId":      turnID,
		"state":       outcome.state,
	})
}
