package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/store"
)

func readRouteTunnelError(t *testing.T, ctx context.Context, ws *websocket.Conn, routeID string) string {
	t.Helper()
	for {
		frame := readUntilSessionType(t, ctx, ws, "hosts.route.frame", "")
		if frame["subscriptionId"] != routeID {
			continue
		}
		data := readHostRouteData(t, frame)
		code, _ := data["code"].(string)
		if data["type"] != "tunnel_error" || (code != "unauthorized" && code != "invalid_ticket") {
			t.Fatalf("route tunnel result = %+v, want unauthorized or invalid_ticket tunnel_error", data)
		}
		return code
	}
}

func TestHostLinkTunnelAdmissionRequiresParentWriteCeiling(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "ceiling-tunnel-owner")
	ticketPayload := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "owner_ticket",
	}, "network.tunnel.create_ticket.response")
	ticket, _ := ticketPayload["ticket"].(string)
	if ticket == "" {
		t.Fatalf("ticket response = %+v", ticketPayload)
	}
	zero := dialSessionWithPermissions(t, ctx, wsURL, "zero-permission-link", []string{})
	opened := hostRPCRequest(t, ctx, zero, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_zero", "channelId": "zero-link",
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	if routeID == "" {
		t.Fatalf("open response = %+v", opened)
	}
	sendHostSurfaceFrame(t, ctx, zero, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket})),
	})
	if code := readRouteTunnelError(t, ctx, zero, routeID); code != "unauthorized" {
		t.Fatalf("zero-ceiling tunnel error code = %q, want unauthorized", code)
	}
	closed := readUntilSessionType(t, ctx, zero, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID || closed["code"] != "permission_denied" {
		t.Fatalf("zero-ceiling tunnel channel close = %+v", closed)
	}
	if count := srv.networkTunnel.activeSessionCount(); count != 0 {
		t.Fatalf("active tunnel sessions = %d, want 0 after denied ceiling", count)
	}
}

func TestHostLinkTunnelAdmissionRequiresChannelCallerIdentityAndUnscopedTicket(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "tunnel-identity-owner")
	accountID, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-tunnel-channel",
		[]string{"daemon.read", "workspace.write"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-tunnel-channel")
	aliceSessionID := srv.clientSessionID(aliceSink)
	if aliceSessionID == "" {
		t.Fatal("alice session has no id")
	}

	ownerTicketPayload := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "owner_ticket",
	}, "network.tunnel.create_ticket.response")
	ownerTicket, _ := ownerTicketPayload["ticket"].(string)
	opened := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "alice_open", "channelId": "alice-channel",
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	if routeID == "" {
		t.Fatalf("open response = %+v", opened)
	}
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ownerTicket})),
	})
	if code := readRouteTunnelError(t, ctx, alice, routeID); code != "unauthorized" {
		t.Fatalf("foreign ticket tunnel error code = %q, want unauthorized", code)
	}
	closed := readUntilSessionType(t, ctx, alice, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID {
		t.Fatalf("foreign ticket channel close = %+v", closed)
	}

	aliceTicketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "alice_ticket",
	}, "network.tunnel.create_ticket.response")
	aliceTicket, _ := aliceTicketPayload["ticket"].(string)
	if aliceTicket == "" {
		t.Fatalf("alice ticket response = %+v", aliceTicketPayload)
	}
	dir := t.TempDir()
	project, workspace, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_alice_tunnel",
		"sessionId": aliceSessionID,
		"scope": map[string]any{
			"projectIds": []any{project.ProjectID}, "workspaceIds": []any{workspace.WorkspaceID},
			"pathPrefixes": []any{dir},
		},
	})
	scoped := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", "")
	if scoped["updated"] != true {
		t.Fatalf("scope response = %+v", scoped)
	}
	scopedOpen := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "scoped_open", "channelId": "scoped-channel",
	}, "hosts.link.open.response")
	scopedRouteID, _ := scopedOpen["routeId"].(string)
	if scopedRouteID == "" {
		t.Fatalf("scoped open response = %+v", scopedOpen)
	}
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": scopedRouteID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": aliceTicket})),
	})
	readRouteTunnelError(t, ctx, alice, scopedRouteID)
	_ = readUntilSessionType(t, ctx, alice, "hosts.route.closed", "")
	if count := srv.networkTunnel.activeSessionCount(); count != 0 {
		t.Fatalf("active tunnel sessions = %d after scoped denial", count)
	}
	_ = accountID
}

func TestSessionDisconnectRevokesOwnedTunnelsAndTicketsThenRecovers(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "tunnel-disconnect-owner")
	accountID, publicKeyB64, privateKey, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-tunnel-disconnect",
		[]string{"daemon.read", "workspace.write"},
	)
	_ = accountID
	aliceSink := connectionSinkForClientID(t, srv, "alice-tunnel-disconnect")

	firstTicketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "first_ticket",
	}, "network.tunnel.create_ticket.response")
	firstTicket, _ := firstTicketPayload["ticket"].(string)
	pendingTicketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "pending_ticket",
	}, "network.tunnel.create_ticket.response")
	pendingTicket, _ := pendingTicketPayload["ticket"].(string)
	if firstTicket == "" || pendingTicket == "" {
		t.Fatalf("tickets = %+v / %+v", firstTicketPayload, pendingTicketPayload)
	}
	host, port := startTunnelEchoServer(t)
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": firstTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "open", StreamID: 1, Host: host, Port: port})
	opened := readTunnelBinaryFrame(t, ctx, tunnelWS)
	if opened.Type != "opened" || opened.StreamID != 1 {
		t.Fatalf("opened frame = %+v", opened)
	}

	if err := alice.Close(websocket.StatusNormalClosure, "disconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, aliceSink)
	closeDone := make(chan error, 1)
	go func() {
		_, _, err := tunnelWS.Read(ctx)
		closeDone <- err
	}()
	select {
	case err := <-closeDone:
		if websocket.CloseStatus(err) != 4401 {
			t.Fatalf("owned tunnel close = %v, want 4401", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owned tunnel remained open after its session disconnected")
	}
	if count := srv.networkTunnel.activeSessionCount(); count != 0 {
		t.Fatalf("active tunnel sessions = %d after disconnect, want 0", count)
	}

	staleWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staleWS.CloseNow() })
	if err := staleWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": pendingTicket}))); err != nil {
		t.Fatal(err)
	}
	staleErr := readTopLevelType(t, ctx, staleWS, "tunnel_error")
	if staleErr["code"] != "invalid_ticket" && staleErr["code"] != "unauthorized" {
		t.Fatalf("stale tunnel ticket error = %+v", staleErr)
	}

	// Reconnecting with the same device identity creates a fresh ticket and tunnel.
	reconnected := startDeviceProofHandshake(t, ctx, wsURL, "alice-tunnel-disconnect", publicKeyB64, privateKey, nil)
	readUntilSessionType(t, ctx, reconnected, "status", "server_info")
	freshTicketPayload := hostRPCRequest(t, ctx, reconnected, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "fresh_ticket",
	}, "network.tunnel.create_ticket.response")
	freshTicket, _ := freshTicketPayload["ticket"].(string)
	if freshTicket == "" {
		t.Fatalf("fresh ticket response = %+v", freshTicketPayload)
	}
	freshWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = freshWS.CloseNow() })
	if err := freshWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": freshTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, freshWS, "tunnel_ready")
	_ = freshWS.Close(websocket.StatusNormalClosure, "done")
}

func TestAccountPermissionChangeRevokesTunnelsWhenWriteRemainsThenRecovers(t *testing.T) {
	_, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "permission-tunnel-owner")
	accountID, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-permission-tunnel",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)
	activeTicketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "active_ticket",
	}, "network.tunnel.create_ticket.response")
	activeTicket, _ := activeTicketPayload["ticket"].(string)
	pendingTicketPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "pending_change_ticket",
	}, "network.tunnel.create_ticket.response")
	pendingTicket, _ := pendingTicketPayload["ticket"].(string)
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": activeTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "narrow_keep_write",
		"accountId": accountID, "permissions": []any{"daemon.read", "workspace.write"},
	})
	updated := readUntilSessionType(t, ctx, owner, "access.account.update.response", "")
	if updated["requestId"] != "narrow_keep_write" || updated["error"] != nil {
		t.Fatalf("account update = %+v", updated)
	}
	closeDone := make(chan error, 1)
	go func() {
		_, _, err := tunnelWS.Read(ctx)
		closeDone <- err
	}()
	select {
	case err := <-closeDone:
		if websocket.CloseStatus(err) != 4401 {
			t.Fatalf("permission-changed tunnel close = %v, want 4401", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel remained open after its account permissions changed")
	}
	staleWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staleWS.CloseNow() })
	if err := staleWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": pendingTicket}))); err != nil {
		t.Fatal(err)
	}
	staleErr := readTopLevelType(t, ctx, staleWS, "tunnel_error")
	if staleErr["code"] != "invalid_ticket" && staleErr["code"] != "unauthorized" {
		t.Fatalf("pending ticket after permission change = %+v", staleErr)
	}
	recoveryPayload := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "recovery_ticket",
	}, "network.tunnel.create_ticket.response")
	recoveryTicket, _ := recoveryPayload["ticket"].(string)
	if recoveryTicket == "" {
		t.Fatalf("recovery ticket response = %+v", recoveryPayload)
	}
	recoveryWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = recoveryWS.CloseNow() })
	if err := recoveryWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": recoveryTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, recoveryWS, "tunnel_ready")
	_ = recoveryWS.Close(websocket.StatusNormalClosure, "done")
}

func TestSessionScopeChangePropagatesToChildrenAndRevokesCrossHostResources(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	_, _, addrB := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	dirA := t.TempDir()
	dirB := t.TempDir()
	_, workspaceA, err := srv.store.EnsureWorkspaceForCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	_, workspaceB, err := srv.store.EnsureWorkspaceForCwd(dirB)
	if err != nil {
		t.Fatal(err)
	}
	_ = workspaceB
	owner := dialOpenSession(t, ctx, wsURL, "scope-cascade-owner")
	hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.add.request", "requestId": "add_scope_host",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")
	waitForHost(t, ctx, owner, 0, func(host map[string]any) bool { return host["status"] == "online" })
	serverID := listHostsForTest(t, ctx, owner)[0]["serverId"].(string)
	_, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-scope-cascade",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-scope-cascade")
	aliceSessionID := srv.clientSessionID(aliceSink)
	if aliceSessionID == "" {
		t.Fatal("alice session has no id")
	}

	openedRoute := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.route.open.request", "requestId": "alice_route_open",
		"serverId": serverID, "scopeId": "scope-cascade-route",
	}, "hosts.route.open.response")
	routeID, _ := openedRoute["routeId"].(string)
	if routeID == "" {
		t.Fatalf("route open = %+v", openedRoute)
	}
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"hello","clientId":"scope-cascade-remote","clientType":"browser","protocolVersion":1}`,
	})
	_ = readHostRouteDataUntil(t, ctx, alice, routeID, isHostRouteServerInfo)

	openedLink := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "alice_link_open", "channelId": "scope-cascade-link",
	}, "hosts.link.open.response")
	linkRouteID, _ := openedLink["routeId"].(string)
	if linkRouteID == "" {
		t.Fatalf("link open = %+v", openedLink)
	}
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "scope-cascade-child", "clientType": "browser", "protocolVersion": 1,
	})
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": linkRouteID, "binary": false, "data": string(childHello),
	})
	_ = readHostRouteDataUntil(t, ctx, alice, linkRouteID, isHostRouteServerInfo)
	srv.mu.Lock()
	channel := srv.hostLinkChannels[linkRouteID]
	var virtualSink frameSink
	if channel != nil {
		virtualSink = channel.virtualSink
	}
	srv.mu.Unlock()
	if channel == nil || virtualSink == nil {
		t.Fatal("child host link channel was not admitted")
	}

	childTicketResponse := sendRouteAwait(t, ctx, alice, linkRouteID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_scope_ticket",
	}, "network.tunnel.create_ticket.response")
	childTicket, _ := childTicketResponse["ticket"].(string)
	if childTicket == "" {
		t.Fatalf("child ticket response = %+v", childTicketResponse)
	}
	activeTicketResponse := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "parent_scope_ticket",
	}, "network.tunnel.create_ticket.response")
	activeTicket, _ := activeTicketResponse["ticket"].(string)
	pendingTicketResponse := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "parent_pending_ticket",
	}, "network.tunnel.create_ticket.response")
	pendingTicket, _ := pendingTicketResponse["ticket"].(string)
	if activeTicket == "" || pendingTicket == "" {
		t.Fatalf("parent tickets = %+v / %+v", activeTicketResponse, pendingTicketResponse)
	}
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": activeTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_cascade_set",
		"sessionId": aliceSessionID,
		"scope": map[string]any{
			"projectIds": []any{}, "workspaceIds": []any{workspaceA.WorkspaceID}, "pathPrefixes": []any{dirA},
		},
	})
	scoped := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", "")
	if scoped["requestId"] != "scope_cascade_set" || scoped["updated"] != true {
		t.Fatalf("scope response = %+v", scoped)
	}

	routeClosed := readUntilSessionType(t, ctx, alice, "hosts.route.closed", "")
	if routeClosed["subscriptionId"] != routeID || routeClosed["code"] != "permission_denied" {
		t.Fatalf("scoped routed session close = %+v", routeClosed)
	}
	srv.mu.Lock()
	_, stillRegistered := srv.hostRoutes[routeID]
	srv.mu.Unlock()
	if stillRegistered {
		t.Fatal("scoped host route remained registered")
	}
	tunnelClose := make(chan error, 1)
	go func() {
		_, _, err := tunnelWS.Read(ctx)
		tunnelClose <- err
	}()
	select {
	case err := <-tunnelClose:
		if websocket.CloseStatus(err) != 4401 {
			t.Fatalf("scoped tunnel close = %v, want 4401", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owned tunnel remained open after its session scope changed")
	}
	for _, staleTicket := range []string{pendingTicket, childTicket} {
		staleWS, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := staleWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": staleTicket}))); err != nil {
			t.Fatal(err)
		}
		staleErr := readTopLevelType(t, ctx, staleWS, "tunnel_error")
		if staleErr["code"] != "invalid_ticket" && staleErr["code"] != "unauthorized" {
			t.Fatalf("stale scoped ticket error = %+v", staleErr)
		}
		_ = staleWS.CloseNow()
	}

	// The child connection remains usable and inherits the narrowed scope.
	childContext, ok := srv.connectionRegistry.snapshot(virtualSink)
	if !ok || !childContext.Admitted() {
		t.Fatalf("child connection context = %+v, admitted=%v", childContext, childContext.Admitted())
	}
	if scope := childContext.Principal().Scope(); scope == nil || len(scope.WorkspaceIDs) != 1 ||
		scope.WorkspaceIDs[0] != workspaceA.WorkspaceID {
		t.Fatalf("child scope after update = %+v, want %s", scope, workspaceA.WorkspaceID)
	}
	sendRouteSessionFrame(t, ctx, alice, linkRouteID, map[string]any{
		"type": "fetch_workspaces_request", "requestId": "child_after_scope",
	})
	workspaces := readRouteSessionResponse(t, ctx, alice, linkRouteID, "fetch_workspaces_response", "child_after_scope")
	entries, _ := workspaces["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("child workspaces after scope update = %+v, want only in-scope workspace", workspaces)
	}
	sendRouteSessionFrame(t, ctx, alice, linkRouteID, map[string]any{
		"type": "create_agent_request", "requestId": "child_escape",
		"config": map[string]any{"provider": "pi", "cwd": dirB},
	})
	denied := readRouteSessionResponse(t, ctx, alice, linkRouteID, "rpc_error", "child_escape")
	if denied["code"] != "access_denied" {
		t.Fatalf("child out-of-scope create = %+v, want access_denied", denied)
	}

	// Clearing the scope propagates back to the child and restores cross-host tickets.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_cascade_clear",
		"sessionId": aliceSessionID, "scope": nil,
	})
	cleared := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", "")
	if cleared["requestId"] != "scope_cascade_clear" || cleared["updated"] != true || cleared["scope"] != nil {
		t.Fatalf("scope clear response = %+v", cleared)
	}
	sendRouteSessionFrame(t, ctx, alice, linkRouteID, map[string]any{
		"type": "fetch_workspaces_request", "requestId": "child_after_clear",
	})
	workspaces = readRouteSessionResponse(t, ctx, alice, linkRouteID, "fetch_workspaces_response", "child_after_clear")
	entries, _ = workspaces["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("child workspaces after scope clear = %+v, want both workspaces", workspaces)
	}
	recoveredTicket := sendRouteAwait(t, ctx, alice, linkRouteID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_recovered_ticket",
	}, "network.tunnel.create_ticket.response")
	if ticket, _ := recoveredTicket["ticket"].(string); ticket == "" {
		t.Fatalf("child ticket after scope clear = %+v", recoveredTicket)
	}
}

func TestNetworkTunnelAdmissionRevalidatesCommittedRevocationPolicyAndPasswordVersion(t *testing.T) {
	t.Run("account revocation", func(t *testing.T) {
		srv, ctx, wsURL := openAuthorizationTestServer(t)
		owner := dialOpenSession(t, ctx, wsURL, "stale-account-owner")
		accountID, _, _, alice := createAccessTestAccountAndDevice(
			t, ctx, owner, wsURL, "stale-account-alice", []string{"workspace.write"},
		)
		created := hostRPCRequest(t, ctx, alice, map[string]any{
			"type": "network.tunnel.create_ticket.request", "requestId": "stale_account_ticket",
		}, "network.tunnel.create_ticket.response")
		ticket, _ := created["ticket"].(string)
		revoked, change, accessErr := srv.access.revokeAccountChange(
			accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions()}, accountID,
		)
		if accessErr != nil || !revoked || change == nil {
			t.Fatalf("revokeAccountChange = revoked=%v change=%v err=%v", revoked, change, accessErr)
		}
		tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tunnelWS.CloseNow() })
		if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket}))); err != nil {
			t.Fatal(err)
		}
		refusal := readTopLevelType(t, ctx, tunnelWS, "tunnel_error")
		if refusal["code"] != "unauthorized" && refusal["code"] != "invalid_ticket" {
			t.Fatalf("stale account ticket result = %+v", refusal)
		}
	})

	t.Run("credential revocation", func(t *testing.T) {
		srv, ctx, wsURL := openAuthorizationTestServer(t)
		owner := dialOpenSession(t, ctx, wsURL, "stale-cred-owner")
		_, _, _, alice := createAccessTestAccountAndDevice(
			t, ctx, owner, wsURL, "stale-cred-alice", []string{"workspace.write"},
		)
		aliceSink := connectionSinkForClientID(t, srv, "stale-cred-alice")
		snapshot, _ := srv.connectionRegistry.snapshot(aliceSink)
		credentialID := snapshot.Principal().CredentialID()
		if credentialID == "" {
			t.Fatal("alice has no credential id")
		}
		created := hostRPCRequest(t, ctx, alice, map[string]any{
			"type": "network.tunnel.create_ticket.request", "requestId": "stale_cred_ticket",
		}, "network.tunnel.create_ticket.response")
		ticket, _ := created["ticket"].(string)
		revoked, change, accessErr := srv.access.revokeCredentialChange(
			accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions()}, credentialID,
		)
		if accessErr != nil || !revoked || change == nil {
			t.Fatalf("revokeCredentialChange = revoked=%v change=%v err=%v", revoked, change, accessErr)
		}
		tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tunnelWS.CloseNow() })
		if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket}))); err != nil {
			t.Fatal(err)
		}
		refusal := readTopLevelType(t, ctx, tunnelWS, "tunnel_error")
		if refusal["code"] != "unauthorized" && refusal["code"] != "invalid_ticket" {
			t.Fatalf("stale credential ticket result = %+v", refusal)
		}
	})

	t.Run("policy protection", func(t *testing.T) {
		srv, ctx, wsURL := openAuthorizationTestServer(t)
		owner := dialOpenSession(t, ctx, wsURL, "stale-policy-owner")
		created := hostRPCRequest(t, ctx, owner, map[string]any{
			"type": "network.tunnel.create_ticket.request", "requestId": "stale_policy_ticket",
		}, "network.tunnel.create_ticket.response")
		ticket, _ := created["ticket"].(string)
		protected := "protected"
		_, _, _, change, accessErr := srv.access.setPolicyChange(
			accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions(), LocalIPC: true},
			&protected, nil, nil, "",
		)
		if accessErr != nil || change == nil {
			t.Fatalf("setPolicyChange = change=%v err=%v", change, accessErr)
		}
		tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tunnelWS.CloseNow() })
		if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket}))); err != nil {
			t.Fatal(err)
		}
		refusal := readTopLevelType(t, ctx, tunnelWS, "tunnel_error")
		if refusal["code"] != "unauthorized" && refusal["code"] != "invalid_ticket" {
			t.Fatalf("unprotected ticket after policy protect = %+v", refusal)
		}
	})

	t.Run("password version", func(t *testing.T) {
		srv, ctx, wsURL := openAuthorizationTestServer(t)
		owner := dialOpenSession(t, ctx, wsURL, "stale-password-owner")
		_, _, _, alice := createAccessTestAccountAndDevice(
			t, ctx, owner, wsURL, "stale-password-alice", []string{"workspace.write"},
		)
		created := hostRPCRequest(t, ctx, alice, map[string]any{
			"type": "network.tunnel.create_ticket.request", "requestId": "stale_password_ticket",
		}, "network.tunnel.create_ticket.response")
		ticket, _ := created["ticket"].(string)
		reloaded := srv.passwords.reloadFromPersisted("changed-password-hash")
		if !reloaded.Changed {
			t.Fatal("password reload did not change the password version")
		}
		tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tunnelWS.CloseNow() })
		if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket}))); err != nil {
			t.Fatal(err)
		}
		refusal := readTopLevelType(t, ctx, tunnelWS, "tunnel_error")
		if refusal["code"] != "unauthorized" && refusal["code"] != "invalid_ticket" {
			t.Fatalf("stale password-version ticket result = %+v", refusal)
		}
	})
}

func TestPolicyChangeRevokesUnprotectedOwnedRoutesChannelsAndTunnelsThenRecovers(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	_, _, addrB := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "policy-cascade-owner")
	victim := dialOpenSession(t, ctx, wsURL, "policy-cascade-victim")
	victimSink := connectionSinkForClientID(t, srv, "policy-cascade-victim")
	hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.add.request", "requestId": "policy_add_host",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")
	waitForHost(t, ctx, owner, 0, func(host map[string]any) bool { return host["status"] == "online" })
	serverID := listHostsForTest(t, ctx, owner)[0]["serverId"].(string)

	openedRoute := hostRPCRequest(t, ctx, victim, map[string]any{
		"type": "hosts.route.open.request", "requestId": "victim_route",
		"serverId": serverID, "scopeId": "policy-route",
	}, "hosts.route.open.response")
	routeID, _ := openedRoute["routeId"].(string)
	sendHostSurfaceFrame(t, ctx, victim, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"hello","clientId":"policy-remote","clientType":"browser","protocolVersion":1}`,
	})
	_ = readHostRouteDataUntil(t, ctx, victim, routeID, isHostRouteServerInfo)
	openedLink := hostRPCRequest(t, ctx, victim, map[string]any{
		"type": "hosts.link.open.request", "requestId": "victim_link", "channelId": "policy-link",
	}, "hosts.link.open.response")
	linkRouteID, _ := openedLink["routeId"].(string)
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "policy-child", "clientType": "browser", "protocolVersion": 1,
	})
	sendHostSurfaceFrame(t, ctx, victim, map[string]any{
		"type": "hosts.route.frame.request", "routeId": linkRouteID, "binary": false, "data": string(childHello),
	})
	_ = readHostRouteDataUntil(t, ctx, victim, linkRouteID, isHostRouteServerInfo)

	activeTicketPayload := hostRPCRequest(t, ctx, victim, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "victim_active_ticket",
	}, "network.tunnel.create_ticket.response")
	activeTicket, _ := activeTicketPayload["ticket"].(string)
	pendingTicketPayload := hostRPCRequest(t, ctx, victim, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "victim_pending_ticket",
	}, "network.tunnel.create_ticket.response")
	pendingTicket, _ := pendingTicketPayload["ticket"].(string)
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": activeTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.policy.set.request", "requestId": "protect_policy",
		"mode": "protected",
	})
	protected := readUntilSessionType(t, ctx, owner, "access.policy.set.response", "")
	if protected["requestId"] != "protect_policy" || protected["error"] != nil {
		t.Fatalf("policy protect response = %+v", protected)
	}
	waitForSinkReleased(t, srv, victimSink)
	closed := make(chan error, 1)
	go func() {
		_, _, err := tunnelWS.Read(ctx)
		closed <- err
	}()
	select {
	case err := <-closed:
		if websocket.CloseStatus(err) != 4401 {
			t.Fatalf("protected-policy tunnel close = %v, want 4401", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unprotected tunnel remained open after policy protection")
	}
	srv.mu.Lock()
	routeCount, channelCount := len(srv.hostRoutes), len(srv.hostLinkChannels)
	srv.mu.Unlock()
	if routeCount != 0 || channelCount != 0 {
		t.Fatalf("owned resources remain after policy change: routes=%d channels=%d", routeCount, channelCount)
	}
	staleWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staleWS.CloseNow() })
	if err := staleWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": pendingTicket}))); err != nil {
		t.Fatal(err)
	}
	staleErr := readTopLevelType(t, ctx, staleWS, "tunnel_error")
	if staleErr["code"] != "invalid_ticket" && staleErr["code"] != "unauthorized" {
		t.Fatalf("pending ticket after policy protection = %+v", staleErr)
	}

	// Reopening the policy admits a fresh unprotected session and tunnel again.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.policy.set.request", "requestId": "reopen_policy", "mode": "open",
	})
	reopened := readUntilSessionType(t, ctx, owner, "access.policy.set.response", "")
	if reopened["requestId"] != "reopen_policy" || reopened["error"] != nil {
		t.Fatalf("policy reopen response = %+v", reopened)
	}
	recovered := dialOpenSession(t, ctx, wsURL, "policy-cascade-recovered")
	recoveredTicketPayload := hostRPCRequest(t, ctx, recovered, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "recovered_ticket",
	}, "network.tunnel.create_ticket.response")
	recoveredTicket, _ := recoveredTicketPayload["ticket"].(string)
	recoveredWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = recoveredWS.CloseNow() })
	if err := recoveredWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": recoveredTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, recoveredWS, "tunnel_ready")
	_ = recoveredWS.Close(websocket.StatusNormalClosure, "done")
}

func TestHostLinkChildCannotSpoofProducerSource(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "source-spoof-owner")
	opened := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.link.open.request", "requestId": "spoof_open", "channelId": "spoof-link",
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "source-spoof-child", "clientType": "browser", "protocolVersion": 1,
		"routed":   true,
		"producer": map[string]any{"serverId": "srv_other", "sourceId": "victim"},
	})
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(childHello),
	})
	info := readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
	payload, _ := info["message"].(map[string]any)["payload"].(map[string]any)
	if payload["sourceId"] != "owner" {
		t.Fatalf("child sourceId = %v, want parent identity owner", payload["sourceId"])
	}
	srv.mu.Lock()
	channel := srv.hostLinkChannels[routeID]
	var virtualSink frameSink
	if channel != nil {
		virtualSink = channel.virtualSink
	}
	_, hasProducer := srv.sinkProducers[virtualSink]
	source := srv.sinkSourceIDs[virtualSink]
	srv.mu.Unlock()
	if hasProducer || source != "owner" {
		t.Fatalf("child source = %q producer=%v, want unspoofed owner source", source, hasProducer)
	}
}

func TestHostLinkRoutedTunnelClosesSynchronouslyOnChannelCloseAndParentDisconnect(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "routed-tunnel-close-owner")
	ticketPayload := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "routed_close_ticket",
	}, "network.tunnel.create_ticket.response")
	ticket, _ := ticketPayload["ticket"].(string)
	if ticket == "" {
		t.Fatalf("ticket response = %+v", ticketPayload)
	}

	openTunnelChannel := func(requestID, channelID string) string {
		t.Helper()
		opened := hostRPCRequest(t, ctx, owner, map[string]any{
			"type": "hosts.link.open.request", "requestId": requestID, "channelId": channelID,
		}, "hosts.link.open.response")
		routeID, _ := opened["routeId"].(string)
		if routeID == "" {
			t.Fatalf("open response = %+v", opened)
		}
		sendHostSurfaceFrame(t, ctx, owner, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
			"data": string(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": ticket})),
		})
		ready := readHostRouteDataUntil(t, ctx, owner, routeID, func(message map[string]any) bool {
			return message["type"] == "tunnel_ready"
		})
		if ready["type"] != "tunnel_ready" {
			t.Fatalf("tunnel ready = %+v", ready)
		}
		return routeID
	}
	waitNoTunnels := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for srv.networkTunnel.activeSessionCount() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("active tunnel sessions = %d, want 0", srv.networkTunnel.activeSessionCount())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	routeID := openTunnelChannel("open_tunnel_close", "tunnel-close-channel")
	sendHostSurfaceFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.close.request", "routeId": routeID,
	})
	closed := readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID {
		t.Fatalf("channel close = %+v", closed)
	}
	waitNoTunnels()

	// The ticket was single-use; issue a fresh one for the channel that closes with its parent.
	ticketPayload = hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "routed_parent_ticket",
	}, "network.tunnel.create_ticket.response")
	ticket, _ = ticketPayload["ticket"].(string)
	if ticket == "" {
		t.Fatalf("fresh ticket response = %+v", ticketPayload)
	}
	_ = openTunnelChannel("open_tunnel_parent", "tunnel-parent-channel")
	ownerSink := connectionSinkForClientID(t, srv, "routed-tunnel-close-owner")
	if err := owner.Close(websocket.StatusNormalClosure, "disconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, ownerSink)
	waitNoTunnels()
	waitForNoConnectionResources(t, srv)
}

func TestChildOwnedTunnelAndTicketRevokedWithParentCredential(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "child-cred-owner")
	_, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-child-cred",
		[]string{"daemon.read", "workspace.write"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-child-cred")
	parentSnapshot, ok := srv.connectionRegistry.snapshot(aliceSink)
	if !ok || parentSnapshot.Principal().CredentialID() == "" {
		t.Fatalf("parent context = %+v", parentSnapshot)
	}
	credentialID := parentSnapshot.Principal().CredentialID()
	opened := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "child_cred_open", "channelId": "child-cred-link",
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "alice-child-cred-tunnel", "clientType": "browser", "protocolVersion": 1,
	})
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(childHello),
	})
	_ = readHostRouteDataUntil(t, ctx, alice, routeID, isHostRouteServerInfo)

	activeResponse := sendRouteAwait(t, ctx, alice, routeID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_active_ticket",
	}, "network.tunnel.create_ticket.response")
	activeTicket, _ := activeResponse["ticket"].(string)
	pendingResponse := sendRouteAwait(t, ctx, alice, routeID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_pending_ticket",
	}, "network.tunnel.create_ticket.response")
	pendingTicket, _ := pendingResponse["ticket"].(string)
	if activeTicket == "" || pendingTicket == "" {
		t.Fatalf("child tickets = %+v / %+v", activeResponse, pendingResponse)
	}
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	if err := tunnelWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": activeTicket}))); err != nil {
		t.Fatal(err)
	}
	readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.credential.revoke.request", "requestId": "revoke_child_parent_cred",
		"credentialId": credentialID,
	})
	revoked := readUntilSessionType(t, ctx, owner, "access.credential.revoke.response", "")
	if revoked["requestId"] != "revoke_child_parent_cred" || revoked["revoked"] != true {
		t.Fatalf("credential revoke = %+v", revoked)
	}
	closeDone := make(chan error, 1)
	go func() {
		_, _, err := tunnelWS.Read(ctx)
		closeDone <- err
	}()
	select {
	case err := <-closeDone:
		if websocket.CloseStatus(err) != 4401 {
			t.Fatalf("child tunnel close = %v, want 4401", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child-owned tunnel remained open after parent credential revocation")
	}
	staleWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staleWS.CloseNow() })
	if err := staleWS.Write(ctx, websocket.MessageText, []byte(mustJSONForTest(map[string]any{"type": "tunnel_hello", "ticket": pendingTicket}))); err != nil {
		t.Fatal(err)
	}
	staleErr := readTopLevelType(t, ctx, staleWS, "tunnel_error")
	if staleErr["code"] != "invalid_ticket" && staleErr["code"] != "unauthorized" {
		t.Fatalf("child pending ticket after credential revoke = %+v", staleErr)
	}
	closed, _ := waitForWebSocketClose(ctx, alice)
	if closed != wsCloseAuthFailed {
		t.Fatalf("credential-revoked parent socket close = %d, want %d", closed, wsCloseAuthFailed)
	}
	waitForSinkReleased(t, srv, aliceSink)
	if count := srv.networkTunnel.activeSessionCount(); count != 0 {
		t.Fatalf("active tunnel sessions = %d after credential revoke", count)
	}
}

func TestHostLinkChildInheritsParentIdentityAndScope(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	projectA, workspaceA, err := srv.store.EnsureWorkspaceForCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	_, workspaceB, err := srv.store.EnsureWorkspaceForCwd(dirB)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agentA := store.AgentRecord{
		ID: "11111111-1111-4111-8111-111111111111", Provider: "pi", Cwd: dirA,
		WorkspaceID: workspaceA.WorkspaceID, Title: stringPtrForScope("Agent A"),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	agentB := store.AgentRecord{
		ID: "22222222-2222-4222-8222-222222222222", Provider: "pi", Cwd: dirB,
		WorkspaceID: workspaceB.WorkspaceID, Title: stringPtrForScope("Agent B"),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(agentA); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(agentB); err != nil {
		t.Fatal(err)
	}

	owner := dialOpenSession(t, ctx, wsURL, "inherit-owner")
	accountID, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-parent",
		[]string{"daemon.read", "workspace.read", "workspace.write", "access.manage"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-parent")
	aliceSessionID := srv.clientSessionID(aliceSink)
	if aliceSessionID == "" {
		t.Fatal("parent session has no id")
	}
	parentMessage, ok := srv.connectionRegistry.snapshot(aliceSink)
	if !ok {
		t.Fatal("parent connection has no session context")
	}
	parentPrincipal := parentMessage.Principal()
	if parentPrincipal.CredentialID() == "" || parentPrincipal.ProvenDevice() == nil {
		t.Fatalf("parent principal missing device identity: %+v", parentPrincipal)
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_alice_parent",
		"sessionId": aliceSessionID,
		"scope": map[string]any{
			"projectIds":   []any{projectA.ProjectID},
			"workspaceIds": []any{workspaceA.WorkspaceID},
			"pathPrefixes": []any{dirA},
		},
	})
	scoped := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", "")
	if scoped["requestId"] != "scope_alice_parent" || scoped["updated"] != true {
		t.Fatalf("scope response = %+v", scoped)
	}

	opened := hostRPCRequest(t, ctx, alice, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open_child", "channelId": "child-link",
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	if routeID == "" {
		t.Fatalf("open response = %+v", opened)
	}
	childHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "alice-child", "clientType": "browser", "protocolVersion": 1,
	})
	sendHostSurfaceFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(childHello),
	})
	_ = readHostRouteDataUntil(t, ctx, alice, routeID, isHostRouteServerInfo)

	srv.mu.Lock()
	channel := srv.hostLinkChannels[routeID]
	var virtualSink frameSink
	if channel != nil {
		virtualSink = channel.virtualSink
	}
	srv.mu.Unlock()
	if channel == nil || virtualSink == nil {
		t.Fatalf("host link channel %s was not admitted", routeID)
	}
	childContext, ok := srv.connectionRegistry.snapshot(virtualSink)
	if !ok || !childContext.Admitted() {
		t.Fatalf("child connection context = %+v, admitted=%v", childContext, childContext.Admitted())
	}
	childPrincipal := childContext.Principal()
	if childPrincipal.CredentialID() != parentPrincipal.CredentialID() {
		t.Fatalf("child credential = %q, want inherited %q", childPrincipal.CredentialID(), parentPrincipal.CredentialID())
	}
	if childPrincipal.AuthMethod() != parentPrincipal.AuthMethod() {
		t.Fatalf("child auth method = %q, want inherited %q", childPrincipal.AuthMethod(), parentPrincipal.AuthMethod())
	}
	childDevice := childPrincipal.ProvenDevice()
	parentDevice := parentPrincipal.ProvenDevice()
	if childDevice == nil || *childDevice != *parentDevice {
		t.Fatalf("child device = %+v, want inherited %+v", childDevice, parentDevice)
	}
	childScope := childPrincipal.Scope()
	if childScope == nil || len(childScope.ProjectIDs) != 1 || childScope.ProjectIDs[0] != projectA.ProjectID ||
		len(childScope.WorkspaceIDs) != 1 || childScope.WorkspaceIDs[0] != workspaceA.WorkspaceID ||
		len(childScope.PathPrefixes) != 1 {
		t.Fatalf("child scope = %+v, want parent scope %+v", childScope, parentPrincipal.Scope())
	}

	// The inherited scope still filters child resource access.
	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "fetch_workspaces_request", "requestId": "child_workspaces",
	})
	workspaces := readRouteSessionResponse(t, ctx, alice, routeID, "fetch_workspaces_response", "child_workspaces")
	entries, _ := workspaces["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("child workspaces = %+v, want only the in-scope workspace", workspaces)
	}
	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "fetch_agent_request", "requestId": "child_out_of_scope", "agentId": agentB.ID,
	})
	deniedAgent := readRouteSessionResponse(t, ctx, alice, routeID, "rpc_error", "child_out_of_scope")
	if deniedAgent["code"] != "access_denied" {
		t.Fatalf("child out-of-scope agent = %+v, want access_denied", deniedAgent)
	}

	// Cross-host tunnels cannot escape a scoped parent or its child.
	sendSessionFrame(t, ctx, alice, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "parent_ticket",
	})
	parentTicket := readUntilSessionType(t, ctx, alice, "rpc_error", "")
	if parentTicket["requestId"] != "parent_ticket" || parentTicket["code"] != "access_denied" {
		t.Fatalf("scoped parent tunnel ticket = %+v, want access_denied", parentTicket)
	}
	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "child_ticket",
	})
	deniedTicket := readRouteSessionResponse(t, ctx, alice, routeID, "rpc_error", "child_ticket")
	if deniedTicket["code"] != "access_denied" {
		t.Fatalf("child scoped tunnel ticket = %+v, want access_denied", deniedTicket)
	}
	sendSessionFrame(t, ctx, alice, map[string]any{
		"type": "hosts.route.open.request", "requestId": "parent_route",
		"serverId": "srv_any", "scopeId": "scoped",
	})
	parentRoute := readUntilSessionType(t, ctx, alice, "rpc_error", "")
	if parentRoute["requestId"] != "parent_route" || parentRoute["code"] != "access_denied" {
		t.Fatalf("scoped parent route open = %+v, want access_denied", parentRoute)
	}

	// The child session advertises the inherited account/device identity in Devices.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_child", "includeInternal": true,
	})
	clients := readUntilSessionType(t, ctx, owner, "daemon.clients.list.response", "")
	var childSession map[string]any
	for _, raw := range clients["sessions"].([]any) {
		row, _ := raw.(map[string]any)
		if row == nil || row["viaSessionId"] != aliceSessionID {
			continue
		}
		if row["deviceKey"] == "client:"+accountID+":alice-child" {
			childSession = row
			break
		}
	}
	if childSession == nil {
		t.Fatalf("child session not listed: %+v", clients["sessions"])
	}
	if childSession["accountId"] != accountID || childSession["credentialId"] != parentPrincipal.CredentialID() ||
		childSession["authMethod"] != parentPrincipal.AuthMethod() {
		t.Fatalf("child session identity = %+v, want account %s credential %s auth %s",
			childSession, accountID, parentPrincipal.CredentialID(), parentPrincipal.AuthMethod())
	}

	// Inheriting the proven device lets the child pass the remote policy-change guard.
	sendRouteSessionFrame(t, ctx, alice, routeID, map[string]any{
		"type": "access.policy.set.request", "requestId": "child_protect", "mode": "protected",
	})
	policy := readRouteSessionResponse(t, ctx, alice, routeID, "access.policy.set.response", "child_protect")
	if policy["error"] != nil {
		t.Fatalf("child policy set = %+v, want inherited proven device to pass guard", policy)
	}
}
