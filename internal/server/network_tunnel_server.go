package server

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/coder/websocket"
)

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
	ceiling := append([]string(nil), channel.parentPermissions...)
	s.handleTunnelHelloWithCeiling(ctx, channel.virtualSink, raw, ceiling)
}

func (s *Server) handleTunnelHello(ctx context.Context, sink frameSink, raw json.RawMessage) {
	s.handleTunnelHelloWithCeiling(ctx, sink, raw, nil)
}

func (s *Server) handleTunnelHelloWithCeiling(ctx context.Context, sink frameSink, raw json.RawMessage, admissionCeiling []string) {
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
	if viaRelay && redeemed.Admission != nil && redeemed.Admission.Unprotected {
		if s.access != nil && s.access.effectivePolicy().RelayRequiresAuth {
			s.sendTunnelErrorAndClose(ctx, sink, "unauthorized", "The relay requires authentication to open network tunnels")
			return
		}
	}
	if !accessContainsString(redeemed.Permissions, "workspace.write") ||
		(admissionCeiling != nil && !accessContainsString(admissionCeiling, "workspace.write")) {
		s.sendTunnelErrorAndClose(ctx, sink, "unauthorized", "Principal is not authorized to open network tunnels")
		return
	}
	admission := redeemed.Admission
	if admission != nil {
		copied := *admission
		copied.ViaRelay = copied.ViaRelay || viaRelay
		admission = &copied
	}
	session := s.networkTunnel.attachTunnelSocket(sink, struct {
		principalID string
		sessionID   string
		admission   *networkTunnelAdmission
	}{principalID: redeemed.PrincipalID, sessionID: redeemed.SessionID, admission: admission})
	s.mu.Lock()
	if s.tunnelSessions == nil {
		s.tunnelSessions = make(map[frameSink]*networkTunnelSession)
	}
	s.tunnelSessions[sink] = session
	s.mu.Unlock()
	// The tunnel owns this socket from here; pending hello deadlines and relay auth state no
	// longer apply to it.
	s.relayAuthResolved(sink)
	session.sendReadyHandshake()
	if session.isClosed() {
		s.mu.Lock()
		if s.tunnelSessions[sink] == session {
			delete(s.tunnelSessions, sink)
		}
		s.mu.Unlock()
	}
}

func (s *Server) handleNetworkTunnelCreateTicket(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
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
	permissions := s.authorizationForRequest(ctx, sink).List()
	caller := s.callerForRequest(ctx, sink)
	principalID := caller.AccountID
	if principalID == "" {
		s.mu.Lock()
		if meta := s.sinkClients[sink]; meta != nil {
			principalID = meta.PrincipalID
		}
		s.mu.Unlock()
	}
	if principalID == "" {
		principalID = "owner"
	}
	authMethod := s.sinkAuthMethodOf(sink)
	s.mu.Lock()
	credentialID := s.sinkCredentialIDs[sink]
	transport := s.sinkTransports[sink]
	s.mu.Unlock()
	var admission *networkTunnelAdmission
	if credentialID != "" || authMethod == "unprotected" || transport == "relay" || authMethod == "local_credential" || authMethod == "password" || authMethod == "device_key" {
		admission = &networkTunnelAdmission{
			CredentialID: credentialID,
			Unprotected:  authMethod == "unprotected",
			ViaRelay:     transport == "relay",
		}
	}
	issued := s.networkTunnel.createTicket(networkTunnelTicketIdentity{
		PrincipalID: principalID,
		Permissions: permissions,
		SessionID:   caller.SessionID,
		Admission:   admission,
	})
	_ = s.sendSessionMsg(ctx, sink, "network.tunnel.create_ticket.response", map[string]any{
		"requestId": req.RequestID, "ticket": issued.Ticket, "expiresAtMs": issued.ExpiresAtMs,
	})
}

var _ = time.Now
