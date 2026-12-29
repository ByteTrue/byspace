package server

import (
	"context"
	"maps"
	"strings"
)

// Serialize protected delivery with the access-change notification on this
// connection only. A snapshot blocked before delivery must not overtake it.
func (s *Server) sendAgentFrame(ctx context.Context, sink frameSink, kind string, payload any) (err error) {
	if kind == "status" {
		defer func() {
			if err != nil {
				_ = sink.Close(wsCloseServerShutdown, "Refresh session access")
			}
		}()
	}
	entry := s.connectionRegistry.record(sink)
	if entry != nil {
		select {
		case entry.delivery <- struct{}{}:
			defer func() { <-entry.delivery }()
		case <-entry.detached:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	live := s.sessionContextForSink(sink)
	captured, hasRequest := requestSessionContextFrom(ctx)
	stale := func() bool {
		if kind == "status" {
			return false
		}
		staleResponse := hasRequest && captured.revoked != live.revoked && strings.HasSuffix(kind, ".response")
		return staleResponse || (entry != nil && !s.accessCurrent(live))
	}
	deny := func() error {
		if !strings.HasSuffix(kind, ".response") {
			return nil
		}
		if fields, ok := scopePayloadMap(payload); ok && fields["requestId"] != nil && live.admitted {
			return writeSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestId": fields["requestId"], "requestType": strings.TrimSuffix(kind, ".response") + ".request", "code": "access_denied", "error": "Session access changed"})
		}
		return nil
	}
	if stale() {
		return deny()
	}
	if kind == "status" {
		if !live.admitted {
			return nil
		}
		fields := maps.Clone(payload.(map[string]any))
		fields["permissions"] = live.principal.Authorization().List()

		return writeSessionMsg(ctx, sink, kind, fields)
	}
	authorizer := live.principal.Authorization()
	if !authorizer.AllowsOutbound(kind) {
		return nil
	}
	if !authorizer.Has("workspace.read") {
		payload = withoutPendingPermissions(kind, payload)
	}
	filtered, ok := s.scopeOutboundMessageForScope(live.principal.Scope(), kind, payload)
	if !ok {
		return nil
	}
	if stale() {
		return deny()
	}
	return writeSessionMsg(ctx, sink, kind, filtered)
}

// Keep write acknowledgements valid without disclosing pending prompts.
func withoutPendingPermissions(kind string, payload any) any {
	fields, ok := payload.(map[string]any)
	if !ok {
		return payload
	}
	switch kind {
	case "agent.clear_attention.response":
		result := maps.Clone(fields)
		result["agents"] = []any{}
		return result
	case "agent.cancel.response", "agent.create.response", "agent.resume.response", "agent.import.response":
		if agent, ok := fields["agent"].(map[string]any); ok {
			result := maps.Clone(fields)
			snapshot := maps.Clone(agent)
			snapshot["pendingPermissions"] = []any{}
			reason, _ := snapshot["attentionReason"].(*string)
			if reason != nil && *reason == AttentionReasonPermission || snapshot["attentionReason"] == AttentionReasonPermission {
				snapshot["attentionReason"] = nil
				snapshot["attentionTimestamp"] = nil
				snapshot["requiresAttention"] = false
			}
			result["agent"] = snapshot
			return result
		}
	}
	return payload
}
