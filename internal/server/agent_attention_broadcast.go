package server

import (
	"context"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/attention"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordConnectionPresence keeps what a connection_heartbeat says about its sender.
func (s *Server) recordConnectionPresence(sink frameSink, appVisible bool, focusedAgentID, focusedTerminalID *string, lastActivityAt string) {
	presence := attention.ConnectionPresence{AppVisible: appVisible}
	if focusedAgentID != nil {
		presence.FocusedAgentID = strings.TrimSpace(*focusedAgentID)
	}
	if focusedTerminalID != nil {
		presence.FocusedTerminalID = strings.TrimSpace(*focusedTerminalID)
	}
	if at, err := time.Parse(time.RFC3339Nano, lastActivityAt); err == nil {
		presence.LastActivityAt = &at
	}
	s.mu.Lock()
	if _, connected := s.connections[sink]; connected {
		if s.connectionPresence == nil {
			s.connectionPresence = make(map[frameSink]attention.ConnectionPresence)
		}
		s.connectionPresence[sink] = presence
	}
	s.mu.Unlock()
}

// presenceSnapshot lists the handshaked connections with what each last reported; a
// connection that has not sent a heartbeat yet counts as absent.
func (s *Server) presenceSnapshot() ([]frameSink, []attention.ConnectionPresence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sinks := make([]frameSink, 0, len(s.connections))
	states := make([]attention.ConnectionPresence, 0, len(s.connections))
	for sink, handshaked := range s.connections {
		if !handshaked {
			continue
		}
		sinks = append(sinks, sink)
		states = append(states, s.connectionPresence[sink])
	}
	return sinks, states
}

// broadcastAgentAttention tells every connection an agent wants the user, and the presence policy
// picks who notifies: the one most recently active connection shows the in-app (OS) notification,
// nobody does while a visible connection is looking at the agent, and with nobody present it is a
// push. Port of websocket-server.ts broadcastAgentAttention; without it no connection ever got a
// shouldNotify, so the apps never notified.
func (s *Server) broadcastAgentAttention(rec store.AgentRecord, reason, timestamp string) {
	if isClientHiddenAgent(rec) {
		return
	}
	sinks, states := s.presenceSnapshot()
	plan := attention.ComputePlan(states, &attention.FocusTarget{Kind: "agent", ID: rec.ID},
		true, time.Now())
	recipient := s.notifyAttention(pushEvent{AgentID: rec.ID, Reason: reason, Timestamp: timestamp, Preview: pushBodyFor(rec)}, plan)
	if rec.WorkspaceID == "" {
		return
	}
	notification := map[string]any{
		"title": pushTitleFor(reason),
		"body":  pushBodyFor(rec),
		"data": map[string]any{
			"serverId":    s.serverID,
			"workspaceId": rec.WorkspaceID,
			"agentId":     rec.ID,
			"reason":      reason,
		},
	}
	ctx := context.Background()
	for i, sink := range sinks {
		shouldNotify := i == recipient
		_ = s.sendSessionMsg(ctx, sink, "agent_attention_required", map[string]any{
			"agentId":      rec.ID,
			"reason":       reason,
			"timestamp":    timestamp,
			"shouldNotify": shouldNotify,
			"notification": notification,
		})
	}
}
