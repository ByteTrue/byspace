package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
)

// connectedClientSession is the admitted client metadata for one WebSocket session.
type connectedClientSession struct {
	SessionID   string
	ClientID    string
	ClientType  string
	AppVersion  string
	AuthMethod  string
	PrincipalID string
	ConnectedAt string

	Name        string
	Platform    string
	AppKind     string
	OSName      string
	OSVersion   string
	DeviceModel string
	BrowserName string

	AccountID      string
	AccountLabel   string
	CredentialID   string
	ViaSessionID   string
	ServesHostLink bool
	Routed         bool
}

type daemonClientsSubscription struct {
	subscriptionID  string
	includeInternal bool
}

func newClientSessionID() string {
	return "sess_" + randomHex(12)
}

func newClientSubscriptionID() string {
	return "sub_" + randomHex(12)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func (s *Server) setSinkTransport(sink frameSink, transport, remoteIP, localEndpoint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinkTransports == nil {
		s.sinkTransports = make(map[frameSink]string)
	}
	s.sinkTransports[sink] = transport
	if remoteIP != "" {
		if s.sinkRemoteIPs == nil {
			s.sinkRemoteIPs = make(map[frameSink]string)
		}
		s.sinkRemoteIPs[sink] = remoteIP
	}
	if localEndpoint != "" {
		if s.sinkLocalEndpoints == nil {
			s.sinkLocalEndpoints = make(map[frameSink]string)
		}
		s.sinkLocalEndpoints[sink] = localEndpoint
	}
}

func normalizeClientType(value string) string {
	switch strings.TrimSpace(value) {
	case "mobile", "browser", "cli", "mcp", "hub":
		return strings.TrimSpace(value)
	default:
		return "browser"
	}
}

// connectedClientSummaries returns the live admitted sessions visible to caller. The current
// session is computed per recipient because each client sees itself as the current session.
func (s *Server) connectedClientSummaries(caller frameSink, includeInternal bool) []map[string]any {
	s.mu.Lock()
	type entry struct {
		sink      frameSink
		meta      connectedClientSession
		transport string
		remoteIP  string
		perms     []string
	}
	entries := make([]entry, 0, len(s.sinkClients))
	for sink, meta := range s.sinkClients {
		if meta == nil || !s.connections[sink] {
			continue
		}
		if !includeInternal && meta.AuthMethod == "agent_credential" {
			continue
		}
		perms := authz.OwnerPermissions()
		if stored, ok := s.sinkPermissions[sink]; ok {
			perms = append([]string(nil), stored...)
		}
		transport := s.sinkTransports[sink]
		if transport == "" {
			transport = "direct"
		}
		entries = append(entries, entry{
			sink:      sink,
			meta:      *meta,
			transport: transport,
			remoteIP:  s.sinkRemoteIPs[sink],
			perms:     perms,
		})
	}
	s.mu.Unlock()

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].meta.ConnectedAt != entries[j].meta.ConnectedAt {
			return entries[i].meta.ConnectedAt < entries[j].meta.ConnectedAt
		}
		return entries[i].meta.SessionID < entries[j].meta.SessionID
	})

	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		meta := entry.meta
		var appVersion any
		if strings.TrimSpace(meta.AppVersion) != "" {
			appVersion = meta.AppVersion
		}
		var name any
		if strings.TrimSpace(meta.Name) != "" {
			name = meta.Name
		}
		var platform any
		if strings.TrimSpace(meta.Platform) != "" {
			platform = meta.Platform
		}
		row := map[string]any{
			"sessionId":        meta.SessionID,
			"deviceKey":        "client:" + meta.PrincipalID + ":" + meta.ClientID,
			"principalId":      meta.PrincipalID,
			"isCurrentSession": entry.sink == caller,
			"name":             name,
			"platform":         platform,
			"clientType":       meta.ClientType,
			"appVersion":       appVersion,
			"transport":        entry.transport,
			"authMethod":       meta.AuthMethod,
			"permissions":      entry.perms,
			"connectedAt":      meta.ConnectedAt,
			"socketCount":      1,
			"servesHostLink":   meta.ServesHostLink,
		}
		if strings.TrimSpace(meta.AppKind) != "" {
			row["appKind"] = meta.AppKind
		}
		if strings.TrimSpace(meta.OSName) != "" {
			row["osName"] = meta.OSName
		}
		if strings.TrimSpace(meta.OSVersion) != "" {
			row["osVersion"] = meta.OSVersion
		}
		if strings.TrimSpace(meta.DeviceModel) != "" {
			row["deviceModel"] = meta.DeviceModel
		}
		if strings.TrimSpace(meta.BrowserName) != "" {
			row["browserName"] = meta.BrowserName
		}
		if meta.AccountID != "" {
			row["accountId"] = meta.AccountID
		}
		if meta.AccountLabel != "" {
			row["accountLabel"] = meta.AccountLabel
		}
		if meta.CredentialID != "" {
			row["credentialId"] = meta.CredentialID
		}
		if meta.ViaSessionID != "" {
			row["viaSessionId"] = meta.ViaSessionID
		}
		if entry.remoteIP != "" {
			row["remoteIp"] = entry.remoteIP
			if entry.transport == "relay" {
				row["ipSource"] = "relay"
			} else {
				row["ipSource"] = "direct"
			}
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) notifyConnectedClientsChanged() {
	s.mu.Lock()
	observers := make(map[frameSink]daemonClientsSubscription, len(s.clientSubscriptions))
	for sink, subscription := range s.clientSubscriptions {
		if s.connections[sink] && subscription.subscriptionID != "" {
			observers[sink] = subscription
		}
	}
	s.mu.Unlock()
	if len(observers) == 0 {
		return
	}
	for sink, subscription := range observers {
		sink, subscription := sink, subscription
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "daemon.clients.changed", map[string]any{
				"subscriptionId": subscription.subscriptionID,
				"sessions":       s.connectedClientSummaries(sink, subscription.includeInternal),
			})
		}()
	}
}

func (s *Server) handleDaemonClientsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID       string `json:"requestId"`
		Observe         bool   `json:"observe"`
		IncludeInternal bool   `json:"includeInternal"`
	}
	_ = json.Unmarshal(raw, &req)
	payload := map[string]any{
		"requestId": req.RequestID,
		"sessions":  s.connectedClientSummaries(sink, req.IncludeInternal),
	}
	if req.Observe {
		subscriptionID := newClientSubscriptionID()
		s.mu.Lock()
		if s.connections[sink] {
			if s.clientSubscriptions == nil {
				s.clientSubscriptions = make(map[frameSink]daemonClientsSubscription)
			}
			s.clientSubscriptions[sink] = daemonClientsSubscription{
				subscriptionID:  subscriptionID,
				includeInternal: req.IncludeInternal,
			}
		} else {
			subscriptionID = ""
		}
		s.mu.Unlock()
		if subscriptionID != "" {
			payload["subscriptionId"] = subscriptionID
		}
	} else {
		s.mu.Lock()
		delete(s.clientSubscriptions, sink)
		s.mu.Unlock()
	}
	_ = s.sendSessionMsg(ctx, sink, "daemon.clients.list.response", payload)
}

func (s *Server) sendDaemonPasswordRPCError(ctx context.Context, sink frameSink, requestID, message, code string) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId":   requestID,
		"requestType": "daemon.auth.password.set.request",
		"error":       message,
		"code":        code,
	})
}

func (s *Server) handleDaemonAuthPasswordSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID       string  `json:"requestId"`
		Password        *string `json:"password"`
		CurrentPassword string  `json:"currentPassword"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Invalid password request", "handler_error")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Invalid password request", "handler_error")
		return
	}
	if _, present := fields["password"]; !present {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "password is required", daemonPasswordErrInvalidPassword)
		return
	}
	authorization := s.authorizationForSink(sink)
	if !authorization.Has("daemon.manage") || !authorization.Has("access.manage") {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Permission denied", "access_denied")
		return
	}
	if s.passwords == nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Daemon password management is unavailable", "handler_error")
		return
	}
	if s.passwords.managedByEnv {
		s.sendDaemonPasswordRPCError(
			ctx, sink, req.RequestID,
			"Daemon password is controlled by BYSPACE_PASSWORD",
			daemonPasswordErrManagedByEnv,
		)
		return
	}
	if req.Password == nil {
		if lanOpen(s.listenIntent(s.store.PersistedListenAddr())) {
			s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "turn LAN access off before clearing the password", "handler_error")
			return
		}
		s.mu.Lock()
		relayOverride := s.relayOverride
		s.mu.Unlock()
		if relayOverride != "" || relayConfigFromStore(s.store.LoadDaemonConfig()).Enabled {
			s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "turn the relay off before clearing the password", "handler_error")
			return
		}
	}

	result, err := s.passwords.setPassword(setDaemonPasswordInput{
		Password:          req.Password,
		CurrentPassword:   req.CurrentPassword,
		IsLocalCredential: s.sinkAuthMethodOf(sink) == "local_credential",
	})
	if err != nil {
		if passwordErr, ok := err.(*daemonPasswordError); ok {
			s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, passwordErr.Error(), passwordErr.Code())
			return
		}
		slog.Error("daemon password update failed", "errorName", "PasswordPersistError")
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, err.Error(), "handler_error")
		return
	}

	disconnectedCount := 0
	if result.Changed && result.PasswordConfigured {
		closeReason := "Password required"
		if result.PreviousConfigured {
			closeReason = "Incorrect password"
		}
		disconnectedCount = s.evictPasswordSessions(sink, closeReason)
	}
	if result.Changed {
		if result.PasswordConfigured && s.networkTunnel != nil {
			sessionID := s.clientSessionID(sink)
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: false, exceptSessionID: sessionID})
		}
		s.recordPasswordConfigSnapshot()
		enrolled := false
		if s.access != nil && s.access.recordPasswordLogin() {
			s.notifyAccessAccountsChanged()
		}
		if result.PasswordConfigured && s.access != nil {
			if device, ok := s.sinkProvenDeviceOf(sink); ok {
				if summary, err := s.access.enrollPasswordDevice("ed25519", device.PublicKeyB64, device.Label, device.ClientType); err == nil {
					if credentialID, _ := summary["id"].(string); credentialID != "" {
						s.adoptSinkCredential(sink, credentialID)
					}
					enrolled = true
				}
			}
		}
		if enrolled {
			s.notifyAccessAccountsChanged()
		}
		s.ApplyRelayConfig(context.Background())
		s.broadcastServerInfoToAdmitted()
	}
	s.notifyConnectedClientsChanged()
	_ = s.sendSessionMsg(ctx, sink, "daemon.auth.password.set.response", map[string]any{
		"requestId":                req.RequestID,
		"passwordConfigured":       result.PasswordConfigured,
		"disconnectedSessionCount": disconnectedCount,
	})
}

// evictPasswordSessions closes every admitted session whose credential the new password
// invalidates. The caller, local-machine credentials and agent credentials stay connected.
func (s *Server) evictPasswordSessions(exceptSink frameSink, closeReason string) int {
	s.mu.Lock()
	var targets []frameSink
	for sink, admitted := range s.connections {
		if !admitted || sink == exceptSink {
			continue
		}
		switch s.sinkAuthMethods[sink] {
		case "local_credential", "agent_credential":
			continue
		}
		targets = append(targets, sink)
		delete(s.connections, sink)
		delete(s.sinkClients, sink)
		delete(s.clientSubscriptions, sink)
		delete(s.sinkPermissions, sink)
		delete(s.sinkAuthMethods, sink)
		delete(s.sinkAgentIDs, sink)
		delete(s.accessSubscriptions, sink)
		delete(s.sinkScopes, sink)
		delete(s.sinkAccountIDs, sink)
		delete(s.sinkCredentialIDs, sink)
		delete(s.sinkProvenDevices, sink)
		delete(s.timelineViews, sink)
		delete(s.connectionPresence, sink)
	}
	s.mu.Unlock()
	for _, sink := range targets {
		s.relayAuthForget(sink)
		go func(sk frameSink) { _ = sk.Close(wsCloseAuthFailed, closeReason) }(sink)
	}
	return len(targets)
}

func (s *Server) recordPasswordConfigSnapshot() {
	if s.store == nil {
		return
	}
	snapshot := s.daemonConfigSnapshot()
	s.mu.Lock()
	s.lastConfigSnapshot = snapshot
	s.mu.Unlock()
}

func (s *Server) broadcastServerInfoToAdmitted() {
	s.mu.Lock()
	sinks := make([]frameSink, 0, len(s.connections))
	for sink, admitted := range s.connections {
		if admitted {
			sinks = append(sinks, sink)
		}
	}
	s.mu.Unlock()
	for _, sink := range sinks {
		sink := sink
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "status", s.buildServerInfoPayloadForSink(sink))
		}()
	}
}
