package server

import (
	"context"
	"errors"
	"strings"

	"github.com/ByteTrue/byspace/internal/authz"
)

// sessionContextForSink resolves the immutable principal snapshot for a connection. Every real
// admission path registers before dispatch, so an unknown or detached sink has no grant. Direct
// handler entry points that never registered any connection keep the local-owner default.
func (s *Server) sessionContextForSink(sink frameSink) SessionContext {
	if s == nil || sink == nil {
		return SessionContext{}
	}
	if s.connectionRegistry != nil {
		if context, ok := s.connectionRegistry.snapshot(sink); ok {
			return context
		}
	}
	s.mu.Lock()
	perms, hasPerms := s.sinkPermissions[sink]
	scope := cloneSessionAccessScope(s.sinkScopes[sink])
	s.mu.Unlock()
	initialized := s.connectionRegistry.hasRegistered()
	if hasPerms || scope != nil {
		return SessionContext{principal: newPrincipal("", "", "", "", "", perms, scope), admitted: true}
	}
	if initialized {
		return SessionContext{}
	}
	return SessionContext{principal: newPrincipal("owner", "", "", "", "", authz.OwnerPermissions(), nil), admitted: true}
}

func (s *Server) requestSessionContext(ctx context.Context, sink frameSink) SessionContext {
	if snapshot, ok := requestSessionContextFrom(ctx); ok {
		return snapshot
	}
	return s.sessionContextForSink(sink)
}

// Direct handler calls have no dispatch snapshot. An admitted request must
// still hold its original grant even if the same permissions were restored.
func (s *Server) requestAccessCurrent(ctx context.Context) bool {
	session, captured := requestSessionContextFrom(ctx)
	return !captured || s.accessCurrent(session)
}

// authorizationForSink returns the principal a connection acts as.
//
// A direct local connection is the owner: the user started this daemon and holds the machine,
// so gating it behind a permission list would only introduce a way to lock themselves out. A
// connection that arrived through the relay will carry its granted permissions instead (that is
// where a restricted principal comes from), so the seam exists now and defaults to owner.
func (s *Server) authorizationForSink(sink frameSink) *authz.Authorization {
	snapshot := s.sessionContextForSink(sink)
	return snapshot.Principal().Authorization()
}

func (s *Server) authorizationForRequest(ctx context.Context, sink frameSink) *authz.Authorization {
	snapshot := s.requestSessionContext(ctx, sink)
	return snapshot.Principal().Authorization()
}

// outboundMessageAllowed applies the receive side of the semantic permission table. Status is
// also the handshake and operation-outcome envelope: server_info and correlated status replies
// must reach the admitted connection even when it does not hold daemon.read, while broadcast
// statuses such as daemon_config_changed remain permission-filtered.
func (s *Server) outboundMessageAllowed(ctx context.Context, sink frameSink, msgType string, payload any) bool {
	if msgType == "status" && outboundStatusEnvelopeDelivered(payload) {
		return true
	}
	return s.authorizationForRequest(ctx, sink).AllowsOutbound(msgType)
}

func outboundStatusEnvelopeDelivered(payload any) bool {
	fields, ok := scopePayloadMap(payload)
	if !ok {
		return false
	}
	if status, _ := fields["status"].(string); status == "server_info" {
		return true
	}
	_, correlated := fields["requestId"]
	return correlated
}

var agentCredentialPermissions = []string{"workspace.read", "workspace.write"}

func (s *Server) bindSinkAgentIdentity(sink frameSink, agentID string) {
	s.mu.Lock()
	if s.sinkAgentIDs == nil {
		s.sinkAgentIDs = make(map[frameSink]string)
	}
	if s.sinkPermissions == nil {
		s.sinkPermissions = make(map[frameSink][]string)
	}
	s.sinkAgentIDs[sink] = agentID
	s.sinkPermissions[sink] = append([]string(nil), agentCredentialPermissions...)
	s.mu.Unlock()
	if s.connectionRegistry != nil {
		s.connectionRegistry.updatePrincipal(sink, func(principal Principal) Principal {
			return newPrincipal("agent:"+agentID, "", "", "", "agent_credential", agentCredentialPermissions, principal.Scope())
		})
	}
}

func (s *Server) bindAgentCredential(sink frameSink, credential string) bool {
	agentID, ok := s.agentIDForCredential(credential)
	if !ok {
		return false
	}
	s.bindSinkAgentIdentity(sink, agentID)
	return true
}

func (s *Server) verifiedChiefActor(sink frameSink, claimed string, requireBound bool) (string, error) {
	s.mu.Lock()
	agentID := s.sinkAgentIDs[sink]
	s.mu.Unlock()
	claimed = strings.TrimSpace(claimed)
	if agentID != "" {
		if claimed != "" && claimed != agentID {
			return "", errors.New("callerAgentId does not match authenticated agent identity")
		}
		return agentID, nil
	}
	if claimed != "" {
		return "", errors.New("callerAgentId requires an authenticated agent identity")
	}
	if requireBound {
		return "", errors.New("authenticated agent identity required")
	}
	return "", nil
}

// SetSinkPermissions grants a connection a permission set, replacing the owner default.
func (s *Server) SetSinkPermissions(sink frameSink, permissions []string) {
	permissions = clonePermissionList(permissions)
	effective := permissions
	if s.connectionRegistry != nil {
		if updated, ok := s.connectionRegistry.updatePrincipal(sink, func(principal Principal) Principal {
			return principal.withPermissions(permissions)
		}); ok {
			effective = updated.Permissions()
		}
	}
	s.mu.Lock()
	if s.sinkPermissions == nil {
		s.sinkPermissions = make(map[frameSink][]string)
	}
	if ceiling, ok := s.sinkPermissionCeilings[sink]; ok && ceiling != nil {
		effective = intersectHostPermissions(effective, ceiling)
	}
	s.sinkPermissions[sink] = clonePermissionList(effective)
	if session := s.sinkClients[sink]; session != nil {
		s.syncClientSessionPermissionsLocked(session)
	}
	s.mu.Unlock()
}

// relayAuthPending marks a connection that arrived through the relay and has not completed hello
// admission inside the encrypted channel. Until it does, the connection holds no permissions at all.
func (s *Server) relayAuthPending(sink frameSink) {
	s.mu.Lock()
	if s.relayAuthPending_ == nil {
		s.relayAuthPending_ = make(map[frameSink]bool)
	}
	s.relayAuthPending_[sink] = true
	s.mu.Unlock()
}

// relayAuthResolved reports whether a relay connection still owes hello admission, and clears the mark.
func (s *Server) relayAuthResolved(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayAuthPending_ == nil || !s.relayAuthPending_[sink] {
		return false
	}
	delete(s.relayAuthPending_, sink)
	return true
}

// relayAuthIsPending reports whether this socket still has to complete hello admission.
//
// Relay sockets always do; their hello resolves it.
func (s *Server) relayAuthIsPending(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.relayAuthPending_ != nil && s.relayAuthPending_[sink]
}

// relayAuthForget drops the mark when the socket closes, so a sink that is reused cannot inherit it.
func (s *Server) relayAuthForget(sink frameSink) {
	s.mu.Lock()
	delete(s.relayAuthPending_, sink)
	delete(s.relayPasswordAuthed, sink)
	delete(s.sinkProducers, sink)
	delete(s.sinkSourceIDs, sink)
	delete(s.sinkPermissionCeilings, sink)
	delete(s.sinkAgentIDs, sink)
	s.mu.Unlock()
}

type producerIdentity struct {
	ServerID string
	SourceID string
}
