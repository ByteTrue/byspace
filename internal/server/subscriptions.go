package server

import (
	"encoding/json"
	"strings"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// parseSubscribeValue decodes the wire `subscribe` object.
//
// The protocol contract is an object carrying an optional `subscriptionId`. Older Go code parsed
// the label catalog subscription as a boolean while the Web client sent an object; scalar values
// are rejected here so a boolean can never silently count as a subscription.
func parseSubscribeValue(raw json.RawMessage) (string, bool) {
	var subscribe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &subscribe); err != nil || subscribe == nil {
		return "", false
	}
	value, present := subscribe["subscriptionId"]
	if !present {
		return "", true
	}
	var id *string
	if err := json.Unmarshal(value, &id); err != nil || id == nil {
		return "", false
	}
	return *id, true
}

// subscribeRequestObject reports whether a request carries a top-level `subscribe` object.
func subscribeRequestObject(raw json.RawMessage) bool {
	var envelope struct {
		Subscribe json.RawMessage `json:"subscribe"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return false
	}
	_, ok := parseSubscribeValue(envelope.Subscribe)
	return ok
}

// directorySubscription records the directory event streams a socket asked to receive.
type directorySubscription struct {
	agents            bool
	includeBackground bool
	workspaces        bool
}

// markDirectorySubscribed records that sink owns a live agent or workspace/project directory
// stream. A socket that never sent a `subscribe` object receives no directory updates.
func (s *Server) markDirectorySubscribed(sink frameSink, agents, workspaces bool) {
	s.markDirectoryView(sink, agents, workspaces, false)
}

func (s *Server) subscribeAgentDirectory(sink frameSink, inclusive bool) {
	s.markDirectoryView(sink, true, false, inclusive)
}

func (s *Server) markDirectoryView(sink frameSink, agents, workspaces, inclusive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connections[sink] {
		return
	}
	if s.directorySubscribers == nil {
		s.directorySubscribers = make(map[frameSink]directorySubscription)
	}
	subscription := s.directorySubscribers[sink]
	if agents {
		subscription.agents = true
		subscription.includeBackground = inclusive
	}
	if workspaces {
		subscription.workspaces = true
	}
	s.directorySubscribers[sink] = subscription
}

// directoryUpdateAudience maps a directory event type to the streams that should receive it.
func directoryUpdateAudience(msgType string) (agents, workspaces, ok bool) {
	switch msgType {
	case "agent_update":
		return true, false, true
	case "workspace_update", "project.update":
		return false, true, true
	default:
		return false, false, false
	}
}

// workspaceLabelSubscribes reports whether a label list request carries the explicit subscribe
// object with a usable subscription identifier.
func workspaceLabelSubscribes(raw json.RawMessage) bool {
	subscriptionID, ok := parseSubscribeValue(raw)
	return ok && strings.TrimSpace(subscriptionID) != ""
}

// terminalDirectorySubscription is one (cwd, workspaceId) scope a socket subscribed to through
// terminal.list.subscribe.request.
type terminalDirectorySubscription struct {
	cwd         string
	workspaceID string
}

func terminalDirectorySubscriptionKey(workspaceID, cwd string) string {
	return workspaceID + "\x00" + cwd
}

// subscribeTerminalDirectory records that sink wants terminals_changed for this scope. The same
// socket may hold several scopes; subscribing twice is idempotent.
func (s *Server) subscribeTerminalDirectory(sink frameSink, cwd, workspaceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connections[sink] {
		return false
	}
	if s.terminalDirectorySubscribers == nil {
		s.terminalDirectorySubscribers = make(map[frameSink]map[string]terminalDirectorySubscription)
	}
	scopes := s.terminalDirectorySubscribers[sink]
	if scopes == nil {
		scopes = make(map[string]terminalDirectorySubscription)
		s.terminalDirectorySubscribers[sink] = scopes
	}
	scopes[terminalDirectorySubscriptionKey(workspaceID, cwd)] = terminalDirectorySubscription{
		cwd:         cwd,
		workspaceID: workspaceID,
	}
	return true
}

// releaseTerminalDirectorySubscriptions drops matching scopes for sink. Empty cwd and workspaceID
// release every scope for that socket.
func (s *Server) releaseTerminalDirectorySubscriptions(sink frameSink, cwd, workspaceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	scopes := s.terminalDirectorySubscribers[sink]
	if scopes == nil {
		return
	}
	if cwd == "" && workspaceID == "" {
		delete(s.terminalDirectorySubscribers, sink)
		return
	}
	for key, scope := range scopes {
		if workspaceID != "" && scope.workspaceID != workspaceID {
			continue
		}
		if cwd != "" && scope.cwd != cwd {
			continue
		}
		delete(scopes, key)
	}
	if len(scopes) == 0 {
		delete(s.terminalDirectorySubscribers, sink)
	}
}

func terminalDirectoryScopeMatchesEvent(scope terminalDirectorySubscription, cwd, workspaceID string) bool {
	if scope.workspaceID != "" && workspaceID != "" {
		return scope.workspaceID == workspaceID
	}
	if scope.workspaceID == "" && scope.cwd == "" {
		return true
	}
	if cwd == "" {
		return scope.workspaceID != "" && workspaceID == scope.workspaceID
	}
	if scope.cwd == "" {
		return false
	}
	return pathWithinRoot(scope.cwd, cwd)
}

func terminalMatchesDirectoryScope(session *terminal.Session, scope terminalDirectorySubscription) bool {
	if scope.workspaceID != "" {
		if session.WorkspaceID != "" {
			return session.WorkspaceID == scope.workspaceID
		}
		return scope.cwd != "" && pathWithinRoot(scope.cwd, session.Cwd)
	}
	if scope.cwd == "" {
		return true
	}
	return pathWithinRoot(scope.cwd, session.Cwd)
}

func terminalMatchesAnyDirectoryScope(session *terminal.Session, scopes []terminalDirectorySubscription) bool {
	for _, scope := range scopes {
		if terminalMatchesDirectoryScope(session, scope) {
			return true
		}
	}
	return false
}
