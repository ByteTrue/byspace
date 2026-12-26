package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func dialSessionWithPermissions(t *testing.T, ctx context.Context, wsURL, clientID string, permissions []string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": 1,
	}
	if permissions != nil {
		hello["sessionPermissions"] = permissions
	}
	encoded, _ := json.Marshal(hello)
	if err := ws.Write(ctx, websocket.MessageText, encoded); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

func sendHostSurfaceFrame(t *testing.T, ctx context.Context, ws *websocket.Conn, message map[string]any) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, message)
}

func readHostRouteData(t *testing.T, frame map[string]any) map[string]any {
	t.Helper()
	data, _ := frame["data"].(string)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(data), &parsed); err != nil {
		t.Fatalf("route frame data %q: %v", data, err)
	}
	return parsed
}

func readHostRouteDataUntil(t *testing.T, ctx context.Context, ws *websocket.Conn, routeID string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for {
		frame := readUntilSessionType(t, ctx, ws, "hosts.route.frame", "")
		if frame["subscriptionId"] != routeID {
			t.Fatalf("unexpected route frame for %s = %+v", routeID, frame)
		}
		parsed := readHostRouteData(t, frame)
		if match(parsed) {
			return parsed
		}
	}
}

func isHostRouteServerInfo(parsed map[string]any) bool {
	message, _ := parsed["message"].(map[string]any)
	if message == nil || message["type"] != "status" {
		return false
	}
	payload, _ := message["payload"].(map[string]any)
	return payload != nil && payload["status"] == "server_info"
}

func TestHostLinkChildKeepsPermissionCeilingAfterAccountUpdate(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "ceiling-owner")

	invitation := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_alice_ceiling",
		"targetKind": "new_account", "targetLabel": "Alice Ceiling",
		"targetPermissions": []string{"daemon.read", "workspace.write"},
		"expiresInMs":       600_000,
	}, "access.invitation.create.response")
	token, _ := invitation["token"].(string)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	alice := dialInviteHello(t, ctx, wsURL, "alice-ceiling", token, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, alice, "status", "server_info")
	status := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "access.status.get.request", "requestId": "alice_ceiling_status",
	}, "access.status.get.response")
	aliceAccountID := status["currentAccount"].(map[string]any)["id"].(string)

	opened := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_ceiling", "channelId": "channel-ceiling",
	}, "hosts.link.open.response")
	routeID := opened["routeId"].(string)
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "ceiling-child", "clientType": "browser", "protocolVersion": 1,
		"sessionPermissions": []string{"daemon.read"},
	})
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(childHello),
	})
	readHostRouteDataUntil(t, ctx, alice, routeID, isHostRouteServerInfo)

	srv.mu.Lock()
	channel := srv.hostLinkChannels[routeID]
	var virtualSink frameSink
	if channel != nil {
		virtualSink = channel.virtualSink
	}
	srv.mu.Unlock()
	if virtualSink == nil {
		t.Fatalf("host link channel %s was not admitted", routeID)
	}
	snapshot, ok := srv.connectionRegistry.snapshot(virtualSink)
	if !ok || !snapshot.Admitted() {
		t.Fatalf("virtual sink context = %+v, admitted=%v", snapshot, snapshot.Admitted())
	}
	virtualPrincipal := snapshot.Principal()
	if got := virtualPrincipal.Permissions(); len(got) != 1 || got[0] != "daemon.read" {
		t.Fatalf("virtual principal permissions = %#v, want daemon.read", got)
	}
	if got := virtualPrincipal.PermissionCeiling(); len(got) != 1 || got[0] != "daemon.read" {
		t.Fatalf("virtual principal ceiling = %#v, want daemon.read", got)
	}
	if virtualPrincipal.AuthMethod() != "device_key" {
		t.Fatalf("virtual principal auth method = %q, want device_key", virtualPrincipal.AuthMethod())
	}

	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_before_grant",
	})
	before := readRouteSessionResponse(t, ctx, alice, routeID, "rpc_error", "child_before_grant")
	if before["code"] != "access_denied" {
		t.Fatalf("child before grant = %+v, want access_denied", before)
	}
	parentTicket := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "parent_initial",
	}, "network.tunnel.create_ticket.response")
	if parentTicket["requestId"] != "parent_initial" {
		t.Fatalf("parent initial ticket = %+v", parentTicket)
	}

	// Re-applying the account's current permissions must re-intersect every sink with its
	// hello ceiling instead of widening the routed child.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "reapply_alice_permissions",
		"accountId": aliceAccountID, "permissions": []string{"daemon.read", "workspace.write"},
	})
	granted := readUntilSessionType(t, ctx, owner, "access.account.update.response", "")
	if granted["requestId"] != "reapply_alice_permissions" {
		t.Fatalf("reapply response = %+v", granted)
	}
	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_after_grant",
	})
	after := readRouteSessionResponse(t, ctx, alice, routeID, "rpc_error", "child_after_grant")
	if after["code"] != "access_denied" {
		t.Fatalf("child after account update = %+v, want access_denied from its hello ceiling", after)
	}
}

func TestHostLinkFlowControlRoutedTunnelAndPermissionCeiling(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	_ = srv
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "flow-owner")

	ticketPayload := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "ticket_1",
	}, "network.tunnel.create_ticket.response")
	ticket, _ := ticketPayload["ticket"].(string)
	if ticket == "" {
		t.Fatalf("ticket payload = %+v", ticketPayload)
	}

	// A normal flow-controlled channel waits for acknowledgments and keeps a sibling usable.
	opened := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_flow", "channelId": "channel-flow", "flowControl": true,
	}, "hosts.link.open.response")
	if opened["flowControl"] != true {
		t.Fatalf("flow control response = %+v", opened)
	}
	routeID := opened["routeId"].(string)
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"hello","clientId":"logical-flow","clientType":"browser","protocolVersion":1}`,
	})
	info := readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
	if info["message"].(map[string]any)["payload"].(map[string]any)["status"] != "server_info" {
		t.Fatalf("logical server_info = %+v", info)
	}
	// Frame delivery does not wait for the first acknowledgment: a logical ping responds too.
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"session","message":{"type":"ping","requestId":"logical_ping"}}`,
	})
	pong := readHostRouteDataUntil(t, ctx, owner, routeID, func(candidate map[string]any) bool {
		message, _ := candidate["message"].(map[string]any)
		return message != nil && message["type"] == "pong"
	})
	if pong == nil {
		t.Fatal("logical pong was not delivered")
	}
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.link.ack.request", "routeId": routeID, "sequence": 1,
	})
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.link.ack.request", "routeId": routeID, "sequence": 1,
	})
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.link.ack.request", "routeId": routeID, "sequence": 2,
	})

	legacyOpened := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_legacy", "channelId": "channel-legacy",
	}, "hosts.link.open.response")
	if _, present := legacyOpened["flowControl"]; present {
		t.Fatalf("legacy channel exposed flowControl: %+v", legacyOpened)
	}

	// A routed tunnel_hello is denied when the physical channel ceiling lacks workspace.write,
	// even when the ticket itself was issued by a writable principal.
	readOnly := dialSessionWithPermissions(t, ctx, wsURL, "read-only-link", []string{"daemon.read", "workspace.read"})
	deniedOpen := hostRPCRequest(t, ctx, readOnly, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_denied", "channelId": "channel-denied", "flowControl": true,
	}, "hosts.link.open.response")
	deniedRouteID := deniedOpen["routeId"].(string)
	sendHostSurfaceFrame(t, ctx, readOnly, map[string]any{
		"type": "hosts.route.frame.request", "routeId": deniedRouteID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket})),
	})
	tunnelErrFrame := readUntilSessionType(t, ctx, readOnly, "hosts.route.frame", "")
	if tunnelErrFrame["subscriptionId"] != deniedRouteID {
		t.Fatalf("tunnel error frame = %+v", tunnelErrFrame)
	}
	tunnelErr := readHostRouteData(t, tunnelErrFrame)
	if tunnelErr["type"] != "tunnel_error" || tunnelErr["code"] != "unauthorized" {
		t.Fatalf("tunnel error = %+v", tunnelErr)
	}
	sendHostSurfaceFrame(t, ctx, readOnly, map[string]any{
		"type": "hosts.link.ack.request", "routeId": deniedRouteID, "sequence": 1,
	})
	deniedClosed := readUntilSessionType(t, ctx, readOnly, "hosts.route.closed", "")
	if deniedClosed["subscriptionId"] != deniedRouteID || deniedClosed["code"] == "" {
		t.Fatalf("denied channel close = %+v", deniedClosed)
	}
	// Closing a channel must leave the physical link usable.
	sendHostSurfaceFrame(t, ctx, readOnly, map[string]any{"type": "ping", "requestId": "still_alive"})
	_ = readUntilSessionType(t, ctx, readOnly, "pong", "")

	// With writable authority the routed tunnel_hello reaches B's network tunnel.
	allowedTicketPayload := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "ticket_2",
	}, "network.tunnel.create_ticket.response")
	allowedTicket, _ := allowedTicketPayload["ticket"].(string)
	allowedOpen := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_tunnel", "channelId": "channel-tunnel", "flowControl": true,
	}, "hosts.link.open.response")
	allowedRouteID := allowedOpen["routeId"].(string)
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": allowedRouteID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": allowedTicket})),
	})
	var ready map[string]any
	for {
		readyFrame := readUntilSessionType(t, ctx, owner, "hosts.route.frame", "")
		if readyFrame["subscriptionId"] != allowedRouteID {
			t.Fatalf("tunnel ready frame = %+v", readyFrame)
		}
		ready = readHostRouteData(t, readyFrame)
		if ready["type"] == "tunnel_ready" {
			break
		}
		if ready["type"] == "tunnel_error" {
			t.Fatalf("tunnel ready = %+v", ready)
		}
	}
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.link.ack.request", "routeId": allowedRouteID, "sequence": 1,
	})
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.close.request", "routeId": allowedRouteID,
	})
	_ = readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
}

func TestHostRouteCloseCodesVerificationAndSourceIdentity(t *testing.T) {
	a, tsA, _ := hostTestServer(t, t.TempDir())
	_, _, addrB := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "route-owner")

	created := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_b",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")["host"].(map[string]any)
	registrationID := created["registrationId"].(string)
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool { return host["status"] == "online" })
	serverID := listHostsForTest(t, ctx, ws)[0]["serverId"].(string)

	openRouteWithHello := func(scopeID string) string {
		t.Helper()
		opened := hostRPCRequest(t, ctx, ws, map[string]any{
			"type": "hosts.route.open.request", "requestId": "open_" + scopeID,
			"serverId": serverID, "scopeId": scopeID,
		}, "hosts.route.open.response")
		routeID := opened["routeId"].(string)
		sendHostSurfaceFrame(t, ctx, ws, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
			"data": `{"type":"hello","clientId":"routed-` + scopeID + `","clientType":"browser","protocolVersion":1}`,
		})
		serverInfo := readHostRouteDataUntil(t, ctx, ws, routeID, isHostRouteServerInfo)
		payload := serverInfo["message"].(map[string]any)["payload"].(map[string]any)
		wantSource := "route:owner:" + a.ServerID() + ":owner"
		if payload["sourceId"] != wantSource {
			t.Fatalf("routed sourceId = %v, want %s (frame=%+v)", payload["sourceId"], wantSource, payload)
		}
		sendHostSurfaceFrame(t, ctx, ws, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
			"data": `{"type":"session","message":{"type":"hosts.add.request","requestId":"routed_add","input":{"connection":"127.0.0.1:1"}}}`,
		})
		addResponse := readHostRouteDataUntil(t, ctx, ws, routeID, func(candidate map[string]any) bool {
			inner, _ := candidate["message"].(map[string]any)
			return inner != nil && inner["type"] == "hosts.add.response"
		})
		addInner := addResponse["message"].(map[string]any)
		addedHost := addInner["payload"].(map[string]any)["host"].(map[string]any)
		if addedHost["source"].(map[string]any)["id"] != wantSource {
			t.Fatalf("routed host source = %+v, want %s", addedHost["source"], wantSource)
		}
		return routeID
	}

	// Disabling a host closes its active routes with host_disabled.
	routeID := openRouteWithHello("disable-scope")
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "disable_host",
		"registrationId": registrationID, "patch": map[string]any{"enabled": false},
	})
	closed := readUntilSessionType(t, ctx, ws, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID || closed["code"] != "host_disabled" {
		t.Fatalf("disabled route close = %+v", closed)
	}
	_ = readUntilSessionType(t, ctx, ws, "hosts.update.response", "")

	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "enable_host",
		"registrationId": registrationID, "patch": map[string]any{"enabled": true},
	}, "hosts.update.response")
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool { return host["status"] == "online" })

	// Removing a host closes its active routes with host_unknown.
	routeID = openRouteWithHello("remove-scope")
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "remove_host", "registrationId": registrationID,
	})
	closed = readUntilSessionType(t, ctx, ws, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID || closed["code"] != "host_unknown" {
		t.Fatalf("removed route close = %+v", closed)
	}
	_ = readUntilSessionType(t, ctx, ws, "hosts.remove.response", "")
}

func TestHostRPCValidationRules(t *testing.T) {
	_, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "validation-owner")

	assertHostError := func(request map[string]any, wantCode string) {
		t.Helper()
		code, message := hostRPCError(t, ctx, ws, request)
		if code != wantCode {
			t.Fatalf("request %v error = %s (%s), want %s", request, code, message, wantCode)
		}
	}
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "empty_source",
		"input": map[string]any{"connection": "127.0.0.1:1", "sourceKey": ""},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "bad_metadata",
		"input": map[string]any{"connection": "127.0.0.1:1", "metadata": map[string]any{"team": 42}},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "null_metadata",
		"input": map[string]any{"connection": "127.0.0.1:1", "metadata": nil},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "long_metadata",
		"input": map[string]any{"connection": "127.0.0.1:1", "metadata": map[string]any{"team": strings.Repeat("x", 4097)}},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "long_key",
		"input": map[string]any{"connection": "127.0.0.1:1", "metadata": map[string]any{strings.Repeat("k", 257): "v"}},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.add.request", "requestId": "null_label",
		"input": map[string]any{"connection": "127.0.0.1:1", "label": nil},
	}, "invalid_input")

	created := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "valid_add",
		"input": map[string]any{"connection": "127.0.0.1:1"},
	}, "hosts.add.response")["host"].(map[string]any)
	id := created["registrationId"].(string)
	assertHostError(map[string]any{
		"type": "hosts.update.request", "requestId": "update_null_meta", "registrationId": id,
		"patch": map[string]any{"metadata": nil},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.update.request", "requestId": "update_null_enabled", "registrationId": id,
		"patch": map[string]any{"enabled": nil},
	}, "invalid_input")
	assertHostError(map[string]any{
		"type": "hosts.update.request", "requestId": "update_null_connection", "registrationId": id,
		"patch": map[string]any{"connection": nil},
	}, "invalid_connection")
	updated := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "update_null_label", "registrationId": id,
		"patch": map[string]any{"label": nil},
	}, "hosts.update.response")
	if updated["host"].(map[string]any)["label"] != nil {
		t.Fatalf("null label update = %+v", updated)
	}

	assertHostError(map[string]any{
		"type": "hosts.route.open.request", "requestId": "long_scope",
		"serverId": "srv_x", "scopeId": strings.Repeat("s", 257),
	}, "host_invalid")
	assertHostError(map[string]any{
		"type": "hosts.link.open.request", "requestId": "long_channel",
		"channelId": strings.Repeat("c", 257),
	}, "invalid_message")
}

func TestHostLinkFlowWaitReleasesReservationsWhenContextEnds(t *testing.T) {
	reserved := int64(0)
	flow := newHostLinkChannelFlow(func(bytes int64) (func(), bool) {
		reserved += bytes
		return func() { reserved -= bytes }, true
	})
	entry, err := flow.reserve(7)
	if err != nil {
		t.Fatal(err)
	}
	if reserved != 7 {
		t.Fatalf("reserved bytes = %d, want 7", reserved)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := flow.wait(entry, make(chan struct{}), ctx); err != context.Canceled {
		t.Fatalf("flow wait error = %v, want context.Canceled", err)
	}
	if reserved != 0 {
		t.Fatalf("canceled flow wait retained %d bytes", reserved)
	}
}

func TestHostLinkFlowControlWindowLimits(t *testing.T) {
	sharedLeft := int64(hostLinkSharedMaxPendingBytes)
	releaseShared := func(bytes int64) (func(), bool) {
		if bytes > sharedLeft {
			return nil, false
		}
		sharedLeft -= bytes
		return func() { sharedLeft += bytes }, true
	}
	flow := newHostLinkChannelFlow(releaseShared)
	var last *hostLinkFlowEntry
	for i := 0; i < hostLinkChannelMaxPendingFrames; i++ {
		entry, err := flow.reserve(1)
		if err != nil {
			t.Fatalf("reserve frame %d: %v", i, err)
		}
		last = entry
	}
	if _, err := flow.reserve(1); err == nil || err.code != "resource_limit" {
		t.Fatalf("4097th frame error = %v", err)
	}
	flow.acknowledge(last.sequence)
	flow.close()
	if sharedLeft != hostLinkSharedMaxPendingBytes {
		t.Fatalf("shared reservation leaked: %d", sharedLeft)
	}
	large := newHostLinkChannelFlow(func(bytes int64) (func(), bool) { return func() {}, true })
	entry, err := large.reserve(hostLinkChannelMaxPendingBytes)
	if err != nil {
		t.Fatalf("32 MiB reserve: %v", err)
	}
	if _, err := large.reserve(1); err == nil || err.code != "resource_limit" {
		t.Fatalf("33 MiB reserve error = %v", err)
	}
	large.cancel(entry)
	large.close()
}

func TestAccountPermissionChangeRevokesHostRoutesChannelsAndTunnels(t *testing.T) {
	a, tsA, _ := hostTestServer(t, t.TempDir())
	_, _, addrB := hostTestServer(t, t.TempDir())
	_ = a
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(tsA.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "owner-revoke")

	// Add a remote host and create an invitation for a collaborator with write access.
	hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.add.request", "requestId": "add_b",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")
	waitForHost(t, ctx, owner, 0, func(host map[string]any) bool { return host["status"] == "online" })
	serverID := listHostsForTest(t, ctx, owner)[0]["serverId"].(string)

	invitation := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_alice",
		"targetKind": "new_account", "targetLabel": "Alice",
		"targetPermissions": []string{"daemon.read", "workspace.write"},
		"expiresInMs":       600_000,
	}, "access.invitation.create.response")
	token, _ := invitation["token"].(string)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	alice := dialInviteHello(t, ctx, wsURL, "alice-device", token, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, alice, "status", "server_info")
	aliceStatus := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "access.status.get.request", "requestId": "alice_status",
	}, "access.status.get.response")
	aliceAccountID := aliceStatus["currentAccount"].(map[string]any)["id"].(string)

	// Open a routed session and a host channel as Alice.
	openedRoute := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.route.open.request", "requestId": "alice_route",
		"serverId": serverID, "scopeId": "alice-scope",
	}, "hosts.route.open.response")
	routeID := openedRoute["routeId"].(string)
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"hello","clientId":"alice-logical","clientType":"browser","protocolVersion":1}`,
	})
	_ = readHostRouteDataUntil(t, ctx, alice, routeID, isHostRouteServerInfo)
	openedChannel := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "alice_channel", "channelId": "alice-link",
	}, "hosts.link.open.response")
	channelID := openedChannel["routeId"].(string)
	ticketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "alice_ticket",
	}, "network.tunnel.create_ticket.response")
	ticket, _ := ticketPayload["ticket"].(string)
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")

	// Dropping workspace.write revokes the route/channel with permission_denied and closes tunnels.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "revoke_alice",
		"accountId": aliceAccountID, "permissions": []string{"daemon.read"},
	})
	readUntilSessionType(t, ctx, owner, "access.account.update.response", "")
	closedFrames := map[string]string{}
	for i := 0; i < 2; i++ {
		closed := readUntilSessionType(t, ctx, alice, "hosts.route.closed", "")
		id, _ := closed["subscriptionId"].(string)
		code, _ := closed["code"].(string)
		closedFrames[id] = code
	}
	if closedFrames[routeID] != "permission_denied" || closedFrames[channelID] != "permission_denied" {
		t.Fatalf("revoked host frames = %+v", closedFrames)
	}
	if _, _, err := tunnelWS.Read(ctx); err == nil || websocket.CloseStatus(err) != 4401 {
		t.Fatalf("revoked tunnel close = %v", err)
	}
}

func TestHostRouteDownstreamVerification(t *testing.T) {
	for _, tc := range []struct {
		name        string
		downstream  string
		wantCode    string
		wantDeliver bool
	}{
		{name: "server id mismatch", downstream: `{"type":"session","message":{"type":"status","payload":{"status":"server_info","serverId":"srv_other"}}}`, wantCode: "server_id_mismatch"},
		{name: "hello rejected", downstream: `{"type":"hello.rejected","reason":"invalid_credential"}`, wantCode: "authentication_failed"},
		{name: "current server_info without legacy feature flags", downstream: `{"type":"session","message":{"type":"status","payload":{"status":"server_info","serverId":"srv_fake"}}}`, wantDeliver: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acks := make(chan string, 4)
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				ctx := r.Context()
				_, raw, err := ws.Read(ctx)
				if err != nil {
					return
				}
				var hello map[string]any
				if json.Unmarshal(raw, &hello) != nil || hello["type"] != "hello" {
					return
				}
				writeSession := func(message map[string]any) {
					_ = ws.Write(ctx, websocket.MessageText, mustJSONForTest(map[string]any{"type": "session", "message": message}))
				}
				writeSession(map[string]any{"type": "status", "payload": map[string]any{
					"status": "server_info", "serverId": "srv_fake", "hostname": "fake",
					"version": "1.0.0",
				}})
				for {
					_, data, err := ws.Read(ctx)
					if err != nil {
						return
					}
					var envelope map[string]any
					if json.Unmarshal(data, &envelope) != nil || envelope["type"] != "session" {
						continue
					}
					message, _ := envelope["message"].(map[string]any)
					messageType, _ := message["type"].(string)
					switch messageType {
					case "hosts.link.open.request":
						requestID, _ := message["requestId"].(string)
						writeSession(map[string]any{"type": "hosts.link.open.response", "payload": map[string]any{
							"requestId": requestID, "routeId": "remote_route",
						}})
					case "hosts.link.ack.request":
						acks <- messageType
					case "hosts.route.frame.request":
						routeID, _ := message["routeId"].(string)
						data, _ := message["data"].(string)
						var inner map[string]any
						if json.Unmarshal([]byte(data), &inner) == nil && inner["type"] == "hello" {
							writeSession(map[string]any{"type": "hosts.route.frame", "payload": map[string]any{
								"subscriptionId": routeID, "data": tc.downstream, "binary": false,
							}})
						}
					}
				}
			}))
			t.Cleanup(fake.Close)
			_, tsA, _ := hostTestServer(t, t.TempDir())
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			t.Cleanup(cancel)
			ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "fake-owner")
			hostRPCRequest(t, ctx, ws, map[string]any{
				"type": "hosts.add.request", "requestId": "add_fake",
				"input": map[string]any{"connection": "tcp://" + strings.TrimPrefix(fake.URL, "http://")},
			}, "hosts.add.response")
			waitForHost(t, ctx, ws, 0, func(host map[string]any) bool { return host["status"] == "online" })
			opened := hostRPCRequest(t, ctx, ws, map[string]any{
				"type": "hosts.route.open.request", "requestId": "open_fake_route",
				"serverId": "srv_fake", "scopeId": "fake-scope",
			}, "hosts.route.open.response")
			routeID := opened["routeId"].(string)
			sendHostSurfaceFrame(t, ctx, ws, map[string]any{
				"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
				"data": `{"type":"hello","clientId":"fake-logical","clientType":"browser","protocolVersion":1}`,
			})
			if tc.wantDeliver {
				frame := readUntilSessionType(t, ctx, ws, "hosts.route.frame", "")
				if frame["subscriptionId"] != routeID {
					t.Fatalf("routed frame = %+v, want route %s", frame, routeID)
				}
				if got := readHostRouteData(t, frame); !reflect.DeepEqual(got, map[string]any{
					"type": "session", "message": map[string]any{
						"type": "status", "payload": map[string]any{
							"status": "server_info", "serverId": "srv_fake",
						},
					},
				}) {
					t.Fatalf("delivered server_info = %+v", got)
				}
				return
			}
			closed := readUntilSessionType(t, ctx, ws, "hosts.route.closed", "")
			if closed["subscriptionId"] != routeID || closed["code"] != tc.wantCode {
				t.Fatalf("route close = %+v, want %s", closed, tc.wantCode)
			}
			select {
			case ack := <-acks:
				t.Fatalf("legacy downstream received unexpected %s", ack)
			default:
			}
		})
	}
}

func TestRoutedTunnelThroughConnectedHostEndToEnd(t *testing.T) {
	_, tsA, _ := hostTestServer(t, t.TempDir())
	_, _, addrB := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "routed-tunnel-owner")
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_b",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool { return host["status"] == "online" })
	serverID := listHostsForTest(t, ctx, ws)[0]["serverId"].(string)

	readRouteDataUntil := func(routeID string, match func(map[string]any) bool) map[string]any {
		t.Helper()
		for {
			frame := readUntilSessionType(t, ctx, ws, "hosts.route.frame", "")
			if frame["subscriptionId"] != routeID {
				continue
			}
			parsed := readHostRouteData(t, frame)
			if match(parsed) {
				return parsed
			}
		}
	}

	openRoute := func(scope string) string {
		opened := hostRPCRequest(t, ctx, ws, map[string]any{
			"type": "hosts.route.open.request", "requestId": "open_" + scope,
			"serverId": serverID, "scopeId": scope,
		}, "hosts.route.open.response")
		return opened["routeId"].(string)
	}

	controlRoute := openRoute("tunnel-control")
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": controlRoute, "binary": false,
		"data": `{"type":"hello","clientId":"tunnel-control","clientType":"browser","protocolVersion":1}`,
	})
	readRouteDataUntil(controlRoute, func(message map[string]any) bool {
		inner, _ := message["message"].(map[string]any)
		if inner == nil {
			return false
		}
		payload, _ := inner["payload"].(map[string]any)
		return inner["type"] == "status" && payload != nil && payload["status"] == "server_info"
	})
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": controlRoute, "binary": false,
		"data": `{"type":"session","message":{"type":"network.tunnel.create_ticket.request","requestId":"ticket_1"}}`,
	})
	ticketResponse := readRouteDataUntil(controlRoute, func(message map[string]any) bool {
		inner, _ := message["message"].(map[string]any)
		if inner == nil {
			return false
		}
		payload, _ := inner["payload"].(map[string]any)
		return inner["type"] == "network.tunnel.create_ticket.response" && payload != nil && payload["ticket"] != nil
	})
	ticket := ticketResponse["message"].(map[string]any)["payload"].(map[string]any)["ticket"].(string)

	tunnelRoute := openRoute("tunnel-data")
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": tunnelRoute, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket})),
	})
	ready := readRouteDataUntil(tunnelRoute, func(message map[string]any) bool {
		return message["type"] == "tunnel_ready"
	})
	if ready["type"] != "tunnel_ready" {
		t.Fatalf("tunnel ready = %+v", ready)
	}
	host, port := startTunnelEchoServer(t)
	sendTunnelThroughRoute := func(frame networkTunnelFrame) {
		t.Helper()
		encoded, err := encodeNetworkTunnelFrame(frame)
		if err != nil {
			t.Fatal(err)
		}
		hostFrame, err := encodeHostRouteFrame(tunnelRoute, encoded)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.Write(ctx, websocket.MessageBinary, hostFrame); err != nil {
			t.Fatal(err)
		}
	}
	readTunnelThroughRoute := func(match func(decodedNetworkTunnelFrame) bool) decodedNetworkTunnelFrame {
		t.Helper()
		for {
			messageType, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("read routed tunnel frame: %v", err)
			}
			if messageType != websocket.MessageBinary {
				continue
			}
			routeID, payload, ok := decodeHostRouteFrame(data)
			if !ok || routeID != tunnelRoute {
				continue
			}
			frame, err := decodeNetworkTunnelFrame(payload)
			if err != nil {
				t.Fatalf("decode tunnel frame: %v", err)
			}
			if match(frame) {
				return frame
			}
		}
	}
	sendTunnelThroughRoute(networkTunnelFrame{Type: "open", StreamID: 1, Host: host, Port: port})
	readTunnelThroughRoute(func(frame decodedNetworkTunnelFrame) bool {
		return frame.Type == "opened" && frame.StreamID == 1
	})
	sendTunnelThroughRoute(networkTunnelFrame{Type: "data", StreamID: 1, Data: []byte("hello routed tunnel")})
	echoed := readTunnelThroughRoute(func(frame decodedNetworkTunnelFrame) bool {
		return frame.Type == "data" && frame.StreamID == 1 && string(frame.Data) == "hello routed tunnel"
	})
	if string(echoed.Data) != "hello routed tunnel" {
		t.Fatalf("routed tunnel echo = %q", echoed.Data)
	}
	sendHostSurfaceFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.close.request", "routeId": tunnelRoute,
	})
}

func TestMalformedHostRouteHeaderClosesPhysicalSource(t *testing.T) {
	_, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	source := dialOpenSession(t, ctx, wsURL, "malformed-route-source")
	if err := source.Write(ctx, websocket.MessageBinary, []byte{0x40, 0, 3, 'a'}); err != nil {
		t.Fatal(err)
	}
	for {
		_, _, err := source.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("malformed route close = %v", err)
			}
			break
		}
	}
	other := dialOpenSession(t, ctx, wsURL, "healthy-after-malformed")
	sendSessionFrame(t, ctx, other, map[string]any{"type": "ping", "requestId": "ok"})
	readUntilSessionType(t, ctx, other, "pong", "")
}
