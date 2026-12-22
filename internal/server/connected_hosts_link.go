package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	hostLinkConnectTimeout = 10 * time.Second
	hostLinkAcceptMaxBytes = 64 * 1024 * 1024
)

type hostLinkServerInfo struct {
	ServerID    string
	Version     string
	Permissions []string
	Features    map[string]bool
}

type hostLinkResponse struct {
	routeID    string
	errCode    string
	errMessage string
}

type hostLinkConnection struct {
	registry       *connectedHosts
	registrationID string
	generation     uint64
	conn           *websocket.Conn
	info           hostLinkServerInfo

	writeMu sync.Mutex
	mu      sync.Mutex
	closed  bool

	pending map[string]chan hostLinkResponse
	routes  map[string]*hostLinkOutboundRoute
}

func newHostLinkConnection(reg *connectedHosts, registrationID string, generation uint64, conn *websocket.Conn, info hostLinkServerInfo) *hostLinkConnection {
	return &hostLinkConnection{
		registry: reg, registrationID: registrationID, generation: generation,
		conn: conn, info: info,
		pending: make(map[string]chan hostLinkResponse),
		routes:  make(map[string]*hostLinkOutboundRoute),
	}
}

func (c *hostLinkConnection) writeJSON(ctx context.Context, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageText, raw)
}

func (c *hostLinkConnection) sendBinaryRoute(ctx context.Context, routeID string, payload []byte) error {
	frame, err := encodeHostRouteFrame(routeID, payload)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
	defer cancel()
	return c.conn.Write(writeCtx, websocket.MessageBinary, frame)
}

func (c *hostLinkConnection) sendRequestMessage(ctx context.Context, messageType string, fields map[string]any) error {
	message := map[string]any{"type": messageType}
	for key, value := range fields {
		message[key] = value
	}
	return c.writeJSON(ctx, map[string]any{"type": "session", "message": message})
}

func (c *hostLinkConnection) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	routes := make([]*hostLinkOutboundRoute, 0, len(c.routes))
	for _, route := range c.routes {
		routes = append(routes, route)
	}
	c.routes = map[string]*hostLinkOutboundRoute{}
	pending := c.pending
	c.pending = map[string]chan hostLinkResponse{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- hostLinkResponse{errCode: "host_offline", errMessage: "Host connection closed"}:
		default:
		}
	}
	_ = c.conn.Close(websocket.StatusNormalClosure, "Host link closed")
	for _, route := range routes {
		route.finish("host_offline", "Host connection closed")
	}
}

func (c *hostLinkConnection) closeNow() {
	_ = c.conn.CloseNow()
}

func (c *hostLinkConnection) collectRouteClosers(registrationID, code, message string) []func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var callbacks []func()
	for id, route := range c.routes {
		if route.registrationID != registrationID {
			continue
		}
		delete(c.routes, id)
		r := route
		callbacks = append(callbacks, func() { r.finish(code, message) })
	}
	return callbacks
}

func (r *connectedHosts) waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func acceptanceRetryDelayMs(failures int) time.Duration {
	delay := 1500 * time.Millisecond
	for i := 0; i < failures && delay < 30*time.Second; i++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	return delay
}

func connectionRetryDelayMs(failures int) time.Duration {
	delay := 1500 * time.Millisecond
	for i := 0; i < failures && delay < 30*time.Second; i++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	return delay
}

func (r *connectedHosts) runLink(ctx context.Context, registrationID string, generation uint64, live *hostLinkLive) {
	failures := 0
	unsupportedFailures := 0
	for {
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		row := r.rowLocked(registrationID)
		if row == nil || row.generation != generation || !row.Enabled || r.closed {
			r.mu.Unlock()
			return
		}
		connection := row.Connection
		r.mu.Unlock()
		r.setStatusConnecting(registrationID, generation)

		conn, attemptErr := r.dialAndAccept(ctx, registrationID, generation, live, connection)
		if attemptErr != nil {
			if ctx.Err() != nil {
				return
			}
			if attemptErr.terminal {
				r.setTerminalError(registrationID, generation, attemptErr.code, attemptErr.message)
				return
			}
			if attemptErr.unsupported {
				delay := acceptanceRetryDelayMs(unsupportedFailures)
				unsupportedFailures++
				next := formatHostTime(time.Now().Add(delay))
				r.setOfflineState(registrationID, generation, "unsupported_capability", attemptErr.message, &next)
				if !r.waitRetry(ctx, delay) {
					return
				}
				continue
			}
			delay := connectionRetryDelayMs(failures)
			failures++
			next := formatHostTime(time.Now().Add(delay))
			r.setOfflineState(registrationID, generation, "host_offline", "Cannot reach host. Check the connection; retrying automatically.", &next)
			if !r.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		failures = 0
		unsupportedFailures = 0
		// Accepted: consume frames until the connection drops.
		readErr := conn.readStream(ctx)
		conn.close()
		if ctx.Err() != nil {
			return
		}
		_ = readErr
		delay := connectionRetryDelayMs(0)
		next := formatHostTime(time.Now().Add(delay))
		r.setOfflineState(registrationID, generation, "host_offline", "Cannot reach host. Check the connection; retrying automatically.", &next)
		if !r.waitRetry(ctx, delay) {
			return
		}
	}
}

func (r *connectedHosts) dialAndAccept(ctx context.Context, registrationID string, generation uint64, live *hostLinkLive, connection string) (*hostLinkConnection, *hostLinkAttemptError) {
	target, err := parseHostTarget(connection)
	if err != nil {
		return nil, &hostLinkAttemptError{code: "invalid_connection", message: "Invalid host connection", terminal: true}
	}
	var wsConn *websocket.Conn
	func() {
		dialCtx, cancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
		defer cancel()
		switch target.kind {
		case "socket":
			wsConn, _, err = websocket.Dial(dialCtx, target.url, nil)
		case "unix":
			httpClient := &http.Client{
				Transport: &http.Transport{
					DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
						var dialer net.Dialer
						return dialer.DialContext(dialCtx, "unix", target.socketPath)
					},
				},
			}
			wsConn, _, err = websocket.Dial(dialCtx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: httpClient})
		case "relay":
			wsConn, _, err = websocket.Dial(dialCtx, buildHostRelayURL(target), nil)
		case "ssh", "pipe":
			err = errHostUnsupported
		default:
			err = errHostUnsupported
		}
	}()
	if err != nil {
		if target.kind == "relay" {
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
		}
		return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
	}
	wsConn.SetReadLimit(hostLinkAcceptMaxBytes)
	accepted := false
	defer func() {
		if !accepted && wsConn != nil {
			_ = wsConn.Close(websocket.StatusNormalClosure, "Handshake failed")
		}
	}()

	hostPlatform, osName := resolveHostOS()
	hello := map[string]any{
		"type": "hello", "clientId": fmt.Sprintf("host-link-%s-%s", r.selfServerID, registrationID),
		"clientType": "cli", "protocolVersion": WSProtocolVersion,
		"clientInfo": map[string]any{
			"name": r.selfLabel, "appKind": "daemon", "platform": hostPlatform,
			"osName": osName,
		},
		"hostLink": true,
	}
	if r.selfVersion != "" {
		hello["appVersion"] = r.selfVersion
	}
	if target.password != "" {
		hello["auth"] = map[string]any{"kind": "password", "password": target.password}
	}
	if target.invite != "" {
		hello["invite"] = target.invite
	}
	writeCtx, writeCancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
	writeRaw, _ := json.Marshal(hello)
	writeErr := wsConn.Write(writeCtx, websocket.MessageText, writeRaw)
	writeCancel()
	if writeErr != nil {
		return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
	}

	readCtx, readCancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
	defer readCancel()
	for {
		messageType, raw, readErr := wsConn.Read(readCtx)
		if readErr != nil {
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
		}
		if messageType != websocket.MessageText {
			continue
		}
		var envelope map[string]any
		if json.Unmarshal(raw, &envelope) != nil {
			continue
		}
		switch envelope["type"] {
		case "ping":
			_ = (&hostLinkConnection{conn: wsConn}).writeJSON(ctx, map[string]any{"type": "pong"})
		case "hello.rejected":
			reason, _ := envelope["reason"].(string)
			message := "Host rejected the credentials. Replace the connection credentials."
			if reason == "incompatible_protocol" {
				message = "Host protocol is incompatible"
			}
			return nil, &hostLinkAttemptError{code: "authentication_failed", message: message, terminal: true}
		case "session":
			message, _ := envelope["message"].(map[string]any)
			if message == nil || message["type"] != "status" {
				continue
			}
			payload, _ := message["payload"].(map[string]any)
			if payload == nil || payload["status"] != "server_info" {
				continue
			}
			info := parseHostLinkServerInfo(payload)
			if info.ServerID == "" {
				continue
			}
			if stateErr := r.handleServerInfo(registrationID, generation, info); stateErr != nil {
				return nil, stateErr
			}
			conn := newHostLinkConnection(r, registrationID, generation, wsConn, info)
			if !r.registerLiveConn(registrationID, generation, conn) {
				return nil, &hostLinkAttemptError{code: "host_offline", message: "Host registration changed", terminal: true}
			}
			_ = live
			accepted = true
			return conn, nil
		}
	}
}

func resolveHostOS() (string, string) {
	switch runtime.GOOS {
	case "darwin":
		return "macos", "macOS"
	case "linux":
		return "linux", "Linux"
	case "windows":
		return "windows", "Windows"
	default:
		return "unknown", ""
	}
}

func parseHostLinkServerInfo(payload map[string]any) hostLinkServerInfo {
	info := hostLinkServerInfo{}
	info.ServerID, _ = payload["serverId"].(string)
	info.Version, _ = payload["version"].(string)
	if rawPermissions, ok := payload["permissions"].([]any); ok {
		for _, raw := range rawPermissions {
			if permission, ok := raw.(string); ok {
				info.Permissions = append(info.Permissions, permission)
			}
		}
	}
	info.Features = map[string]bool{}
	if features, ok := payload["features"].(map[string]any); ok {
		for key, value := range features {
			if enabled, ok := value.(bool); ok {
				info.Features[key] = enabled
			}
		}
	}
	return info
}

func buildHostRelayURL(target *hostTarget) string {
	if target.relay == nil {
		return ""
	}
	scheme := "ws"
	if target.relay.UseTLS {
		scheme = "wss"
	}
	query := url.Values{}
	query.Set("serverId", target.relay.ServerID)
	query.Set("role", "client")
	query.Set("v", "2")
	return scheme + "://" + target.relay.Endpoint + "/ws?" + query.Encode()
}

func (c *hostLinkConnection) readStream(ctx context.Context) error {
	for {
		messageType, raw, err := c.conn.Read(ctx)
		if err != nil {
			return err
		}
		if messageType == websocket.MessageBinary {
			if routeID, payload, ok := decodeHostRouteFrame(raw); ok {
				c.mu.Lock()
				route := c.routes[routeID]
				c.mu.Unlock()
				if route != nil {
					route.receiveBinary(payload)
				}
			}
			continue
		}
		if messageType != websocket.MessageText {
			continue
		}
		var envelope map[string]any
		if json.Unmarshal(raw, &envelope) != nil {
			continue
		}
		switch envelope["type"] {
		case "ping":
			_ = c.writeJSON(ctx, map[string]any{"type": "pong"})
		case "session":
			message, _ := envelope["message"].(map[string]any)
			if message != nil {
				c.handleSessionMessage(ctx, message)
			}
		}
	}
}

func (c *hostLinkConnection) handleSessionMessage(ctx context.Context, message map[string]any) {
	msgType, _ := message["type"].(string)
	payload, _ := message["payload"].(map[string]any)
	switch msgType {
	case "hosts.link.open.response":
		requestID, _ := payload["requestId"].(string)
		routeID, _ := payload["routeId"].(string)
		c.mu.Lock()
		ch := c.pending[requestID]
		delete(c.pending, requestID)
		c.mu.Unlock()
		if ch != nil {
			ch <- hostLinkResponse{routeID: routeID}
		}
	case "rpc_error":
		requestID, _ := payload["requestId"].(string)
		code, _ := payload["code"].(string)
		errorMessage, _ := payload["error"].(string)
		c.mu.Lock()
		ch := c.pending[requestID]
		delete(c.pending, requestID)
		c.mu.Unlock()
		if ch != nil {
			ch <- hostLinkResponse{errCode: code, errMessage: errorMessage}
		}
	case "hosts.route.frame":
		subscriptionID, _ := payload["subscriptionId"].(string)
		data, _ := payload["data"].(string)
		c.mu.Lock()
		route := c.routes[subscriptionID]
		c.mu.Unlock()
		if route != nil {
			route.receiveFrame(data)
		}
	case "hosts.route.closed":
		subscriptionID, _ := payload["subscriptionId"].(string)
		code, _ := payload["code"].(string)
		messageText, _ := payload["message"].(string)
		c.mu.Lock()
		route := c.routes[subscriptionID]
		delete(c.routes, subscriptionID)
		c.mu.Unlock()
		if route != nil {
			route.finish(code, messageText)
		}
	}
}

func (r *connectedHosts) openRoute(serverID, scopeID, sourceID, originSessionID string, permissions []string, signal <-chan struct{}, onFrame func(string) error, onBinary func([]byte) error, onEnded func(string, string)) (*hostLinkOutboundRoute, *hostError) {
	r.mu.Lock()
	var row *storedConnectedHost
	for _, candidate := range r.rows {
		if candidate.ServerID != nil && *candidate.ServerID == serverID {
			row = candidate
			break
		}
	}
	if row == nil {
		r.mu.Unlock()
		return nil, (&hostError{code: "host_unknown", message: "Unknown host " + serverID}).withServerID(serverID)
	}
	if !row.Enabled {
		r.mu.Unlock()
		return nil, (&hostError{code: "host_disabled", message: "Enable host " + serverID + " before using it"}).withServerID(serverID)
	}
	if row.Status != "online" || row.Error != nil {
		code := "host_offline"
		message := "Host " + serverID + " is offline"
		if row.Error != nil {
			code = row.Error.Code
			message = row.Error.Message
		}
		r.mu.Unlock()
		return nil, (&hostError{code: code, message: message}).withServerID(serverID)
	}
	live := r.live[row.RegistrationID]
	var conn *hostLinkConnection
	if live != nil {
		conn = live.conn
	}
	r.mu.Unlock()
	if conn == nil {
		return nil, (&hostError{code: "host_offline", message: "Host is offline"}).withServerID(serverID)
	}

	requestID := "route_req_" + randomHex(8)
	channelID := randomHostUUID()
	responseCh := make(chan hostLinkResponse, 1)
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		return nil, (&hostError{code: "host_offline", message: "Host is offline"}).withServerID(serverID)
	}
	conn.pending[requestID] = responseCh
	conn.mu.Unlock()
	sendErr := conn.sendRequestMessage(context.Background(), "hosts.link.open.request", map[string]any{
		"requestId": requestID, "channelId": channelID,
	})
	if sendErr != nil {
		conn.mu.Lock()
		delete(conn.pending, requestID)
		conn.mu.Unlock()
		return nil, (&hostError{code: "host_offline", message: "Host is offline"}).withServerID(serverID)
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-signal:
		_ = conn.sendRequestMessage(context.Background(), "hosts.route.close.request", map[string]any{"scopeId": channelID})
		return nil, (&hostError{code: "host_offline", message: "Origin session closed or its authority changed"}).withServerID(serverID)
	case <-timer.C:
		_ = conn.sendRequestMessage(context.Background(), "hosts.route.close.request", map[string]any{"scopeId": channelID})
		return nil, (&hostError{code: "host_offline", message: "Host handshake timed out"}).withServerID(serverID)
	case response := <-responseCh:
		if response.errCode != "" {
			message := response.errMessage
			if message == "" {
				message = "Host route failed"
			}
			return nil, (&hostError{code: response.errCode, message: message}).withServerID(serverID)
		}
		if response.routeID == "" {
			return nil, (&hostError{code: "host_offline", message: "Host route did not open"}).withServerID(serverID)
		}
		route := &hostLinkOutboundRoute{
			conn: conn, registrationID: row.RegistrationID, routeID: response.routeID,
			scopeID: scopeID, sourceID: sourceID, originSessionID: originSessionID,
			permissions: append([]string(nil), permissions...),
			onFrame:     onFrame, onEnded: onEnded,
		}
		conn.mu.Lock()
		if conn.closed {
			conn.mu.Unlock()
			return nil, (&hostError{code: "host_offline", message: "Host is offline"}).withServerID(serverID)
		}
		conn.routes[response.routeID] = route
		conn.mu.Unlock()
		return route, nil
	}
}

func (route *hostLinkOutboundRoute) send(data string) error {
	route.mu.Lock()
	defer route.mu.Unlock()
	if route.closed {
		return &hostError{code: "host_offline", message: "Host is offline"}
	}
	outgoing := data
	if !route.helloSent {
		var hello map[string]any
		if json.Unmarshal([]byte(data), &hello) != nil || hello["type"] != "hello" {
			return &hostError{code: "invalid_message", message: "Expected hello"}
		}
		clientID := fmt.Sprintf("route-%s", sha256HexString(fmt.Sprintf("[%q,%q,%q,%q]", route.conn.registry.selfServerID, route.sourceID, route.originSessionID, route.scopeID)))
		hello["clientId"] = clientID
		hello["routed"] = true
		hello["producer"] = map[string]any{"serverId": route.conn.registry.selfServerID, "sourceId": route.sourceID}
		hello["sessionPermissions"] = append([]string(nil), route.permissions...)
		delete(hello, "auth")
		encoded, err := json.Marshal(hello)
		if err != nil {
			return &hostError{code: "invalid_message", message: "Expected hello"}
		}
		outgoing = string(encoded)
		route.helloSent = true
	}
	if err := route.conn.sendRequestMessage(context.Background(), "hosts.route.frame.request", map[string]any{
		"routeId": route.routeID, "data": outgoing, "binary": false,
	}); err != nil {
		return &hostError{code: "host_offline", message: "Host is offline"}
	}
	return nil
}

func sha256HexString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (route *hostLinkOutboundRoute) sendBinary(payload []byte) error {
	route.mu.Lock()
	closed := route.closed
	helloSent := route.helloSent
	route.mu.Unlock()
	if closed || !helloSent {
		return &hostError{code: "host_offline", message: "Host is offline"}
	}
	if err := route.conn.sendBinaryRoute(context.Background(), route.routeID, payload); err != nil {
		return &hostError{code: "host_offline", message: "Host is offline"}
	}
	return nil
}

func (route *hostLinkOutboundRoute) receiveBinary(payload []byte) {
	route.mu.Lock()
	closed := route.closed
	onBinary := route.onBinary
	route.mu.Unlock()
	if closed || onBinary == nil {
		return
	}
	if err := onBinary(payload); err != nil {
		route.conn.mu.Lock()
		delete(route.conn.routes, route.routeID)
		route.conn.mu.Unlock()
		route.finish("resource_limit", "Host channel output limit reached")
	}
}

func (route *hostLinkOutboundRoute) receiveFrame(data string) {
	route.mu.Lock()
	closed := route.closed
	onFrame := route.onFrame
	route.mu.Unlock()
	if closed || onFrame == nil {
		return
	}
	if err := onFrame(data); err != nil {
		route.conn.mu.Lock()
		delete(route.conn.routes, route.routeID)
		route.conn.mu.Unlock()
		route.finish("host_offline", "Route delivery failed")
	}
}

func (route *hostLinkOutboundRoute) finish(code, message string) {
	route.mu.Lock()
	if route.closed {
		route.mu.Unlock()
		return
	}
	route.closed = true
	onEnded := route.onEnded
	route.mu.Unlock()
	if code == "" {
		code = "host_offline"
	}
	if onEnded != nil {
		onEnded(code, message)
	}
}

func (route *hostLinkOutboundRoute) closeLocal() {
	route.mu.Lock()
	if route.closed {
		route.mu.Unlock()
		return
	}
	route.closed = true
	route.mu.Unlock()
	route.conn.mu.Lock()
	delete(route.conn.routes, route.routeID)
	route.conn.mu.Unlock()
	_ = route.conn.sendRequestMessage(context.Background(), "hosts.route.close.request", map[string]any{
		"routeId": route.routeID,
	})
	message := fmt.Sprintf("Host %s disconnected", func() string {
		route.conn.registry.mu.Lock()
		defer route.conn.registry.mu.Unlock()
		if row := route.conn.registry.rowLocked(route.registrationID); row != nil && row.ServerID != nil {
			return *row.ServerID
		}
		return ""
	}())
	if route.onEnded != nil {
		route.onEnded("host_offline", message)
	}
}

var _ = strings.TrimSpace
