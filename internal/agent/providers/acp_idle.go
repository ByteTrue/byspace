package providers

import (
	"context"
	"time"
)

// MatchesPersistence uses ACP's session id as its resume handle; it is not a session file.
func (s *ACPSession) MatchesPersistence(id, handle string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID != "" && id == s.sessionID && handle == s.sessionID
}

// CanStopRuntime uses the native ACP session ledger, not a transport/plugin capability. ACP
// has no generic idle RPC: only an owned, connected, negotiated resumable session with no
// foreground/deferred work, requests, buffered output, terminals or observed children may stop.
func (s *ACPSession) CanStopRuntime(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	revision, quiet := s.idleActivity.snapshot()
	if !quiet {
		return false, nil
	}
	// Lifecycle delivery and native requests use this same ownership lock. Do not wait behind
	// a provider operation: an in-flight operation is itself a veto.
	if !s.emitMu.TryLock() {
		return false, nil
	}
	defer s.emitMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.closeRequested || s.cmd == nil || s.stdin == nil || s.waitDone == nil || s.processErr != nil ||
		s.status != "idle" || s.sessionID == "" || s.activeTurnID != "" || s.promptCancel != nil || s.finishErr != nil ||
		len(s.pending) != 0 || len(s.pendingPermissions) != 0 || len(s.permissionRPCIDs) != 0 || len(s.elicitationForms) != 0 ||
		s.delivering != 0 || s.activeUserTextIdx >= 0 || s.activeTextIdx >= 0 || s.activeThinkIdx >= 0 || (s.frames != nil && len(s.frames.Pending()) != 0) {
		return false, nil
	}
	load, _ := s.agentCapabilities["loadSession"].(bool)
	capabilities, _ := s.agentCapabilities["sessionCapabilities"].(map[string]any)
	resume, ok := capabilities["resume"].(map[string]any)
	if !load && (!ok || resume == nil) {
		return false, nil
	}
	select {
	case <-s.waitDone:
		return false, nil
	default:
	}
	for _, entry := range s.timeline {
		if entry.Item.Type == "tool_call" && !nativeWorkTerminal(entry.Item.Status) {
			return false, nil
		}
	}
	// A remote/transport-only Antigravity adapter has no proven local child inventory.
	if isAntigravity(s.provider) && s.agy == nil {
		return false, nil
	}
	if s.agy != nil {
		if !s.agy.ready || s.agy.replay || len(s.agy.events) != 0 {
			return false, nil
		}
		for _, owner := range s.agy.order {
			if len(owner.pending) != 0 || (!owner.closed && !owner.hidden && owner != s.agy.root && !nativeWorkTerminal(owner.descriptor.Status)) {
				return false, nil
			}
		}
		for id, call := range s.agy.calls {
			if !nativeWorkTerminal(call.item.Status) {
				return false, nil
			}
			if call.name == "invoke_subagent" {
				if call.finished.IsZero() || time.Since(call.finished) < agyInvokeGrace {
					return false, nil
				}
				// An invocation is not proof of a child inventory. Wait until its native
				// output has been associated with an observed, settled owner.
				known := false
				for _, owner := range s.agy.order {
					if owner.descriptor.ToolCallID != nil && *owner.descriptor.ToolCallID == id {
						known = true
						break
					}
				}
				if !known {
					return false, nil
				}
			} else if !call.handled && call.item.Status == "completed" {
				return false, nil
			}
		}
	}
	s.acpTerminalsMu.Lock()
	defer s.acpTerminalsMu.Unlock()
	for _, terminal := range s.acpTerminals {
		select {
		case <-terminal.done:
		default:
			return false, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	after, quiet := s.idleActivity.snapshot()
	return quiet && after == revision, nil
}
