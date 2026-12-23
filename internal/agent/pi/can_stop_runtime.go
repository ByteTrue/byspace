package pi

import "context"

// CanStopRuntime is the safety probe the daemon asks before it collects an idle runtime: the
// provider's own answer to "may this runtime be stopped now?".
//
// It refuses while pi is streaming, compacting or holding a queued message, and while its
// background-terminal roster has a task, because the daemon cannot see provider-side work. A
// runtime that already exited is nothing to protect, so it answers yes without asking pi — a
// request to a dead process would only fail. Every other failure is returned as an error, which
// the caller must treat as a refusal.
func (s *Session) CanStopRuntime(ctx context.Context) (bool, error) {
	if s.Status() == "closed" {
		return true, nil
	}
	if s.hasLocalRuntimeWork() {
		return false, nil
	}
	state, err := s.GetState(ctx)
	if err != nil {
		return false, err
	}
	if state.IsStreaming || state.IsCompacting || state.PendingMessageCount > 0 {
		return false, nil
	}
	tasks, err := s.ManageBackgroundTerminal(ctx, "")
	if err != nil {
		return false, err
	}
	if len(tasks) > 0 {
		return false, nil
	}
	return !s.hasLocalRuntimeWork(), nil
}

// hasLocalRuntimeWork protects provider operations that may be waiting for an RPC reply or user
// input but are not represented by Pi's get_state response.
func (s *Session) hasLocalRuntimeWork() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == "closed" {
		return false
	}
	return s.status == "running" || s.activeTurnID != "" || s.pendingPromptID != "" ||
		(s.activeCompactionID >= 0 && s.activeCompactionID < len(s.timeline)) ||
		len(s.pendingPermissions) > 0 || len(s.commandWaiters) > 0
}
