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
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

type hostLinkChannel struct {
	routeID              string
	scopeID              string
	parentSink           frameSink
	parentPermissions    []string
	parentPrincipalID    string
	parentAccountID      string
	parentAccountLabel   string
	parentCredentialID   string
	parentAuthMethod     string
	parentClientType     string
	parentProvenDevice   *provenDeviceIdentity
	parentScope          *sessionAccessScope
	parentServesHostLink bool
	virtualSink          *hostChannelSink
	flowControl          bool
	flow                 *hostLinkChannelFlow
	// inbound owns this routed channel's session handlers for its lifetime.
	inbound *inboundSession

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
		if err := channel.flow.wait(entry, channel.done, ctx); err != nil {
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
	inbound := channel.inbound
	channel.mu.Unlock()
	server := channel.virtualSink.server
	if tunnel := server.tunnelSessionForSink(channel.virtualSink); tunnel != nil {
		tunnel.close(1002, "Expected binary tunnel frame")
		return
	}
	if admitted {
		if inbound == nil {
			return
		}
		inbound.handleTextFrame([]byte(data))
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
	sink := channel.virtualSink
	clientType := normalizeClientType(hello.ClientType)

	server.mu.Lock()
	channel.mu.Lock()
	if channel.closed {
		channel.mu.Unlock()
		server.mu.Unlock()
		return
	}
	permissions := clonePermissionList(channel.parentPermissions)
	ceiling := permissions
	if hello.SessionPermissions != nil {
		ceiling = intersectHostPermissions(channel.parentPermissions, hello.SessionPermissions)
	}
	credentialID := channel.parentCredentialID
	provenDevice := cloneProvenDevice(channel.parentProvenDevice)
	scope := cloneSessionAccessScope(channel.parentScope)
	principalID := channel.parentPrincipalID
	if principalID == "" {
		principalID = channel.parentAccountID
	}
	if principalID == "" {
		principalID = "owner"
	}
	var producer *producerIdentity
	if hello.Producer != nil && channel.parentServesHostLink {
		producer = &producerIdentity{ServerID: hello.Producer.ServerID, SourceID: hello.Producer.SourceID}
	}
	sourceID := computeHostSourceID(principalID, true, producer)
	viaSessionID := ""
	if meta := server.sinkClients[channel.parentSink]; meta != nil {
		viaSessionID = meta.SessionID
	}
	principal := newPrincipal(
		principalID, channel.parentAccountID, channel.parentAccountLabel, credentialID,
		channel.parentAuthMethod, ceiling, scope,
	).withPermissionCeiling(ceiling).withProvenDevice(provenDevice)
	sessionContext := newAdmittedSessionContext(principal)

	if server.connectionRegistry == nil {
		server.connectionRegistry = newConnectionRegistry()
	}
	if !server.connectionRegistry.register(sink, sessionContext) {
		server.connectionRegistry.update(sink, sessionContext)
	}
	inbound = server.openInboundSession(server.backgroundContext(), sink)
	if inbound == nil {
		channel.mu.Unlock()
		server.mu.Unlock()
		server.cleanupConnection(sink)
		_ = sink.Close(wsCloseServerShutdown, "Server shutting down")
		return
	}
	channel.admitted = true
	channel.inbound = inbound
	server.connections[sink] = true
	if server.sinkPermissions == nil {
		server.sinkPermissions = make(map[frameSink][]string)
	}
	server.sinkPermissions[sink] = clonePermissionList(ceiling)
	if server.sinkPermissionCeilings == nil {
		server.sinkPermissionCeilings = make(map[frameSink][]string)
	}
	server.sinkPermissionCeilings[sink] = clonePermissionList(ceiling)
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
	} else {
		delete(server.sinkAccountIDs, sink)
	}
	if server.sinkCredentialIDs == nil {
		server.sinkCredentialIDs = make(map[frameSink]string)
	}
	if credentialID != "" {
		server.sinkCredentialIDs[sink] = credentialID
	} else {
		delete(server.sinkCredentialIDs, sink)
	}
	if server.sinkProvenDevices == nil {
		server.sinkProvenDevices = make(map[frameSink]provenDeviceIdentity)
	}
	if provenDevice != nil {
		server.sinkProvenDevices[sink] = *provenDevice
	} else {
		delete(server.sinkProvenDevices, sink)
	}
	if server.sinkScopes == nil {
		server.sinkScopes = make(map[frameSink]*sessionAccessScope)
	}
	if scope != nil {
		server.sinkScopes[sink] = cloneSessionAccessScope(scope)
	} else {
		delete(server.sinkScopes, sink)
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
	provenPublicKey := ""
	if provenDevice != nil {
		provenPublicKey = provenDevice.PublicKeyB64
	}
	session := server.attachClientSessionLocked(sink, clientSessionAttachInput{
		ClientID:           hello.ClientID,
		ClientType:         clientType,
		AppVersion:         hello.AppVersion,
		ClientInfo:         hello.ClientInfo,
		AuthMethod:         channel.parentAuthMethod,
		PrincipalID:        principalID,
		AccountID:          channel.parentAccountID,
		AccountLabel:       channel.parentAccountLabel,
		CredentialID:       credentialID,
		ProvenPublicKeyB64: provenPublicKey,
		Permissions:        ceiling,
		Routed:             true,
		ViaSessionID:       viaSessionID,
		Transport:          "via",
	})
	session.Scope = cloneSessionAccessScope(scope)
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
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsLinkOpenRequest]("hosts.link.open.request", raw)
	requestID := ""
	if decodeErr == nil {
		requestID = req.RequestId
	}
	if decodeErr != nil || strings.TrimSpace(req.ChannelId) == "" || utf8.RuneCountInString(req.ChannelId) > 256 {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": requestID, "requestType": "hosts.link.open.request",
			"code": "invalid_message", "error": "Host channel requires channelId",
		})
		return
	}
	if s.sinkIsRouted(sink) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestId, "requestType": "hosts.link.open.request",
			"code": "unsupported_capability", "error": "Connected hosts support one hop",
		})
		return
	}
	requestSession := s.requestSessionContext(ctx, sink)
	requestPrincipal := requestSession.Principal()
	permissions := requestPrincipal.Authorization().List()
	parentScope := requestPrincipal.Scope()
	credentialID := requestPrincipal.CredentialID()
	provenDevice := requestPrincipal.ProvenDevice()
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
			"requestId": req.RequestId, "requestType": "hosts.link.open.request",
			"code": "resource_limit", "error": "Too many host channels",
		})
		return
	}
	accountID := requestPrincipal.AccountID()
	if accountID == "" {
		accountID = s.sinkAccountIDs[sink]
	}
	accountLabel := requestPrincipal.AccountLabel()
	principalID := requestPrincipal.ID()
	authMethod := requestPrincipal.AuthMethod()
	servesHostLink := s.sinkServesHostLink[sink]
	if credentialID == "" {
		credentialID = s.sinkCredentialIDs[sink]
	}
	if provenDevice == nil {
		if device, ok := s.sinkProvenDevices[sink]; ok {
			copied := device
			provenDevice = &copied
		}
	}
	clientType := "browser"
	if meta := s.sinkClients[sink]; meta != nil {
		if accountLabel == "" {
			accountLabel = meta.AccountLabel
		}
		if principalID == "" {
			principalID = meta.PrincipalID
		}
		if meta.ClientType != "" {
			clientType = meta.ClientType
		}
	}
	if authMethod == "" {
		authMethod = s.sinkAuthMethods[sink]
	}
	if authMethod == "" {
		authMethod = "unprotected"
	}
	routeID := newClientSubscriptionID()
	channel := &hostLinkChannel{
		routeID: routeID, scopeID: req.ChannelId, parentSink: sink,
		parentPermissions: permissions, parentPrincipalID: principalID, parentAccountID: accountID,
		parentAccountLabel: accountLabel, parentCredentialID: credentialID,
		parentAuthMethod: authMethod, parentScope: parentScope,
		parentProvenDevice: cloneProvenDevice(provenDevice),
		parentClientType:   clientType, parentServesHostLink: servesHostLink,
		flowControl: derefBool(req.FlowControl),
		done:        make(chan struct{}),
	}
	channel.virtualSink = &hostChannelSink{server: s, channel: channel}
	if derefBool(req.FlowControl) {
		channel.flow = newHostLinkChannelFlow(func(bytes int64) (func(), bool) {
			return s.reserveHostLinkShared(sink, bytes)
		})
	}
	if s.hostLinkChannels == nil {
		s.hostLinkChannels = make(map[string]*hostLinkChannel)
	}
	s.hostLinkChannels[routeID] = channel
	s.mu.Unlock()
	payload := map[string]any{"requestId": req.RequestId, "routeId": routeID}
	if derefBool(req.FlowControl) {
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
		inbound := channel.inbound
		channel.inbound = nil
		channel.mu.Unlock()
		if alreadyClosed {
			return
		}
		if inbound != nil {
			inbound.cancelSession()
		}
		close(channel.done)
		if channel.flow != nil {
			channel.flow.close()
		}
		code := "host_offline"
		switch statusCode {
		case websocket.StatusPolicyViolation, websocket.StatusCode(wsCloseAuthFailed):
			code = "permission_denied"
		case websocket.StatusMessageTooBig:
			code = "resource_limit"
		}
		if reason == "" {
			reason = "Host channel closed"
		}
		if channel.virtualSink != nil {
			s.teardownTunnelSessionsOnSinks([]frameSink{channel.virtualSink})
			s.revokeHostRoutesForSink(channel.virtualSink, code, reason)
			s.revokeHostLinkChannelsForSink(channel.virtualSink, reason)
			childSessionID := ""
			s.mu.Lock()
			if meta := s.sinkClients[channel.virtualSink]; meta != nil && len(meta.Sinks) <= 1 {
				childSessionID = meta.SessionID
			}
			s.mu.Unlock()
			if childSessionID != "" && s.networkTunnel != nil {
				s.networkTunnel.revokeSession(childSessionID)
			}
		}
		finish := func() {
			s.cleanupConnection(channel.virtualSink)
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
		}
		if inbound != nil {
			inbound.afterDrain(finish)
		} else {
			finish()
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

func (s *Server) handleHostsLinkAck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.HostsLinkAck]("hosts.link.ack.request", raw)
	if err != nil || req.RouteId == "" || req.Sequence == 0 {
		return
	}
	s.mu.Lock()
	channel := s.hostLinkChannels[req.RouteId]
	s.mu.Unlock()
	if channel == nil || channel.parentSink != sink || channel.flow == nil {
		return
	}
	channel.flow.acknowledge(uint64(req.Sequence))
}
