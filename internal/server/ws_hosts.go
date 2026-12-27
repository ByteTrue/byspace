package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/coder/websocket"
)

type serverHostRoute struct {
	sink     frameSink
	routeID  string
	scopeID  string
	signal   chan struct{}
	closeOne sync.Once

	mu           sync.Mutex
	handle       *hostLinkOutboundRoute
	closed       bool
	closeCode    string
	closeMessage string
}

func (route *serverHostRoute) setHandle(handle *hostLinkOutboundRoute) bool {
	route.mu.Lock()
	defer route.mu.Unlock()
	if route.closed {
		return false
	}
	route.handle = handle
	return true
}

func (route *serverHostRoute) sendFrame(data string) error {
	route.mu.Lock()
	handle := route.handle
	closed := route.closed
	route.mu.Unlock()
	if closed || handle == nil {
		return &hostError{code: "host_offline", message: "Host is connecting"}
	}
	return handle.send(data)
}

func (route *serverHostRoute) sendBinaryFrame(data []byte) error {
	route.mu.Lock()
	handle := route.handle
	closed := route.closed
	route.mu.Unlock()
	if closed || handle == nil {
		return &hostError{code: "host_offline", message: "Host is connecting"}
	}
	return handle.sendBinary(data)
}

func (route *serverHostRoute) close() {
	route.mu.Lock()
	if route.closed {
		route.mu.Unlock()
		return
	}
	route.closed = true
	handle := route.handle
	route.mu.Unlock()
	route.closeOne.Do(func() { close(route.signal) })
	if handle != nil {
		handle.closeLocal()
	}
}

func (route *serverHostRoute) closeWith(code, message string) {
	route.mu.Lock()
	if route.closed {
		route.mu.Unlock()
		return
	}
	route.closed = true
	route.closeCode = code
	route.closeMessage = message
	handle := route.handle
	route.mu.Unlock()
	route.closeOne.Do(func() { close(route.signal) })
	if handle != nil {
		handle.closeWith(code, message)
	}
}

func (route *serverHostRoute) closeReason() (string, string) {
	route.mu.Lock()
	defer route.mu.Unlock()
	if route.closeCode != "" {
		return route.closeCode, route.closeMessage
	}
	return "host_offline", "Origin session closed or its authority changed"
}

func (s *Server) hostActorForRequest(ctx context.Context, sink frameSink) hostActor {
	sourceID := s.sinkSourceIDOf(sink)
	if sourceID == "" {
		sourceID = "owner"
	}
	permissions := s.authorizationForRequest(ctx, sink)
	return hostActor{SourceID: sourceID, ManageSources: permissions.Has("access.manage")}
}

func (s *Server) sendHostRPCError(ctx context.Context, sink frameSink, requestID, requestType string, err *hostError) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType,
		"error": err.message, "code": err.code,
	})
}

func (s *Server) notifyHostsChanged() {
	s.mu.Lock()
	observers := make(map[frameSink]string, len(s.hostsSubscriptions))
	for sink, subID := range s.hostsSubscriptions {
		if s.connections[sink] && subID != "" {
			observers[sink] = subID
		}
	}
	s.mu.Unlock()
	if len(observers) == 0 || s.connectedHosts == nil {
		return
	}
	directory := s.connectedHosts.list()
	for sink, subID := range observers {
		sink, subID := sink, subID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(ctx, sink, "hosts.changed", map[string]any{
				"subscriptionId": subID, "directory": directory,
			})
		}()
	}
}

func (s *Server) handleHostsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsListRequest]("hosts.list.request", raw)
	if decodeErr != nil {
		return
	}
	directory, err := s.queries().hostsDirectory()
	if err != nil {
		hostErr, _ := err.(*hostError)
		if hostErr == nil {
			hostErr = newHostError("host_error", err.Error())
		}
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.list.request", hostErr)
		return
	}
	payload := map[string]any{"requestId": req.RequestId, "directory": directory}
	if derefBool(req.Observe) {
		subID := newClientSubscriptionID()
		s.mu.Lock()
		if s.connections[sink] {
			if s.hostsSubscriptions == nil {
				s.hostsSubscriptions = make(map[frameSink]string)
			}
			s.hostsSubscriptions[sink] = subID
			payload["subscriptionId"] = subID
		}
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		delete(s.hostsSubscriptions, sink)
		s.mu.Unlock()
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.list.response", payload)
}

func (s *Server) handleHostsAdd(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsAddRequest]("hosts.add.request", raw)
	if decodeErr != nil {
		code := "invalid_input"
		message := "Invalid host add request"
		if protocolValidationHasField(decodeErr, "connection") {
			code = "invalid_connection"
			message = invalidHostConnection().Error()
		}
		s.sendHostRPCError(ctx, sink, "", "hosts.add.request", newHostError(code, message))
		return
	}
	if req.Input.SourceKey != nil && strings.TrimSpace(*req.Input.SourceKey) == "" {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.add.request", newHostError("invalid_input", "Host source key is invalid"))
		return
	}
	input := hostAddInput{
		Connection: req.Input.Connection,
		Label:      req.Input.Label,
		SourceKey:  req.Input.SourceKey,
	}
	if req.Input.Metadata != nil {
		input.Metadata = *req.Input.Metadata
	}
	if s.connectedHosts == nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.add.request", newHostError("host_error", "Connected hosts are unavailable"))
		return
	}
	host, hostErr := s.connectedHosts.add(input, s.hostActorForRequest(ctx, sink))
	if hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.add.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.add.response", map[string]any{
		"requestId": req.RequestId, "host": host,
	})
}

func (s *Server) handleHostsUpdate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsUpdateRequest]("hosts.update.request", raw)
	if decodeErr != nil {
		code := "invalid_input"
		message := "Invalid host update request"
		if protocolValidationHasField(decodeErr, "connection") {
			code = "invalid_connection"
			message = invalidHostConnection().Error()
		}
		s.sendHostRPCError(ctx, sink, "", "hosts.update.request", newHostError(code, message))
		return
	}
	patch := hostUpdateInput{
		Label:           req.Patch.Label.Value,
		HasLabel:        req.Patch.Label.Present,
		LabelNull:       req.Patch.Label.Present && req.Patch.Label.Value == nil,
		HasMetadata:     req.Patch.Metadata != nil,
		Enabled:         req.Patch.Enabled,
		Connection:      req.Patch.Connection,
		ReplaceIdentity: derefBool(req.Patch.ReplaceIdentity),
	}
	if req.Patch.Metadata != nil {
		patch.Metadata = *req.Patch.Metadata
	}
	if strings.TrimSpace(req.RegistrationId) == "" {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.update.request", newHostError("host_unknown", "Unknown host registration"))
		return
	}
	host, hostErr := s.connectedHosts.update(req.RegistrationId, patch, s.hostActorForRequest(ctx, sink))
	if hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.update.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.update.response", map[string]any{
		"requestId": req.RequestId, "host": host,
	})
}

func (s *Server) handleHostsRemove(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.HostsRemoveRequest]("hosts.remove.request", raw)
	if err != nil {
		return
	}
	if s.connectedHosts == nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.remove.request", newHostError("host_error", "Connected hosts are unavailable"))
		return
	}
	if hostErr := s.connectedHosts.remove(req.RegistrationId, s.hostActorForRequest(ctx, sink)); hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.remove.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.remove.response", map[string]any{"requestId": req.RequestId})
}

func (s *Server) sinkIsRouted(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sinkRouted[sink]
}

func (s *Server) handleHostsRouteOpen(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsRouteOpenRequest]("hosts.route.open.request", raw)
	if decodeErr != nil {
		s.sendHostRPCError(ctx, sink, "", "hosts.route.open.request", newHostError("host_invalid", "Host route requires serverId and scopeId"))
		return
	}
	if s.sinkIsRouted(sink) {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.route.open.request", newHostError("unsupported_capability", "Connected hosts support one hop. Connect to the managing daemon to select a host."))
		return
	}
	if s.sinkScopeForRequest(ctx, sink) != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestId, "requestType": "hosts.route.open.request",
			"code": "access_denied", "error": "Operation is not allowed under a scoped session",
		})
		return
	}
	if strings.TrimSpace(req.ServerId) == "" || strings.TrimSpace(req.ScopeId) == "" || utf8.RuneCountInString(req.ScopeId) > 256 {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.route.open.request", newHostError("host_invalid", "Host route requires serverId and scopeId"))
		return
	}
	if s.connectedHosts == nil {
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.route.open.request", newHostError("host_error", "Connected hosts are unavailable"))
		return
	}
	permissions := s.authorizationForRequest(ctx, sink).List()
	actor := s.hostActorForRequest(ctx, sink)
	originSessionID := s.clientSessionID(sink)
	routeID := newClientSubscriptionID()
	route := &serverHostRoute{sink: sink, routeID: routeID, scopeID: req.ScopeId, signal: make(chan struct{})}
	s.mu.Lock()
	if s.hostRoutes == nil {
		s.hostRoutes = make(map[string]*serverHostRoute)
	}
	callerRoutes := 0
	for _, candidate := range s.hostRoutes {
		if candidate.sink == sink {
			callerRoutes++
		}
	}
	if callerRoutes >= 32 {
		s.mu.Unlock()
		s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.route.open.request", newHostError("resource_limit", "Too many routed sessions for this caller"))
		return
	}
	s.hostRoutes[routeID] = route
	s.mu.Unlock()

	handle, hostErr := s.connectedHosts.openRoute(
		req.ServerId, req.ScopeId, actor.SourceID, originSessionID, permissions, route.signal,
		func(data string) error {
			sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return s.sendSessionMsg(sendCtx, sink, "hosts.route.frame", map[string]any{
				"subscriptionId": routeID, "data": data, "binary": false,
			})
		},
		func(payload []byte) error {
			frame, err := encodeHostRouteFrame(routeID, payload)
			if err != nil {
				return err
			}
			sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return sink.SendBinary(sendCtx, frame)
		},
		func(code, message string) {
			s.removeHostRoute(routeID)
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "hosts.route.closed", map[string]any{
				"subscriptionId": routeID, "code": code, "message": message,
			})
		},
	)
	if hostErr != nil {
		s.removeHostRoute(routeID)
		select {
		case <-route.signal:
			code, message := route.closeReason()
			if code == "host_offline" && hostErr.code != "" {
				code, message = hostErr.code, hostErr.message
			}
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "hosts.route.closed", map[string]any{
				"subscriptionId": routeID, "code": code, "message": message,
			})
		default:
			s.sendHostRPCError(ctx, sink, req.RequestId, "hosts.route.open.request", hostErr)
		}
		return
	}
	if !route.setHandle(handle) {
		handle.closeLocal()
		s.removeHostRoute(routeID)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.route.open.response", map[string]any{
		"requestId": req.RequestId, "routeId": routeID,
	})
}

func (s *Server) removeHostRoute(routeID string) {
	s.mu.Lock()
	delete(s.hostRoutes, routeID)
	s.mu.Unlock()
}

func (s *Server) handleHostsRouteFrame(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsRouteFrameRequest]("hosts.route.frame.request", raw)
	if decodeErr != nil || req.Binary {
		return
	}
	s.mu.Lock()
	channel := s.hostLinkChannels[req.RouteId]
	route := s.hostRoutes[req.RouteId]
	s.mu.Unlock()
	if channel != nil && channel.parentSink == sink {
		channel.handleFrame(ctx, req.Data)
		return
	}
	if route != nil && route.sink == sink {
		if err := route.sendFrame(req.Data); err != nil {
			hostErr, _ := err.(*hostError)
			if hostErr == nil {
				hostErr = newHostError("host_offline", "Host is offline")
			}
			route.closeWith(hostErr.code, hostErr.message)
		}
	}
}

func (s *Server) handleHostsRouteClose(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.HostsRouteCloseRequest]("hosts.route.close.request", raw)
	if decodeErr != nil {
		return
	}
	routeID := derefString(req.RouteId)
	scopeID := derefString(req.ScopeId)
	s.mu.Lock()
	var routes []*serverHostRoute
	for id, candidate := range s.hostRoutes {
		if candidate.sink != sink {
			continue
		}
		if (routeID != "" && id == routeID) ||
			(routeID == "" && scopeID != "" && candidate.scopeID == scopeID) {
			routes = append(routes, candidate)
			delete(s.hostRoutes, id)
		}
	}
	var channels []*hostLinkChannel
	for id, candidate := range s.hostLinkChannels {
		if candidate.parentSink != sink {
			continue
		}
		if (routeID != "" && id == routeID) ||
			(routeID == "" && scopeID != "" && candidate.scopeID == scopeID) {
			channels = append(channels, candidate)
		}
	}
	s.mu.Unlock()
	for _, route := range routes {
		route.close()
	}
	for _, channel := range channels {
		s.closeHostChannel(channel, websocket.StatusNormalClosure, "Host channel closed")
	}
}

func (s *Server) handleHostRouteBinaryFrame(ctx context.Context, sink frameSink, routeID string, payload []byte) {
	s.mu.Lock()
	channel := s.hostLinkChannels[routeID]
	route := s.hostRoutes[routeID]
	s.mu.Unlock()
	if channel != nil && channel.parentSink == sink {
		if tunnel := s.tunnelSessionForSink(channel.virtualSink); tunnel != nil {
			tunnel.handleBinaryFrame(payload)
			return
		}
		channel.mu.Lock()
		admitted := channel.admitted
		closed := channel.closed
		channel.mu.Unlock()
		if closed {
			return
		}
		if admitted {
			s.handleBinaryFrame(ctx, channel.virtualSink, payload)
			return
		}
		s.closeHostChannel(channel, websocket.StatusPolicyViolation, "Expected hello")
		return
	}
	if route != nil && route.sink == sink {
		if err := route.sendBinaryFrame(payload); err != nil {
			hostErr, _ := err.(*hostError)
			if hostErr == nil {
				hostErr = newHostError("host_offline", "Host is offline")
			}
			s.failHostRoute(route, hostErr.code, hostErr.message)
		}
	}
}

func (s *Server) failHostRoute(route *serverHostRoute, code, message string) {
	route.closeWith(code, message)
}

const callerAuthorityChangedMessage = "Caller authority changed. Reconnecting with current grants."

// revokeHostRoutesForSink terminates every routed session owned by one caller.
func (s *Server) revokeHostRoutesForSink(sink frameSink, code, message string) {
	s.mu.Lock()
	var routes []*serverHostRoute
	for id, route := range s.hostRoutes {
		if route.sink == sink {
			routes = append(routes, route)
			delete(s.hostRoutes, id)
		}
	}
	s.mu.Unlock()
	for _, route := range routes {
		route.closeWith(code, message)
	}
}

// revokeHostLinkChannelsForSink closes the logical channels multiplexed over one physical link.
func (s *Server) revokeHostLinkChannelsForSink(sink frameSink, reason string) {
	s.mu.Lock()
	var channels []*hostLinkChannel
	for _, channel := range s.hostLinkChannels {
		if channel.parentSink == sink {
			channels = append(channels, channel)
		}
	}
	s.mu.Unlock()
	for _, channel := range channels {
		s.closeHostChannel(channel, websocket.StatusPolicyViolation, reason)
	}
}
