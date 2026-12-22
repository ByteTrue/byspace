package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

type hostLinkChannel struct {
	routeID            string
	scopeID            string
	parentSink         frameSink
	parentPermissions  []string
	parentAccountID    string
	parentAccountLabel string
	parentAuthMethod   string
	parentClientType   string
	virtualSink        *hostChannelSink

	mu        sync.Mutex
	admitted  bool
	closed    bool
	closeOnce sync.Once
}

type hostChannelSink struct {
	server  *Server
	channel *hostLinkChannel
}

func (sink *hostChannelSink) SendText(ctx context.Context, text string) error {
	channel := sink.channel
	if channel.isClosed() {
		return &hostError{code: "host_offline", message: "Host channel closed"}
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return sink.server.sendSessionMsg(sendCtx, channel.parentSink, "hosts.route.frame", map[string]any{
		"subscriptionId": channel.routeID, "data": text, "binary": false,
	})
}

func (sink *hostChannelSink) SendBinary(ctx context.Context, data []byte) error {
	channel := sink.channel
	if channel.isClosed() {
		return &hostError{code: "host_offline", message: "Host channel closed"}
	}
	frame, err := encodeHostRouteFrame(channel.routeID, data)
	if err != nil {
		return &hostError{code: "resource_limit", message: "Host channel output limit reached"}
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := channel.parentSink.SendBinary(sendCtx, frame); err != nil {
		sink.server.closeHostChannel(channel, websocket.StatusMessageTooBig, "Host channel output limit reached")
		return err
	}
	return nil
}

func (sink *hostChannelSink) Close(code websocket.StatusCode, reason string) error {
	sink.server.closeHostChannel(sink.channel, code, reason)
	return nil
}

func (channel *hostLinkChannel) isClosed() bool {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	return channel.closed
}

func (channel *hostLinkChannel) handleFrame(ctx context.Context, data string) {
	channel.mu.Lock()
	if channel.closed {
		channel.mu.Unlock()
		return
	}
	admitted := channel.admitted
	channel.mu.Unlock()
	if admitted {
		channel.virtualSink.server.handleTextFrame(ctx, channel.virtualSink, []byte(data))
		return
	}

	var hello helloEnvelope
	if err := json.Unmarshal([]byte(data), &hello); err != nil || hello.Type != "hello" {
		channel.virtualSink.Close(websocket.StatusPolicyViolation, "Expected hello")
		return
	}
	if hello.ProtocolVersion != WSProtocolVersion || strings.TrimSpace(hello.ClientID) == "" {
		channel.virtualSink.Close(websocket.StatusPolicyViolation, "Invalid hello")
		return
	}
	ceiling := append([]string(nil), channel.parentPermissions...)
	if hello.SessionPermissions != nil {
		ceiling = intersectHostPermissions(channel.parentPermissions, hello.SessionPermissions)
	}
	server := channel.virtualSink.server
	sink := channel.virtualSink
	clientType := normalizeClientType(hello.ClientType)
	viaSessionID := server.parentSessionID(channel.parentSink)

	server.mu.Lock()
	channel.mu.Lock()
	if channel.closed {
		channel.mu.Unlock()
		server.mu.Unlock()
		return
	}
	channel.admitted = true
	server.connections[sink] = true
	if server.sinkPermissions == nil {
		server.sinkPermissions = make(map[frameSink][]string)
	}
	server.sinkPermissions[sink] = ceiling
	if server.sinkAuthMethods == nil {
		server.sinkAuthMethods = make(map[frameSink]string)
	}
	server.sinkAuthMethods[sink] = channel.parentAuthMethod
	if server.sinkTransports == nil {
		server.sinkTransports = make(map[frameSink]string)
	}
	server.sinkTransports[sink] = "via"
	if server.sinkAccountIDs == nil {
		server.sinkAccountIDs = make(map[frameSink]string)
	}
	if channel.parentAccountID != "" {
		server.sinkAccountIDs[sink] = channel.parentAccountID
	}
	if server.sinkRouted == nil {
		server.sinkRouted = make(map[frameSink]bool)
	}
	server.sinkRouted[sink] = true
	if server.sinkClients == nil {
		server.sinkClients = make(map[frameSink]*connectedClientSession)
	}
	meta := &connectedClientSession{
		SessionID: newClientSessionID(), ClientID: hello.ClientID, ClientType: clientType,
		AppVersion: hello.AppVersion, AuthMethod: channel.parentAuthMethod,
		PrincipalID: channel.parentAccountID, ConnectedAt: time.Now().UTC().Format(time.RFC3339Nano),
		AccountID: channel.parentAccountID, AccountLabel: channel.parentAccountLabel,
		Routed: true, ViaSessionID: viaSessionID,
	}
	if channel.parentAccountID == "" {
		meta.PrincipalID = "owner"
	}
	if hello.ClientInfo != nil {
		meta.Name = hello.ClientInfo.Name
		meta.Platform = hello.ClientInfo.Platform
		meta.AppKind = hello.ClientInfo.AppKind
		meta.OSName = hello.ClientInfo.OSName
		meta.OSVersion = hello.ClientInfo.OSVersion
		meta.DeviceModel = hello.ClientInfo.DeviceModel
		meta.BrowserName = hello.ClientInfo.BrowserName
	}
	server.sinkClients[sink] = meta
	channel.mu.Unlock()
	server.mu.Unlock()
	server.notifyConnectedClientsChanged()
	_ = server.sendSessionMsg(context.Background(), sink, "status", server.buildServerInfoPayloadForSink(sink))
}

func intersectHostPermissions(parent, ceiling []string) []string {
	parentSet := map[string]bool{}
	for _, permission := range parent {
		parentSet[permission] = true
	}
	allowed := map[string]bool{}
	for _, permission := range ceiling {
		if parentSet[permission] && authz.IsDaemonPermission(permission) {
			allowed[permission] = true
		}
	}
	out := make([]string, 0, len(allowed))
	for _, permission := range authz.DaemonPermissions {
		if allowed[permission] {
			out = append(out, permission)
		}
	}
	return out
}

func (s *Server) handleHostsLinkOpen(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		ChannelID   string `json:"channelId"`
		FlowControl bool   `json:"flowControl"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.ChannelID) == "" {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "hosts.link.open.request",
			"code": "invalid_message", "error": "Host channel requires channelId",
		})
		return
	}
	if s.sinkIsRouted(sink) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "hosts.link.open.request",
			"code": "unsupported_capability", "error": "Connected hosts support one hop",
		})
		return
	}
	permissions := s.authorizationForSink(sink).List()
	s.mu.Lock()
	if len(s.hostLinkChannels) >= 128 {
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "hosts.link.open.request",
			"code": "resource_limit", "error": "Too many host channels",
		})
		return
	}
	_ = req.FlowControl
	accountID := s.sinkAccountIDs[sink]
	accountLabel := ""
	if meta := s.sinkClients[sink]; meta != nil {
		accountLabel = meta.AccountLabel
	}
	authMethod := s.sinkAuthMethods[sink]
	if authMethod == "" {
		authMethod = "unprotected"
	}
	clientType := "browser"
	if meta := s.sinkClients[sink]; meta != nil && meta.ClientType != "" {
		clientType = meta.ClientType
	}
	routeID := newClientSubscriptionID()
	channel := &hostLinkChannel{
		routeID: routeID, scopeID: req.ChannelID, parentSink: sink,
		parentPermissions: permissions, parentAccountID: accountID,
		parentAccountLabel: accountLabel, parentAuthMethod: authMethod,
		parentClientType: clientType,
	}
	channel.virtualSink = &hostChannelSink{server: s, channel: channel}
	if s.hostLinkChannels == nil {
		s.hostLinkChannels = make(map[string]*hostLinkChannel)
	}
	s.hostLinkChannels[routeID] = channel
	s.mu.Unlock()
	_ = s.sendSessionMsg(ctx, sink, "hosts.link.open.response", map[string]any{
		"requestId": req.RequestID, "routeId": routeID,
	})
}

func (s *Server) parentSessionID(parent frameSink) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if meta := s.sinkClients[parent]; meta != nil {
		return meta.SessionID
	}
	return ""
}

func (s *Server) closeHostChannel(channel *hostLinkChannel, statusCode websocket.StatusCode, reason string) {
	channel.closeOnce.Do(func() {
		channel.mu.Lock()
		channel.closed = true
		admitted := channel.admitted
		channel.mu.Unlock()
		s.mu.Lock()
		if s.hostLinkChannels[channel.routeID] == channel {
			delete(s.hostLinkChannels, channel.routeID)
		}
		s.mu.Unlock()
		code := "host_offline"
		switch statusCode {
		case websocket.StatusPolicyViolation:
			code = "permission_denied"
		case websocket.StatusMessageTooBig:
			code = "resource_limit"
		}
		if reason == "" {
			reason = "Host channel closed"
		}
		if admitted {
			s.cleanupVirtualHostSink(channel.virtualSink)
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.sendSessionMsg(sendCtx, channel.parentSink, "hosts.route.closed", map[string]any{
			"subscriptionId": channel.routeID, "code": code, "message": reason,
		})
	})
}

func (s *Server) closeHostLinkChannelsForSink(parent frameSink) {
	if s == nil {
		return
	}
	s.mu.Lock()
	var channels []*hostLinkChannel
	for id, channel := range s.hostLinkChannels {
		if channel.parentSink == parent {
			channels = append(channels, channel)
			delete(s.hostLinkChannels, id)
		}
	}
	s.mu.Unlock()
	for _, channel := range channels {
		channel.mu.Lock()
		closed := channel.closed
		channel.closed = true
		admitted := channel.admitted
		channel.mu.Unlock()
		if closed {
			continue
		}
		if admitted {
			s.cleanupVirtualHostSink(channel.virtualSink)
		}
	}
}

func (s *Server) cleanupVirtualHostSink(sink frameSink) {
	s.mu.Lock()
	delete(s.connections, sink)
	delete(s.sinkClients, sink)
	delete(s.clientSubscriptions, sink)
	delete(s.accessSubscriptions, sink)
	delete(s.sinkScopes, sink)
	delete(s.sinkPermissions, sink)
	delete(s.sinkAuthMethods, sink)
	delete(s.sinkAgentIDs, sink)
	delete(s.sinkAccountIDs, sink)
	delete(s.sinkCredentialIDs, sink)
	delete(s.sinkProvenDevices, sink)
	delete(s.timelineViews, sink)
	delete(s.connectionPresence, sink)
	delete(s.sinkRouted, sink)
	delete(s.sinkServesHostLink, sink)
	delete(s.hostsSubscriptions, sink)
	delete(s.sinkTransports, sink)
	delete(s.sinkRemoteIPs, sink)
	routes := []*serverHostRoute{}
	for id, route := range s.hostRoutes {
		if route.sink == sink {
			delete(s.hostRoutes, id)
			routes = append(routes, route)
		}
	}
	s.mu.Unlock()
	for _, route := range routes {
		route.close()
	}
	s.notifyConnectedClientsChanged()
}

func (s *Server) handleHostsLinkAck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RouteID  string `json:"routeId"`
		Sequence int    `json:"sequence"`
	}
	_ = json.Unmarshal(raw, &req)
	_ = req.RouteID
	_ = req.Sequence
	_ = ctx
	_ = sink
}
