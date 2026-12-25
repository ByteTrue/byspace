package server

import (
	"errors"
	"strings"

	"github.com/ByteTrue/byspace/internal/authz"
)

// authorizationForSink returns the principal a connection acts as.
//
// A direct local connection is the owner: the user started this daemon and holds the machine,
// so gating it behind a permission list would only introduce a way to lock themselves out. A
// connection that arrived through the relay will carry its granted permissions instead (that is
// where a restricted principal comes from), so the seam exists now and defaults to owner.
func (s *Server) authorizationForSink(sink frameSink) *authz.Authorization {
	if s.connectionRegistry != nil {
		if context, ok := s.connectionRegistry.snapshot(sink); ok {
			return context.Principal().Authorization()
		}
	}
	s.mu.Lock()
	perms, ok := s.sinkPermissions[sink]
	s.mu.Unlock()
	if ok {
		return authz.New(clonePermissionList(perms))
	}
	return authz.NewOwner()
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
	s.mu.Lock()
	if s.sinkPermissions == nil {
		s.sinkPermissions = make(map[frameSink][]string)
	}
	s.sinkPermissions[sink] = clonePermissionList(permissions)
	if session := s.sinkClients[sink]; session != nil {
		session.Permissions = clonePermissionList(permissions)
	}
	s.mu.Unlock()
	if s.connectionRegistry != nil {
		s.connectionRegistry.updatePrincipal(sink, func(principal Principal) Principal {
			return principal.withPermissions(permissions)
		})
	}
}

// relayAuthPending marks a connection that arrived through the relay and has not yet proven a
// password inside the encrypted channel. Until it does, the connection holds no permissions at all.
func (s *Server) relayAuthPending(sink frameSink) {
	s.mu.Lock()
	if s.relayAuthPending_ == nil {
		s.relayAuthPending_ = make(map[frameSink]bool)
	}
	s.relayAuthPending_[sink] = true
	s.mu.Unlock()
}

// relayAuthResolved reports whether a relay connection still owes a password, and clears the mark.
func (s *Server) relayAuthResolved(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayAuthPending_ == nil || !s.relayAuthPending_[sink] {
		return false
	}
	delete(s.relayAuthPending_, sink)
	return true
}

// relayAuthIsPending reports whether this socket still has to prove a password.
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
