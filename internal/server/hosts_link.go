package server

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

type hostLinkChannel struct {
	routeID            string
	scopeID            string
	parentSink         frameSink
	parentPermissions  []string
	parentPrincipalID  string
	parentAccountID    string
	parentAccountLabel string
	parentAuthMethod   string
	parentClientType   string
	virtualSink        *hostChannelSink
	flowControl        bool
	flow               *hostLinkChannelFlow

	mu        sync.Mutex
	admitted  bool
	closed    bool
	closeOnce sync.Once
	done      chan struct{}
	writeTail chan struct{}
}

type hostChannelSink struct {
	server  *Server
	channel *hostLinkChannel
}

func marshalHostRouteTextFrame(routeID, text string) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type": "hosts.route.frame",
			"payload": map[string]any{
				"subscriptionId": routeID,
				"data":           text,
				"binary":         false,
			},
		},
	})
	if err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func (sink *hostChannelSink) SendText(ctx context.Context, text string) error {
	return sink.channel.sendText(ctx, text)
}

func (sink *hostChannelSink) SendBinary(ctx context.Context, data []byte) error {
	return sink.channel.sendBinary(ctx, data)
}

func (sink *hostChannelSink) Close(code websocket.StatusCode, reason string) error {
	sink.server.closeHostChannel(sink.channel, code, reason)
	return nil
}

func (channel *hostLinkChannel) sendText(ctx context.Context, text string) error {
	raw, err := marshalHostRouteTextFrame(channel.routeID, text)
	if err != nil {
		return &hostError{code: "handler_error", message: "Could not encode host channel frame"}
	}
	return channel.sendOutput(ctx, string(raw), raw, nil)
}

func (channel *hostLinkChannel) sendBinary(ctx context.Context, data []byte) error {
	frame, err := encodeHostRouteFrame(channel.routeID, data)
	if err != nil {
		channel.virtualSink.server.closeHostChannel(channel, websocket.StatusMessageTooBig, "Host channel output limit reached")
		return &hostError{code: "resource_limit", message: "Host channel output limit reached"}
	}
	return channel.sendOutput(ctx, "", nil, frame)
}

func (channel *hostLinkChannel) sendOutput(ctx context.Context, text string, textBytes []byte, binaryBytes []byte) error {
	channel.mu.Lock()
	closed := channel.closed
	channel.mu.Unlock()
	if closed {
		return newHostError("host_offline", "Host channel closed")
	}
	server := channel.virtualSink.server
	size := int64(len(binaryBytes))
	if binaryBytes == nil {
		size = int64(len(textBytes))
	}
	var entry *hostLinkFlowEntry
	if channel.flow != nil {
		reserved, flowErr := channel.flow.reserve(size)
		if flowErr != nil {
			if flowErr.code == "resource_limit" {
				server.closeHostChannel(channel, websocket.StatusMessageTooBig, "Host channel output limit reached")
			}
			return flowErr
		}
		entry = reserved
	}
	channel.mu.Lock()
	if channel.closed {
		channel.mu.Unlock()
		if entry != nil {
			channel.flow.cancel(entry)
		}
		return newHostError("host_offline", "Host channel closed")
	}
	previous := channel.writeTail
	turn := make(chan struct{})
	channel.writeTail = turn
	channel.mu.Unlock()
	turnOpen := true
	closeTurn := func() {
		if turnOpen {
			turnOpen = false
			close(turn)
		}
	}
	if previous != nil {
		select {
		case <-previous:
		case <-channel.done:
			closeTurn()
			if entry != nil {
				channel.flow.cancel(entry)
			}
			return newHostError("host_offline", "Host channel closed")
		}
	}
	releaseOutput, ok := server.reserveHostLinkOutput(channel.parentSink, size)
	if !ok {
		closeTurn()
		if entry != nil {
			channel.flow.cancel(entry)
		}
		server.closeHostChannel(channel, websocket.StatusMessageTooBig, "Host channel output limit reached")
		return newHostError("resource_limit", "Host channel output limit reached")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	var writeErr error
	if binaryBytes != nil {
		writeErr = channel.parentSink.SendBinary(sendCtx, binaryBytes)
	} else {
		writeErr = channel.parentSink.SendText(sendCtx, text)
	}
	cancel()
	releaseOutput()
	closeTurn()
	if writeErr != nil {
		if entry != nil {
			channel.flow.cancel(entry)
		}
		server.closeHostChannel(channel, websocket.StatusNormalClosure, "Host channel closed")
		return writeErr
	}
	if entry != nil {
		if err := channel.flow.wait(entry, channel.done); err != nil {
			return err
		}
	}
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
	server := channel.virtualSink.server
	if tunnel := server.tunnelSessionForSink(channel.virtualSink); tunnel != nil {
		tunnel.close(1002, "Expected binary tunnel frame")
		return
	}
	if admitted {
		server.handleTextFrame(ctx, channel.virtualSink, []byte(data))
		return
	}
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(data), &probe) == nil && probe.Type == "tunnel_hello" {
		server.handleTunnelHelloForChannel(ctx, channel, json.RawMessage(data))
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
	sink := channel.virtualSink
	clientType := normalizeClientType(hello.ClientType)
	viaSessionID := server.parentSessionID(channel.parentSink)
	principalID := channel.parentPrincipalID
	if principalID == "" {
		principalID = channel.parentAccountID
	}
	if principalID == "" {
		principalID = "owner"
	}
	var producer *producerIdentity
	if hello.Producer != nil {
		producer = &producerIdentity{ServerID: hello.Producer.ServerID, SourceID: hello.Producer.SourceID}
	}
	sourceID := computeHostSourceID(principalID, true, producer)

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
	if server.sinkSourceIDs == nil {
		server.sinkSourceIDs = make(map[frameSink]string)
	}
	server.sinkSourceIDs[sink] = sourceID
	if producer != nil {
		if server.sinkProducers == nil {
			server.sinkProducers = make(map[frameSink]producerIdentity)
		}
		server.sinkProducers[sink] = *producer
	} else {
		delete(server.sinkProducers, sink)
	}
	if server.sinkClients == nil {
		server.sinkClients = make(map[frameSink]*connectedClientSession)
	}
	meta := &connectedClientSession{
		SessionID: newClientSessionID(), ClientID: hello.ClientID, ClientType: clientType,
		AppVersion: hello.AppVersion, AuthMethod: channel.parentAuthMethod,
		PrincipalID: principalID, ConnectedAt: time.Now().UTC().Format(time.RFC3339Nano),
		AccountID: channel.parentAccountID, AccountLabel: channel.parentAccountLabel,
		Routed: true, ViaSessionID: viaSessionID,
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
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.ChannelID) == "" || utf8.RuneCountInString(req.ChannelID) > 256 {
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
	channelCount := 0
	for _, candidate := range s.hostLinkChannels {
		if candidate.parentSink == sink {
			channelCount++
		}
	}
	if channelCount >= 128 {
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "hosts.link.open.request",
			"code": "resource_limit", "error": "Too many host channels",
		})
		return
	}
	accountID := s.sinkAccountIDs[sink]
	accountLabel := ""
	principalID := ""
	if meta := s.sinkClients[sink]; meta != nil {
		accountLabel = meta.AccountLabel
		principalID = meta.PrincipalID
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
		parentPermissions: permissions, parentPrincipalID: principalID, parentAccountID: accountID,
		parentAccountLabel: accountLabel, parentAuthMethod: authMethod,
		parentClientType: clientType, flowControl: req.FlowControl,
		done: make(chan struct{}),
	}
	channel.virtualSink = &hostChannelSink{server: s, channel: channel}
	if req.FlowControl {
		channel.flow = newHostLinkChannelFlow(func(bytes int64) (func(), bool) {
			return s.reserveHostLinkShared(sink, bytes)
		})
	}
	if s.hostLinkChannels == nil {
		s.hostLinkChannels = make(map[string]*hostLinkChannel)
	}
	s.hostLinkChannels[routeID] = channel
	s.mu.Unlock()
	payload := map[string]any{"requestId": req.RequestID, "routeId": routeID}
	if req.FlowControl {
		payload["flowControl"] = true
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.link.open.response", payload)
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
	s.closeHostChannelWithNotify(channel, statusCode, reason, true)
}

func (s *Server) closeHostChannelWithNotify(channel *hostLinkChannel, statusCode websocket.StatusCode, reason string, notifyParent bool) {
	if channel == nil {
		return
	}
	channel.closeOnce.Do(func() {
		channel.mu.Lock()
		alreadyClosed := channel.closed
		channel.closed = true
		channel.mu.Unlock()
		if alreadyClosed {
			return
		}
		close(channel.done)
		if channel.flow != nil {
			channel.flow.close()
		}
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
		s.cleanupVirtualHostSink(channel.virtualSink)
		s.mu.Lock()
		if s.hostLinkChannels[channel.routeID] == channel {
			delete(s.hostLinkChannels, channel.routeID)
		}
		s.mu.Unlock()
		if notifyParent && channel.parentSink != nil {
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, channel.parentSink, "hosts.route.closed", map[string]any{
				"subscriptionId": channel.routeID, "code": code, "message": reason,
			})
		}
	})
}

func (s *Server) closeHostLinkChannelsForSink(parent frameSink) {
	if s == nil {
		return
	}
	s.mu.Lock()
	var channels []*hostLinkChannel
	for _, channel := range s.hostLinkChannels {
		if channel.parentSink == parent {
			channels = append(channels, channel)
		}
	}
	s.mu.Unlock()
	for _, channel := range channels {
		s.closeHostChannelWithNotify(channel, websocket.StatusNormalClosure, "Host link closed", false)
	}
}

func (s *Server) cleanupVirtualHostSink(sink frameSink) {
	if sink == nil {
		return
	}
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
	delete(s.sinkProducers, sink)
	delete(s.sinkSourceIDs, sink)
	delete(s.sinkPermissionCeilings, sink)
	tunnelSession := s.tunnelSessions[sink]
	delete(s.tunnelSessions, sink)
	routes := []*serverHostRoute{}
	for id, route := range s.hostRoutes {
		if route.sink == sink {
			delete(s.hostRoutes, id)
			routes = append(routes, route)
		}
	}
	s.mu.Unlock()
	if tunnelSession != nil {
		tunnelSession.teardown()
	}
	for _, route := range routes {
		route.close()
	}
	s.notifyConnectedClientsChanged()
}

func (s *Server) handleHostsLinkAck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RouteID  string `json:"routeId"`
		Sequence uint64 `json:"sequence"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.RouteID == "" || req.Sequence == 0 {
		return
	}
	s.mu.Lock()
	channel := s.hostLinkChannels[req.RouteID]
	s.mu.Unlock()
	if channel == nil || channel.parentSink != sink || channel.flow == nil {
		return
	}
	channel.flow.acknowledge(req.Sequence)
}
