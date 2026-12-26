package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type tunnelAdmissionConstraint struct {
	ceiling      []string
	principalID  string
	accountID    string
	credentialID string
	scope        *sessionAccessScope
	channel      *hostLinkChannel
}

type tunnelAdmissionRefusal struct {
	code    string
	message string
}

func (s *Server) tunnelSessionForSink(sink frameSink) *networkTunnelSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tunnelSessions[sink]
}

func (s *Server) sendTunnelErrorAndClose(ctx context.Context, sink frameSink, code, message string) {
	_ = sendJSON(ctx, sink, map[string]any{"type": "tunnel_error", "code": code, "message": message})
	_ = sink.Close(websocket.StatusCode(wsCloseAuthFailed), message)
}

func (s *Server) handleTunnelHelloForChannel(ctx context.Context, channel *hostLinkChannel, raw json.RawMessage) {
	if channel == nil || channel.isClosed() {
		return
	}
	channel.mu.Lock()
	if channel.closed {
		channel.mu.Unlock()
		return
	}
	constraint := &tunnelAdmissionConstraint{
		ceiling:      clonePermissionList(channel.parentPermissions),
		principalID:  channel.parentPrincipalID,
		accountID:    channel.parentAccountID,
		credentialID: channel.parentCredentialID,
		scope:        cloneSessionAccessScope(channel.parentScope),
		channel:      channel,
	}
	channel.mu.Unlock()
	s.handleTunnelHelloWithConstraint(ctx, channel.virtualSink, raw, constraint)
}

func (s *Server) handleTunnelHello(ctx context.Context, sink frameSink, raw json.RawMessage) {
	s.handleTunnelHelloWithConstraint(ctx, sink, raw, nil)
}

func (s *Server) effectiveTunnelPolicy() accessPolicy {
	if s.access == nil {
		return accessPolicy{Mode: "open"}
	}
	return s.access.effectivePolicy()
}

func (s *Server) tunnelIdentityMatchesConstraint(identity *networkTunnelTicketIdentity, constraint *tunnelAdmissionConstraint) bool {
	if constraint == nil {
		return true
	}
	if constraint.principalID != "" || constraint.accountID != "" {
		principalAllowed := identity.PrincipalID != "" &&
			(identity.PrincipalID == constraint.principalID || identity.PrincipalID == constraint.accountID)
		accountAllowed := identity.AccountID != "" &&
			(identity.AccountID == constraint.accountID || identity.AccountID == constraint.principalID)
		if !principalAllowed && !accountAllowed {
			return false
		}
		if constraint.accountID != "" && identity.AccountID != "" && identity.AccountID != constraint.accountID {
			return false
		}
	}
	if constraint.credentialID != "" {
		if identity.Admission == nil || identity.Admission.CredentialID != constraint.credentialID {
			return false
		}
	}
	return true
}

func (s *Server) validateNetworkTunnelAdmission(identity *networkTunnelTicketIdentity, sink frameSink, viaRelay bool, constraint *tunnelAdmissionConstraint) *tunnelAdmissionRefusal {
	unauthorized := func(message string) *tunnelAdmissionRefusal {
		return &tunnelAdmissionRefusal{code: "unauthorized", message: message}
	}
	if identity == nil {
		return &tunnelAdmissionRefusal{code: "invalid_ticket", message: "Tunnel ticket is invalid, expired, or already used"}
	}
	if identity.Scope != nil {
		return unauthorized("Scoped sessions cannot open network tunnels")
	}
	if constraint != nil {
		if constraint.channel != nil && constraint.channel.isClosed() {
			return unauthorized("Host channel closed")
		}
		if constraint.scope != nil {
			return unauthorized("Scoped sessions cannot open network tunnels")
		}
		if !accessContainsString(constraint.ceiling, "workspace.write") {
			return unauthorized("Principal is not authorized to open network tunnels")
		}
		if !s.tunnelIdentityMatchesConstraint(identity, constraint) {
			return unauthorized("Tunnel ticket does not belong to the channel caller")
		}
	}
	if !accessContainsString(identity.Permissions, "workspace.write") {
		return unauthorized("Principal is not authorized to open network tunnels")
	}
	policy := s.effectiveTunnelPolicy()
	unprotected := identity.Admission != nil && identity.Admission.Unprotected
	if unprotected {
		if policy.Mode == "protected" {
			return unauthorized("Authentication required")
		}
		if viaRelay && policy.RelayRequiresAuth {
			return unauthorized("The relay requires authentication to open network tunnels")
		}
	}

	var (
		sessionFound      bool
		activeSinks       int
		sessionAuth       string
		sessionAccountID  string
		sessionPrincipal  string
		sessionCredential string
		sessionScope      *sessionAccessScope
		sessionPerms      []string
	)
	s.mu.Lock()
	if session := s.clientSessions[identity.SessionID]; session != nil {
		sessionFound = true
		activeSinks = len(session.Sinks)
		sessionAuth = session.AuthMethod
		sessionAccountID = session.AccountID
		sessionPrincipal = session.PrincipalID
		sessionCredential = session.CredentialID
		sessionScope = cloneSessionAccessScope(session.Scope)
		if sessionScope == nil {
			for activeSink := range session.Sinks {
				if scope := s.sinkScopes[activeSink]; scope != nil {
					sessionScope = cloneSessionAccessScope(scope)
					break
				}
			}
		}
		sessionPerms = clonePermissionList(session.Permissions)
	}
	s.mu.Unlock()
	if !sessionFound || activeSinks == 0 {
		return unauthorized("Tunnel ticket session is no longer active")
	}
	if identity.AccountID != "" {
		if sessionAccountID != identity.AccountID {
			return unauthorized("Tunnel ticket session does not match its principal")
		}
	} else if identity.PrincipalID != "" && sessionPrincipal != identity.PrincipalID && sessionAccountID != identity.PrincipalID {
		return unauthorized("Tunnel ticket session does not match its principal")
	}
	if identity.Admission != nil && identity.Admission.CredentialID != "" && sessionCredential != "" &&
		identity.Admission.CredentialID != sessionCredential {
		return unauthorized("Tunnel ticket credential does not match its session")
	}
	if sessionScope != nil {
		return unauthorized("Scoped sessions cannot open network tunnels")
	}
	if !accessContainsString(sessionPerms, "workspace.write") {
		return unauthorized("Principal is not authorized to open network tunnels")
	}
	if sessionAuth != "local_credential" && sessionAuth != "agent_credential" &&
		s.daemonPasswordHash() != "" && passwordVersionOf(s) != identity.PasswordVersion {
		return unauthorized("Tunnel ticket is no longer valid")
	}
	if identity.Admission != nil && identity.Admission.CredentialID != "" && s.access != nil {
		resolved, _, _ := s.access.admissionCredential(identity.Admission.CredentialID, "")
		if resolved == nil {
			return unauthorized("Tunnel ticket credential is no longer active")
		}
		if !accessContainsString(accessAccountPermissionsList(resolved.Account), "workspace.write") {
			return unauthorized("Principal is not authorized to open network tunnels")
		}
		accountID := identity.AccountID
		if accountID == "" {
			accountID = identity.PrincipalID
		}
		if resolved.Account.ID != accountID {
			return unauthorized("Tunnel ticket credential does not match its principal")
		}
	}
	if sessionAccountID != "" && sessionAuth != "agent_credential" && s.access != nil {
		permissions, active := s.access.activeAccountPermissions(sessionAccountID)
		if !active || !accessContainsString(permissions, "workspace.write") {
			return unauthorized("Principal is not authorized to open network tunnels")
		}
	}
	return nil
}

func (s *Server) tunnelSinkStillOwned(sink frameSink, session *networkTunnelSession, constraint *tunnelAdmissionConstraint) *tunnelAdmissionRefusal {
	if session == nil || session.isClosed() {
		return &tunnelAdmissionRefusal{code: "unauthorized", message: "Tunnel ticket is no longer valid"}
	}
	if constraint != nil && constraint.channel != nil && constraint.channel.isClosed() {
		return &tunnelAdmissionRefusal{code: "unauthorized", message: "Host channel closed"}
	}
	if constraint == nil && s.connectionRegistry != nil {
		if _, ok := s.connectionRegistry.snapshot(sink); !ok {
			return &tunnelAdmissionRefusal{code: "unauthorized", message: "Tunnel connection closed"}
		}
	}
	return nil
}

func (s *Server) attachNetworkTunnelSession(sink frameSink, identity *networkTunnelTicketIdentity) *networkTunnelSession {
	var admission *networkTunnelAdmission
	if identity.Admission != nil {
		copied := *identity.Admission
		admission = &copied
	}
	session := s.networkTunnel.attachTunnelSocket(sink, struct {
		principalID string
		sessionID   string
		admission   *networkTunnelAdmission
	}{principalID: identity.PrincipalID, sessionID: identity.SessionID, admission: admission})
	s.mu.Lock()
	if s.tunnelSessions == nil {
		s.tunnelSessions = make(map[frameSink]*networkTunnelSession)
	}
	previous := s.tunnelSessions[sink]
	s.tunnelSessions[sink] = session
	s.mu.Unlock()
	if previous != nil && previous != session {
		previous.teardown()
	}
	return session
}

func (s *Server) removeNetworkTunnelSession(sink frameSink, session *networkTunnelSession) {
	if session == nil {
		return
	}
	s.mu.Lock()
	if s.tunnelSessions[sink] == session {
		delete(s.tunnelSessions, sink)
	}
	s.mu.Unlock()
	session.teardown()
}

func (s *Server) teardownTunnelSessionsOnSinks(sinks []frameSink) {
	if s == nil || len(sinks) == 0 {
		return
	}
	var sessions []*networkTunnelSession
	seen := map[*networkTunnelSession]bool{}
	s.mu.Lock()
	for _, sink := range sinks {
		session := s.tunnelSessions[sink]
		if session == nil || seen[session] {
			continue
		}
		seen[session] = true
		delete(s.tunnelSessions, sink)
		sessions = append(sessions, session)
	}
	s.mu.Unlock()
	for _, session := range sessions {
		session.teardown()
	}
}

func (s *Server) closeTunnelSessionsOnSinks(sinks []frameSink, code uint16, reason string) {
	if s == nil || len(sinks) == 0 {
		return
	}
	var sessions []*networkTunnelSession
	seen := map[*networkTunnelSession]bool{}
	s.mu.Lock()
	for _, sink := range sinks {
		session := s.tunnelSessions[sink]
		if session == nil || seen[session] {
			continue
		}
		seen[session] = true
		delete(s.tunnelSessions, sink)
		sessions = append(sessions, session)
	}
	s.mu.Unlock()
	for _, session := range sessions {
		session.close(code, reason)
	}
}

func (s *Server) admitNetworkTunnelSession(sink frameSink, identity *networkTunnelTicketIdentity, viaRelay bool, constraint *tunnelAdmissionConstraint) (*networkTunnelSession, *tunnelAdmissionRefusal) {
	validate := func() *tunnelAdmissionRefusal {
		return s.validateNetworkTunnelAdmission(identity, sink, viaRelay, constraint)
	}
	if s.accessControl == nil {
		if refusal := validate(); refusal != nil {
			return nil, refusal
		}
		session := s.attachNetworkTunnelSession(sink, identity)
		if refusal := s.tunnelSinkStillOwned(sink, session, constraint); refusal != nil {
			s.removeNetworkTunnelSession(sink, session)
			return nil, refusal
		}
		return session, nil
	}

	s.accessControl.applyMu.Lock()
	defer s.accessControl.applyMu.Unlock()
	var session *networkTunnelSession
	for {
		s.accessControl.drainPendingLocked()
		if refusal := validate(); refusal != nil {
			if session != nil {
				s.removeNetworkTunnelSession(sink, session)
			}
			return nil, refusal
		}
		if session != nil && session.isClosed() {
			s.removeNetworkTunnelSession(sink, session)
			return nil, &tunnelAdmissionRefusal{code: "unauthorized", message: "Tunnel ticket is no longer valid"}
		}
		if session == nil {
			if s.access.currentRevision() != s.accessControl.applied {
				continue
			}
			session = s.attachNetworkTunnelSession(sink, identity)
			if session.isClosed() {
				s.removeNetworkTunnelSession(sink, session)
				return nil, &tunnelAdmissionRefusal{code: "unauthorized", message: "Tunnel ticket is no longer valid"}
			}
		}
		s.accessControl.drainPendingLocked()
		if s.access.currentRevision() == s.accessControl.applied && !session.isClosed() {
			if refusal := s.tunnelSinkStillOwned(sink, session, constraint); refusal != nil {
				s.removeNetworkTunnelSession(sink, session)
				return nil, refusal
			}
			return session, nil
		}
		if session.isClosed() {
			s.removeNetworkTunnelSession(sink, session)
			return nil, &tunnelAdmissionRefusal{code: "unauthorized", message: "Tunnel ticket is no longer valid"}
		}
	}
}

func (s *Server) handleTunnelHelloWithConstraint(ctx context.Context, sink frameSink, raw json.RawMessage, constraint *tunnelAdmissionConstraint) {
	if s.sinkAdmitted(sink) {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid hello")
		return
	}
	var hello struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(raw, &hello); err != nil || strings.TrimSpace(hello.Ticket) == "" {
		_ = sink.Close(websocket.StatusCode(wsCloseInvalidHello), "Invalid tunnel hello")
		return
	}
	if s.networkTunnel == nil {
		_ = sendJSON(ctx, sink, map[string]any{"type": "tunnel_error", "code": "unauthorized", "message": "Network tunnels are unavailable"})
		_ = sink.Close(websocket.StatusCode(wsCloseAuthFailed), "Network tunnels unavailable")
		return
	}
	redeemed := s.networkTunnel.redeemTicket(hello.Ticket)
	if redeemed == nil {
		s.sendTunnelErrorAndClose(ctx, sink, "invalid_ticket", "Tunnel ticket is invalid, expired, or already used")
		return
	}
	viaRelay := false
	s.mu.Lock()
	viaRelay = s.sinkTransports[sink] == "relay"
	s.mu.Unlock()
	if !viaRelay {
		viaRelay = s.relayAuthIsPending(sink)
	}
	session, refusal := s.admitNetworkTunnelSession(sink, redeemed, viaRelay, constraint)
	if refusal != nil {
		s.sendTunnelErrorAndClose(ctx, sink, refusal.code, refusal.message)
		return
	}
	// The tunnel owns this socket from here; pending hello deadlines and relay auth state no
	// longer apply to it.
	s.relayAuthResolved(sink)
	session.sendReadyHandshake()
	if session.isClosed() {
		s.removeNetworkTunnelSession(sink, session)
	}
}

func (s *Server) handleNetworkTunnelCreateTicket(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	if s.sinkScopeForRequest(ctx, sink) != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "network.tunnel.create_ticket.request",
			"code": "access_denied", "error": "Operation is not allowed under a scoped session",
		})
		return
	}
	if !s.authorizationForRequest(ctx, sink).Has("workspace.write") {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "network.tunnel.create_ticket.request",
			"code": "access_denied", "error": "Session is not authorized for network.tunnel.create_ticket.request",
		})
		return
	}
	if s.networkTunnel == nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "network.tunnel.create_ticket.request",
			"code": "handler_error", "error": "Network tunnels are unavailable",
		})
		return
	}
	requestSession := s.requestSessionContext(ctx, sink)
	requestPrincipal := requestSession.Principal()
	permissions := requestPrincipal.Authorization().List()
	caller := s.callerForRequest(ctx, sink)
	principalID := caller.AccountID
	if principalID == "" {
		principalID = requestPrincipal.ID()
	}
	authMethod := requestPrincipal.AuthMethod()
	credentialID := requestPrincipal.CredentialID()
	transport := ""
	s.mu.Lock()
	if principalID == "" {
		if meta := s.sinkClients[sink]; meta != nil {
			principalID = meta.PrincipalID
		}
	}
	if authMethod == "" {
		authMethod = s.sinkAuthMethods[sink]
	}
	if credentialID == "" {
		credentialID = s.sinkCredentialIDs[sink]
	}
	if credentialID == "" {
		if meta := s.sinkClients[sink]; meta != nil {
			credentialID = meta.CredentialID
		}
	}
	transport = s.sinkTransports[sink]
	s.mu.Unlock()
	if principalID == "" {
		principalID = "owner"
	}
	accountID := requestPrincipal.AccountID()
	admission := &networkTunnelAdmission{
		CredentialID: credentialID,
		Unprotected:  authMethod == "unprotected",
		ViaRelay:     transport == "relay" || s.relayAuthIsPending(sink),
	}
	issued := s.networkTunnel.createTicket(networkTunnelTicketIdentity{
		PrincipalID:     principalID,
		AccountID:       accountID,
		Permissions:     permissions,
		SessionID:       caller.SessionID,
		PasswordVersion: passwordVersionOf(s),
		Scope:           requestPrincipal.Scope(),
		Admission:       admission,
	})
	_ = s.sendSessionMsg(ctx, sink, "network.tunnel.create_ticket.response", map[string]any{
		"requestId": req.RequestID, "ticket": issued.Ticket, "expiresAtMs": issued.ExpiresAtMs,
	})
}

var _ = time.Now
