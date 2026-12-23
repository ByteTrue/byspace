package providers

import (
	"context"
	"encoding/json"
	"strings"
)

// scheduleOMPActivity counts deferred output before its goroutine can start, so a settled
// native response cannot overtake work already admitted by the adapter.
func (s *OMPManagedSession) scheduleOMPActivity(work func()) {
	done := s.idleActivity.begin()
	go func() { defer done(); work() }()
}

// Track I/O as well as whole session operations: transport completion can precede
// state publication or subscriber delivery, so operation guards must outlive it.
type ompIdleTransport struct {
	ompTransport
	activity *nativeIdleActivity
}

func (t *ompIdleTransport) Request(ctx context.Context, command map[string]any) (map[string]any, error) {
	done := t.activity.begin()
	defer done()
	return t.ompTransport.Request(ctx, command)
}
func (t *ompIdleTransport) Send(command map[string]any) error {
	done := t.activity.begin()
	defer done()
	return t.ompTransport.Send(command)
}

// CanStopRuntime requires OMP's explicit native settlement contract, a durable session, and an
// unchanged local ledger. Older OMP responses intentionally cannot authorize collection.
func (s *OMPManagedSession) CanStopRuntime(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	revision, quiet := s.idleActivity.snapshot()
	if !quiet || !s.ompLocallySettled() {
		return false, nil
	}
	transport := s.transport
	if tracked, ok := transport.(*ompIdleTransport); ok {
		transport = tracked.ompTransport
	}
	for range 2 {
		state, err := transport.Request(ctx, map[string]any{"type": "get_state"})
		if err != nil {
			return false, err
		}
		if !ompNativeSettled(state) || !s.acceptOMPSessionIdentity(state) {
			return false, nil
		}
		observed, quiet := s.idleActivity.snapshot()
		if !quiet || observed != revision {
			return false, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !s.ompLocallySettled() {
		return false, nil
	}
	after, quiet := s.idleActivity.snapshot()
	return quiet && after == revision, nil
}

// acceptOMPSessionIdentity pins fresh sessions once, and never replaces a restored launch
// handle with an unrelated native response. OMP's session id is not its resume file.
func (s *OMPManagedSession) acceptOMPSessionIdentity(state map[string]any) bool {
	id, file := stringValue(state["sessionId"]), stringValue(state["sessionFile"])
	if strings.TrimSpace(id) == "" || strings.TrimSpace(file) == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if (s.sessionID != "" && s.sessionID != id) || (s.sessionFile != "" && s.sessionFile != file) {
		return false
	}
	s.sessionID, s.sessionFile = id, file
	return true
}

// MatchesPersistence binds the daemon's durable record to this runtime's native identity.
func (s *OMPManagedSession) MatchesPersistence(id, handle string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.noSession && s.sessionID != "" && s.sessionFile != "" && id == s.sessionID && handle == s.sessionFile
}

func ompNativeSettled(state map[string]any) bool {
	for key, want := range map[string]bool{"isSettled": true, "hasPendingAsyncWork": false, "isStreaming": false, "isCompacting": false} {
		got, ok := state[key].(bool)
		if !ok || got != want {
			return false
		}
	}
	queued, ok := state["queuedMessageCount"].(float64)
	return ok && queued == 0 && strings.TrimSpace(stringValue(state["sessionId"])) != "" && strings.TrimSpace(stringValue(state["sessionFile"])) != ""
}

func (s *OMPManagedSession) ompLocallySettled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.noSession || s.transport == nil || s.status != "idle" || s.turnStartedEmitted || s.compactionActive ||
		len(s.pendingPermissions) != 0 || len(s.pendingPromptResults) != 0 || (s.backgroundWork.observed && (!s.backgroundWork.valid || len(s.backgroundWork.jobs) != 0)) {
		return false
	}
	select {
	case <-s.transport.Done():
		return false
	default:
	}
	if s.frames != nil && len(s.frames.Pending()) != 0 {
		return false
	}
	for _, entry := range s.timeline {
		if entry.Item.Type == "tool_call" && !nativeWorkTerminal(entry.Item.Status) {
			return false
		}
	}
	for _, child := range s.subagents {
		if !nativeWorkTerminal(child.Status) {
			return false
		}
	}
	if !s.hostTools.idle() {
		return false
	}
	return true
}

// OMPBackgroundJob is a native running-job record. Unknown types are deliberately retained.
type OMPBackgroundJob struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Label   string `json:"label"`
	Intent  string `json:"intent,omitempty"`
	Command string `json:"command,omitempty"`
}

type ompBackgroundControl struct {
	Version    int    `json:"v"`
	Capability string `json:"capability"`
	Generation string `json:"generation"`
	SessionID  string `json:"sessionId"`
}

type ompBackgroundWorkState struct {
	control  *ompBackgroundControl
	text     string
	observed bool
	valid    bool
	jobs     []OMPBackgroundJob
}

// OMPBackgroundWorkSnapshot returns a copy of the latest native roster. observed=false means
// no roster has arrived; valid=false means the observed roster was malformed, not empty.
func (s *OMPManagedSession) OMPBackgroundWorkSnapshot() (jobs []OMPBackgroundJob, observed, valid bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]OMPBackgroundJob(nil), s.backgroundWork.jobs...), s.backgroundWork.observed, s.backgroundWork.valid
}

func (s *OMPManagedSession) recordOMPBackgroundSafetyLocked(text string) {
	s.backgroundWork = ompBackgroundWorkState{observed: true, text: text}
	var raw struct {
		Version int                   `json:"v"`
		Jobs    []map[string]any      `json:"jobs"`
		Control *ompBackgroundControl `json:"control"`
	}
	if json.Unmarshal([]byte(text), &raw) != nil || raw.Version != 1 || raw.Jobs == nil {
		return
	}
	jobs := make([]OMPBackgroundJob, 0, len(raw.Jobs))
	seen := make(map[string]bool)
	for _, job := range raw.Jobs {
		id, idOK := job["id"].(string)
		kind, kindOK := job["type"].(string)
		label, labelOK := job["label"].(string)
		if !idOK || strings.TrimSpace(id) == "" || seen[id] || !kindOK || strings.TrimSpace(kind) == "" || !labelOK {
			return
		}
		seen[id] = true
		for _, key := range []string{"intent", "command"} {
			if value, exists := job[key]; exists {
				if _, ok := value.(string); !ok {
					return
				}
			}
		}
		jobs = append(jobs, OMPBackgroundJob{ID: id, Type: kind, Label: label, Intent: stringValue(job["intent"]), Command: stringValue(job["command"])})
	}
	s.backgroundWork.valid = true
	s.backgroundWork.jobs = jobs
	if c := raw.Control; c != nil && c.Version == 1 && c.Capability == "cancelAsyncJob" && strings.TrimSpace(c.Generation) != "" && strings.TrimSpace(c.SessionID) != "" {
		s.backgroundWork.control = c
	}
}
