package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
)

type serverHostRoute struct {
	sink     frameSink
	routeID  string
	scopeID  string
	signal   chan struct{}
	closeOne sync.Once

	mu     sync.Mutex
	handle *hostLinkOutboundRoute
	closed bool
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

func (s *Server) hostActorForSink(sink frameSink) hostActor {
	s.mu.Lock()
	accountID := s.sinkAccountIDs[sink]
	meta := s.sinkClients[sink]
	principal := ""
	if meta != nil {
		principal = meta.PrincipalID
	}
	producer, hasProducer := s.sinkProducers[sink]
	s.mu.Unlock()
	sourceID := accountID
	if sourceID == "" {
		sourceID = principal
	}
	if sourceID == "" {
		sourceID = "owner"
	}
	if hasProducer && (producer.SourceID != "" || producer.ServerID != "") {
		sourceID = "route:" + sourceID + ":" + producer.ServerID + ":" + producer.SourceID
	}
	permissions := s.authorizationForSink(sink)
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
	var req struct {
		RequestID string `json:"requestId"`
		Observe   bool   `json:"observe"`
	}
	_ = json.Unmarshal(raw, &req)
	if s.connectedHosts == nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.list.request", newHostError("host_error", "Connected hosts are unavailable"))
		return
	}
	payload := map[string]any{"requestId": req.RequestID, "directory": s.connectedHosts.list()}
	if req.Observe {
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

func decodeHostAddInput(raw json.RawMessage) (hostAddInput, *hostError) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return hostAddInput{}, newHostError("handler_error", "Invalid host add request")
	}
	var input hostAddInput
	if value, ok := fields["connection"]; ok {
		if json.Unmarshal(value, &input.Connection) != nil {
			return hostAddInput{}, newHostError("invalid_connection", invalidHostConnection().Error())
		}
	}
	if value, ok := fields["label"]; ok && string(value) != "null" {
		var label string
		if json.Unmarshal(value, &label) != nil {
			return hostAddInput{}, newHostError("invalid_input", "Host label is invalid")
		}
		input.Label = &label
	}
	if value, ok := fields["metadata"]; ok && string(value) != "null" {
		var metadata map[string]string
		if json.Unmarshal(value, &metadata) != nil {
			return hostAddInput{}, newHostError("invalid_input", "Host metadata is invalid")
		}
		input.Metadata = metadata
	}
	if value, ok := fields["sourceKey"]; ok && string(value) != "null" {
		var sourceKey string
		if json.Unmarshal(value, &sourceKey) != nil {
			return hostAddInput{}, newHostError("invalid_input", "Host source key is invalid")
		}
		input.SourceKey = &sourceKey
	}
	return input, nil
}

func (s *Server) handleHostsAdd(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string          `json:"requestId"`
		Input     json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendHostRPCError(ctx, sink, "", "hosts.add.request", newHostError("handler_error", "Invalid host add request"))
		return
	}
	input, err := decodeHostAddInput(req.Input)
	if err != nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.add.request", err)
		return
	}
	if s.connectedHosts == nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.add.request", newHostError("host_error", "Connected hosts are unavailable"))
		return
	}
	host, hostErr := s.connectedHosts.add(input, s.hostActorForSink(sink))
	if hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.add.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.add.response", map[string]any{
		"requestId": req.RequestID, "host": host,
	})
}

func decodeHostUpdateInput(raw json.RawMessage) (hostUpdateInput, *hostError) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return hostUpdateInput{}, newHostError("handler_error", "Invalid host update request")
	}
	var patch hostUpdateInput
	if value, ok := fields["label"]; ok {
		patch.HasLabel = true
		if string(value) == "null" {
			patch.LabelNull = true
		} else {
			var label string
			if json.Unmarshal(value, &label) != nil {
				return hostUpdateInput{}, newHostError("invalid_input", "Host label is invalid")
			}
			patch.Label = &label
		}
	}
	if value, ok := fields["metadata"]; ok {
		if string(value) == "null" {
			return hostUpdateInput{}, newHostError("invalid_input", "Host metadata is invalid")
		}
		var metadata map[string]string
		if json.Unmarshal(value, &metadata) != nil {
			return hostUpdateInput{}, newHostError("invalid_input", "Host metadata is invalid")
		}
		patch.HasMetadata = true
		patch.Metadata = metadata
	}
	if value, ok := fields["enabled"]; ok && string(value) != "null" {
		var enabled bool
		if json.Unmarshal(value, &enabled) != nil {
			return hostUpdateInput{}, newHostError("invalid_input", "Host enabled is invalid")
		}
		patch.Enabled = &enabled
	}
	if value, ok := fields["connection"]; ok && string(value) != "null" {
		var connection string
		if json.Unmarshal(value, &connection) != nil {
			return hostUpdateInput{}, newHostError("invalid_connection", invalidHostConnection().Error())
		}
		patch.Connection = &connection
	}
	if value, ok := fields["replaceIdentity"]; ok && string(value) != "null" {
		var replace bool
		if json.Unmarshal(value, &replace) != nil {
			return hostUpdateInput{}, newHostError("invalid_input", "replaceIdentity is invalid")
		}
		patch.ReplaceIdentity = replace
	}
	return patch, nil
}

func (s *Server) handleHostsUpdate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID      string          `json:"requestId"`
		RegistrationID string          `json:"registrationId"`
		Patch          json.RawMessage `json:"patch"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendHostRPCError(ctx, sink, "", "hosts.update.request", newHostError("handler_error", "Invalid host update request"))
		return
	}
	patch, err := decodeHostUpdateInput(req.Patch)
	if err != nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.update.request", err)
		return
	}
	if strings.TrimSpace(req.RegistrationID) == "" {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.update.request", newHostError("host_unknown", "Unknown host registration"))
		return
	}
	host, hostErr := s.connectedHosts.update(req.RegistrationID, patch, s.hostActorForSink(sink))
	if hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.update.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.update.response", map[string]any{
		"requestId": req.RequestID, "host": host,
	})
}

func (s *Server) handleHostsRemove(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID      string `json:"requestId"`
		RegistrationID string `json:"registrationId"`
	}
	_ = json.Unmarshal(raw, &req)
	if hostErr := s.connectedHosts.remove(req.RegistrationID, s.hostActorForSink(sink)); hostErr != nil {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.remove.request", hostErr)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.remove.response", map[string]any{"requestId": req.RequestID})
}

func (s *Server) sinkIsRouted(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sinkRouted[sink]
}

func (s *Server) handleHostsRouteOpen(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		ServerID  string `json:"serverId"`
		ScopeID   string `json:"scopeId"`
	}
	_ = json.Unmarshal(raw, &req)
	if s.sinkIsRouted(sink) {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.route.open.request", newHostError("unsupported_capability", "Connected hosts support one hop. Connect to the managing daemon to select a host."))
		return
	}
	if strings.TrimSpace(req.ServerID) == "" || strings.TrimSpace(req.ScopeID) == "" {
		s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.route.open.request", newHostError("host_invalid", "Host route requires serverId and scopeId"))
		return
	}
	permissions := s.authorizationForSink(sink).List()
	actor := s.hostActorForSink(sink)
	originSessionID := s.clientSessionID(sink)
	routeID := newClientSubscriptionID()
	route := &serverHostRoute{sink: sink, routeID: routeID, scopeID: req.ScopeID, signal: make(chan struct{})}
	s.mu.Lock()
	if s.hostRoutes == nil {
		s.hostRoutes = make(map[string]*serverHostRoute)
	}
	s.hostRoutes[routeID] = route
	s.mu.Unlock()

	handle, hostErr := s.connectedHosts.openRoute(
		req.ServerID, req.ScopeID, actor.SourceID, originSessionID, permissions, route.signal,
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
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "hosts.route.closed", map[string]any{
				"subscriptionId": routeID, "code": hostErr.code, "message": hostErr.message,
			})
		default:
			s.sendHostRPCError(ctx, sink, req.RequestID, "hosts.route.open.request", hostErr)
		}
		return
	}
	if !route.setHandle(handle) {
		handle.closeLocal()
		s.removeHostRoute(routeID)
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "hosts.route.open.response", map[string]any{
		"requestId": req.RequestID, "routeId": routeID,
	})
}

func (s *Server) removeHostRoute(routeID string) {
	s.mu.Lock()
	delete(s.hostRoutes, routeID)
	s.mu.Unlock()
}

func (s *Server) handleHostsRouteFrame(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RouteID string `json:"routeId"`
		Data    string `json:"data"`
		Binary  bool   `json:"binary"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Binary {
		return
	}
	s.mu.Lock()
	channel := s.hostLinkChannels[req.RouteID]
	route := s.hostRoutes[req.RouteID]
	s.mu.Unlock()
	if channel != nil {
		channel.handleFrame(ctx, req.Data)
		return
	}
	if route != nil && route.sink == sink {
		if err := route.sendFrame(req.Data); err != nil {
			hostErr, _ := err.(*hostError)
			if hostErr == nil {
				hostErr = newHostError("host_offline", "Host is offline")
			}
			route.close()
			s.removeHostRoute(req.RouteID)
			sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "hosts.route.closed", map[string]any{
				"subscriptionId": route.routeID, "code": hostErr.code, "message": hostErr.message,
			})
		}
	}
}

func (s *Server) handleHostsRouteClose(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RouteID string `json:"routeId"`
		ScopeID string `json:"scopeId"`
	}
	_ = json.Unmarshal(raw, &req)
	s.mu.Lock()
	var route *serverHostRoute
	for id, candidate := range s.hostRoutes {
		if candidate.sink != sink {
			continue
		}
		if (req.RouteID != "" && id == req.RouteID) ||
			(req.RouteID == "" && req.ScopeID != "" && candidate.scopeID == req.ScopeID) {
			route = candidate
			delete(s.hostRoutes, id)
			break
		}
	}
	var channel *hostLinkChannel
	for id, candidate := range s.hostLinkChannels {
		if (req.RouteID != "" && id == req.RouteID) ||
			(req.RouteID == "" && req.ScopeID != "" && candidate.scopeID == req.ScopeID) {
			channel = candidate
			break
		}
	}
	s.mu.Unlock()
	if route != nil {
		route.close()
	}
	if channel != nil {
		s.closeHostChannel(channel, 1000, "Host channel closed")
	}
}

var _ = authz.OwnerPermissions

func (s *Server) handleHostRouteBinaryFrame(ctx context.Context, sink frameSink, routeID string, payload []byte) {
	s.mu.Lock()
	channel := s.hostLinkChannels[routeID]
	route := s.hostRoutes[routeID]
	s.mu.Unlock()
	if channel != nil {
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
		virtualSink := channel.virtualSink
		if err := virtualSink.SendBinary(ctx, payload); err != nil {
			s.closeHostChannel(channel, 1013, "Host channel output limit reached")
		}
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
	s.removeHostRoute(route.routeID)
	route.close()
	sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.sendSessionMsg(sendCtx, route.sink, "hosts.route.closed", map[string]any{
		"subscriptionId": route.routeID, "code": code, "message": message,
	})
}
