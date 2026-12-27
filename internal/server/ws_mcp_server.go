package server

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

func mcpPermissionStrings(values []protocoldto.DaemonPermission) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, string(value))
	}
	return out
}

func mcpPermissionList(values *[]protocoldto.DaemonPermission) []string {
	if values == nil {
		return nil
	}
	return mcpPermissionStrings(*values)
}

type mcpWSSubscription struct {
	ID   string
	Stop func()
}

func (s *Server) sendMCPServerError(ctx context.Context, sink frameSink, requestID, requestType string, err error) {
	code := "mcp_server_error"
	message := err.Error()
	var serverErr *mcpServerError
	if errors.As(err, &serverErr) {
		code = serverErr.Code
		message = serverErr.Message
	}
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType, "code": code, "error": message,
	})
}

func (s *Server) handleMCPServerGetStatus(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.McpServerGetStatusRequest]("mcp_server.get_status.request", raw)
	if err != nil {
		return
	}
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.get_status.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	status := s.mcpServer.getStatus()
	if !derefBool(req.Observe) {
		s.cleanupMCPStatusSubscription(sink)
		_ = s.sendSessionMsg(ctx, sink, "mcp_server.get_status.response", map[string]any{
			"requestId": req.RequestId, "status": status,
		})
		return
	}
	subscriptionID := newClientSubscriptionID()
	stop := s.mcpServer.subscribeStatus(func(updated map[string]any) {
		sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.sendSessionMsg(sendCtx, sink, "mcp_server.status.changed", map[string]any{
			"subscriptionId": subscriptionID, "status": updated,
		})
	})
	s.storeMCPStatusSubscription(sink, mcpWSSubscription{ID: subscriptionID, Stop: stop})
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.get_status.response", map[string]any{
		"requestId": req.RequestId, "subscriptionId": subscriptionID, "status": status,
	})
}

func (s *Server) handleMCPServerConfigure(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.McpServerConfigureRequest]("mcp_server.configure.request", raw)
	if decodeErr != nil {
		s.sendMCPServerError(ctx, sink, "", "mcp_server.configure.request", newMCPServerError("invalid_config", "Invalid MCP Server configuration."))
		return
	}
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.configure.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	patch := mcpServerConfigPatch{Enabled: req.Enabled}
	if req.TunnelProviderId.Present {
		patch.TunnelProviderIDSet = true
		if req.TunnelProviderId.Value != nil {
			patch.TunnelProviderID = req.TunnelProviderId.Value
		}
	}
	if req.PublicUrl.Present {
		patch.PublicURLSet = true
		if req.PublicUrl.Value != nil {
			patch.PublicURL = req.PublicUrl.Value
		}
	}
	if req.Auth != nil {
		authPatch := &mcpServerAuthPatch{
			BearerTokens: req.Auth.BearerTokens,
			OAuth:        req.Auth.Oauth,
		}
		if req.Auth.DefaultPermissions != nil {
			authPatch.DefaultPermissions = mcpPermissionStrings(*req.Auth.DefaultPermissions)
			authPatch.DefaultPermissionsSet = true
		}
		patch.Auth = authPatch
	}
	grantor := s.authorizationForRequest(ctx, sink).List()
	status, err := s.configureMCPServer(patch, grantor)
	if err != nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.configure.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.configure.response", map[string]any{
		"requestId": req.RequestId, "status": status,
	})
}

func (s *Server) handleMCPServerAccessList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.McpServerAccessListRequest]("mcp_server.access.list.request", raw)
	if err != nil {
		return
	}
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.access.list.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	access := s.mcpServer.getAccess()
	if !derefBool(req.Observe) {
		s.cleanupMCPAccessSubscription(sink)
		payload := map[string]any{"requestId": req.RequestId}
		for k, v := range access {
			payload[k] = v
		}
		_ = s.sendSessionMsg(ctx, sink, "mcp_server.access.list.response", payload)
		return
	}
	subscriptionID := newClientSubscriptionID()
	stop := s.mcpServer.subscribeAccess(func() {
		sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		payload := map[string]any{"subscriptionId": subscriptionID}
		for k, v := range s.mcpServer.getAccess() {
			payload[k] = v
		}
		_ = s.sendSessionMsg(sendCtx, sink, "mcp_server.access.changed", payload)
	})
	s.storeMCPAccessSubscription(sink, mcpWSSubscription{ID: subscriptionID, Stop: stop})
	payload := map[string]any{"requestId": req.RequestId, "subscriptionId": subscriptionID}
	for k, v := range access {
		payload[k] = v
	}
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.access.list.response", payload)
}

func (s *Server) handleMCPServerTokensCreate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.McpServerTokensCreateRequest]("mcp_server.tokens.create.request", raw)
	if decodeErr != nil {
		s.sendMCPServerError(ctx, sink, "", "mcp_server.tokens.create.request", newMCPServerError("invalid_config", "Invalid token request."))
		return
	}
	permissions := mcpPermissionStrings(req.Permissions)
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.tokens.create.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	if len(permissions) < 1 || len(permissions) > mcpServerMaxPermissions {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.tokens.create.request", newMCPServerError("invalid_config", "Choose between 1 and 32 permissions."))
		return
	}
	for _, permission := range permissions {
		if !isValidMCPPermission(permission) {
			s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.tokens.create.request", newMCPServerError("invalid_config", "Unknown permission: "+permission))
			return
		}
	}
	credential, token, err := s.mcpServer.createToken(req.Label, permissions, req.ExpiresAt, s.authorizationForRequest(ctx, sink).List())
	if err != nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.tokens.create.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.tokens.create.response", map[string]any{
		"requestId": req.RequestId, "credential": credential, "token": token,
	})
}

func (s *Server) handleMCPServerCredentialsRevoke(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.McpServerCredentialsRevokeRequest]("mcp_server.credentials.revoke.request", raw)
	if err != nil {
		return
	}
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.credentials.revoke.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	revoked := s.mcpServer.credentials.revoke(req.CredentialId)
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.credentials.revoke.response", map[string]any{
		"requestId": req.RequestId, "credentialId": req.CredentialId, "revoked": revoked,
	})
}

func (s *Server) handleMCPServerApprovalsDecide(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.McpServerApprovalsDecideRequest]("mcp_server.approvals.decide.request", raw)
	if decodeErr != nil {
		s.sendMCPServerError(ctx, sink, "", "mcp_server.approvals.decide.request", newMCPServerError("invalid_config", "Invalid approval decision."))
		return
	}
	permissions := mcpPermissionList(req.Permissions)
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approvals.decide.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	approve := req.Decision == "approve"
	if approve && len(permissions) == 0 {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approvals.decide.request", newMCPServerError("invalid_config", "Choose what the app may do."))
		return
	}
	if approve {
		if len(permissions) > mcpServerMaxPermissions {
			s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approvals.decide.request", newMCPServerError("invalid_config", "Set at most 32 permissions."))
			return
		}
		for _, permission := range permissions {
			if !isValidMCPPermission(permission) {
				s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approvals.decide.request", newMCPServerError("invalid_config", "Unknown permission: "+permission))
				return
			}
		}
	}
	if err := s.mcpServer.decideApproval(req.ApprovalId, approve, permissions, s.authorizationForRequest(ctx, sink).List()); err != nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approvals.decide.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.approvals.decide.response", map[string]any{
		"requestId": req.RequestId, "approvalId": req.ApprovalId,
	})
}

func (s *Server) handleMCPServerApprovalCodesCreate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.McpServerApprovalCodesCreateRequest]("mcp_server.approval_codes.create.request", raw)
	if decodeErr != nil {
		s.sendMCPServerError(ctx, sink, "", "mcp_server.approval_codes.create.request", newMCPServerError("invalid_config", "Invalid approval code request."))
		return
	}
	permissions := mcpPermissionStrings(req.Permissions)
	if s.mcpServer == nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approval_codes.create.request", newMCPServerError("unavailable", "MCP Server is unavailable."))
		return
	}
	if len(permissions) < 1 || len(permissions) > mcpServerMaxPermissions {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approval_codes.create.request", newMCPServerError("invalid_config", "Choose between 1 and 32 permissions."))
		return
	}
	for _, permission := range permissions {
		if !isValidMCPPermission(permission) {
			s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approval_codes.create.request", newMCPServerError("invalid_config", "Unknown permission: "+permission))
			return
		}
	}
	code, expiresAt, err := s.mcpServer.createApprovalCode(permissions, s.authorizationForRequest(ctx, sink).List())
	if err != nil {
		s.sendMCPServerError(ctx, sink, req.RequestId, "mcp_server.approval_codes.create.request", err)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "mcp_server.approval_codes.create.response", map[string]any{
		"requestId": req.RequestId, "code": code, "expiresAt": expiresAt,
	})
}

// storeMCPStatusSubscription replaces a sink's status listener, or stops the new listener
// immediately when the connection already closed. Stop callbacks always run after s.mu is released.
func (s *Server) storeMCPStatusSubscription(sink frameSink, sub mcpWSSubscription) {
	var stop func()
	s.mu.Lock()
	if _, connected := s.connections[sink]; connected {
		if existing, ok := s.mcpStatusSubscriptions[sink]; ok && existing.Stop != nil {
			stop = existing.Stop
		}
		if s.mcpStatusSubscriptions == nil {
			s.mcpStatusSubscriptions = make(map[frameSink]mcpWSSubscription)
		}
		s.mcpStatusSubscriptions[sink] = sub
	} else {
		stop = sub.Stop
	}
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (s *Server) storeMCPAccessSubscription(sink frameSink, sub mcpWSSubscription) {
	var stop func()
	s.mu.Lock()
	if _, connected := s.connections[sink]; connected {
		if existing, ok := s.mcpAccessSubscriptions[sink]; ok && existing.Stop != nil {
			stop = existing.Stop
		}
		if s.mcpAccessSubscriptions == nil {
			s.mcpAccessSubscriptions = make(map[frameSink]mcpWSSubscription)
		}
		s.mcpAccessSubscriptions[sink] = sub
	} else {
		stop = sub.Stop
	}
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (s *Server) cleanupMCPStatusSubscription(sink frameSink) {
	s.mu.Lock()
	sub, ok := s.mcpStatusSubscriptions[sink]
	delete(s.mcpStatusSubscriptions, sink)
	s.mu.Unlock()
	if ok && sub.Stop != nil {
		sub.Stop()
	}
}

func (s *Server) cleanupMCPAccessSubscription(sink frameSink) {
	s.mu.Lock()
	sub, ok := s.mcpAccessSubscriptions[sink]
	delete(s.mcpAccessSubscriptions, sink)
	s.mu.Unlock()
	if ok && sub.Stop != nil {
		sub.Stop()
	}
}

func (s *Server) cleanupMCPServerSubscriptions(sink frameSink) {
	s.mu.Lock()
	statusSub, hasStatus := s.mcpStatusSubscriptions[sink]
	accessSub, hasAccess := s.mcpAccessSubscriptions[sink]
	delete(s.mcpStatusSubscriptions, sink)
	delete(s.mcpAccessSubscriptions, sink)
	s.mu.Unlock()
	if hasStatus && statusSub.Stop != nil {
		statusSub.Stop()
	}
	if hasAccess && accessSub.Stop != nil {
		accessSub.Stop()
	}
}
