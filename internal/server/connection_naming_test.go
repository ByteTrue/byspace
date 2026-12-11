package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

// The protocol names a connection, not a client: the hello carries connectionId, the heartbeat is
// connection_heartbeat, a control acknowledgement names the connection, and the identity a
// connection gives its optimistic message travels as messageId. These tests drive the daemon over
// the socket a door opens, because the app and the daemon ship together and a name that only one
// side knows breaks every connection.

// dialDaemonSocket opens the WebSocket a door opens, before any hello.
func dialDaemonSocket(t *testing.T, srv *Server) (context.Context, *websocket.Conn) {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ctx, ws
}

// helloFrameFor is the handshake a door sends.
func helloFrameFor(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal hello: %v", err)
	}
	return raw
}

// dialNamedConnection opens the socket a door opens and completes the handshake by naming the
// connection.
func dialNamedConnection(t *testing.T, srv *Server, connectionID string) (context.Context, *websocket.Conn) {
	t.Helper()
	ctx, ws := dialDaemonSocket(t, srv)
	hello := helloFrameFor(t, map[string]any{
		"type":            "hello",
		"connectionId":    connectionID,
		"protocolVersion": WSProtocolVersion,
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ctx, ws
}

// A hello names the connection. A hello that still names a client is refused: there is one name,
// and no second one to accept.
func TestHelloNamesTheConnection(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))

	ctx, ws := dialDaemonSocket(t, srv)
	hello := helloFrameFor(t, map[string]any{
		"type":            "hello",
		"connectionId":    "conn_hello",
		"protocolVersion": WSProtocolVersion,
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	if info := readUntilSessionType(t, ctx, ws, "status", "server_info"); info["serverId"] != srv.ServerID() {
		t.Fatalf("a hello that names the connection was answered with %+v", info)
	}

	retiredCtx, retired := dialDaemonSocket(t, srv)
	retiredHello := helloFrameFor(t, map[string]any{
		"type":            "hello",
		"clientId":        "conn_retired",
		"clientType":      "mobile",
		"protocolVersion": WSProtocolVersion,
	})
	if err := retired.Write(retiredCtx, websocket.MessageText, retiredHello); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := retired.Read(retiredCtx)
		if err != nil {
			// The daemon closed the socket: a hello that names no connection is not a connection.
			return
		}
		if _, ok := matchSessionFrame(data, "status", "server_info"); ok {
			t.Fatal("a hello that names a client was answered with server_info")
		}
	}
}

// newNamingTestDaemon builds an isolated daemon whose mock provider runs in-process, so a prompt
// needs no binary to spawn.
func newNamingTestDaemon(t *testing.T) *Server {
	t.Helper()
	t.Setenv("BYSPACE_NODE_ENV", "development")
	return newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
}

// readAttentionUntil reads frames until an attention request the predicate accepts arrives.
func readAttentionUntil(t *testing.T, ctx context.Context, ws *websocket.Conn, accept func(map[string]any) bool) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for agent_attention_required: %v", err)
		}
		if payload, ok := matchSessionFrame(data, "agent_attention_required", ""); ok && accept(payload) {
			return payload
		}
	}
}

// The heartbeat a connection sends is connection_heartbeat, and it is what records presence. The
// retired name records nothing: a connection that never reported is absent, so it is never the one
// the attention plan picks for the in-app notice.
func TestConnectionHeartbeatRecordsPresence(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
	presentCtx, present := dialNamedConnection(t, srv, "conn_present")
	retiredCtx, retired := dialNamedConnection(t, srv, "conn_retired")

	beat := func(messageType string) map[string]any {
		return map[string]any{
			"type":              messageType,
			"focusedAgentId":    "agt_other",
			"focusedTerminalId": nil,
			"lastActivityAt":    time.Now().UTC().Format(time.RFC3339Nano),
			"appVisible":        true,
		}
	}
	sendSessionFrame(t, presentCtx, present, beat("connection_heartbeat"))
	sendSessionFrame(t, retiredCtx, retired, beat("client_heartbeat"))

	// The heartbeat is dispatched off the read loop, so the attention request repeats until the
	// connection that reported presence is the one the plan picks.
	stop := make(chan struct{})
	broadcasts := make(chan struct{})
	go func() {
		defer close(broadcasts)
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			srv.broadcastAgentAttention(
				store.AgentRecord{ID: "agt_a", WorkspaceID: "wks_1", Provider: "mock"},
				AttentionReasonFinished,
				time.Now().UTC().Format(time.RFC3339Nano),
			)
		}
	}()
	defer func() {
		close(stop)
		<-broadcasts
	}()

	notifying := readAttentionUntil(t, presentCtx, present, func(payload map[string]any) bool {
		return payload["shouldNotify"] == true
	})
	notifiedAt, err := time.Parse(time.RFC3339Nano, notifying["timestamp"].(string))
	if err != nil {
		t.Fatalf("attention frame carried no timestamp: %+v", notifying)
	}
	quiet := readAttentionUntil(t, retiredCtx, retired, func(payload map[string]any) bool {
		at, parseErr := time.Parse(time.RFC3339Nano, payload["timestamp"].(string))
		return parseErr == nil && !at.Before(notifiedAt)
	})
	if quiet["shouldNotify"] != false {
		t.Fatalf("the retired heartbeat name still records presence: %+v", quiet)
	}
}

// A restart or stop acknowledgement names the connection it answers.
func TestControlAcknowledgementNamesTheConnection(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
	ctx, ws := dialNamedConnection(t, srv, "conn_control")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "restart_server_request",
		"requestId": "req_restart_naming",
		"reason":    "naming",
	})
	ack := readUntilSessionType(t, ctx, ws, "status", "restart_requested")
	if _, named := ack["connectionId"]; !named {
		t.Fatalf("the acknowledgement named no connection: %+v", ack)
	}
	if _, retired := ack["clientId"]; retired {
		t.Fatalf("the acknowledgement still names a client: %+v", ack)
	}
	select {
	case <-srv.ControlRequests():
	case <-time.After(2 * time.Second):
		t.Fatal("the restart never reached the process owner")
	}
}

// readAgentCreated waits for the creation answer and reports what the daemon refused with.
func readAgentCreated(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for status(agent_created): %v", err)
		}
		if payload, ok := matchSessionFrame(data, "status", "agent_created"); ok {
			return payload
		}
		if payload, ok := matchSessionFrame(data, "status", "agent_create_failed"); ok {
			t.Fatalf("the daemon refused the creation: %+v", payload)
		}
	}
}

// userRowsOf reads the user rows a timeline fetch answers with.
func userRowsOf(t *testing.T, ctx context.Context, ws *websocket.Conn, agentID, requestID string) []map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "fetch_agent_timeline_request",
		"requestId": requestID,
		"agentId":   agentID,
	})
	resp := readUntilSessionType(t, ctx, ws, "fetch_agent_timeline_response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("timeline fetch failed: %s", errText)
	}
	entries, _ := resp["entries"].([]any)
	rows := make([]map[string]any, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		item, ok := entry["item"].(map[string]any)
		if !ok || item["type"] != "user_message" {
			continue
		}
		rows = append(rows, item)
	}
	return rows
}

// optimisticIdentities lists the optimistic-message identities the rows carry.
func optimisticIdentities(rows []map[string]any) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if id, ok := row["optimisticMessageId"].(string); ok {
			out = append(out, id)
		}
	}
	return out
}

func assertNoRetiredRowField(t *testing.T, rows []map[string]any) {
	t.Helper()
	for _, row := range rows {
		if _, retired := row["clientMessageId"]; retired {
			t.Fatalf("a user row still carries clientMessageId: %+v", row)
		}
	}
}

// The identity a connection gives its optimistic message travels as messageId, and the row the
// daemon writes for it echoes that identity as optimisticMessageId next to the row's own messageId.
func TestSubmittedPromptRowEchoesTheOptimisticMessageIdentity(t *testing.T) {
	srv := newNamingTestDaemon(t)
	ctx, ws := dialNamedConnection(t, srv, "conn_prompt")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":          "create_agent_request",
		"requestId":     "req_create_opt",
		"messageId":     "opt-1",
		"initialPrompt": "start work",
		"config":        map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	created := readAgentCreated(t, ctx, ws)
	agentID, _ := created["agentId"].(string)
	if agentID == "" {
		t.Fatalf("creation answered with no agent: %+v", created)
	}

	rows := userRowsOf(t, ctx, ws, agentID, "req_timeline_opt")
	assertNoRetiredRowField(t, rows)
	if !slices.Contains(optimisticIdentities(rows), "opt-1") {
		t.Fatalf("no user row echoed the optimistic identity: %+v", rows)
	}
}

// A request that still names the retired field is not read: the daemon writes no row carrying it.
func TestRetiredOptimisticIdentityFieldIsNotRead(t *testing.T) {
	srv := newNamingTestDaemon(t)
	ctx, ws := dialNamedConnection(t, srv, "conn_retired_identity")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":            "create_agent_request",
		"requestId":       "req_create_retired",
		"clientMessageId": "legacy-1",
		"initialPrompt":   "start work",
		"config":          map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	created := readAgentCreated(t, ctx, ws)
	agentID, _ := created["agentId"].(string)
	if agentID == "" {
		t.Fatalf("creation answered with no agent: %+v", created)
	}

	rows := userRowsOf(t, ctx, ws, agentID, "req_timeline_retired")
	assertNoRetiredRowField(t, rows)
	if slices.Contains(optimisticIdentities(rows), "legacy-1") {
		t.Fatalf("the retired field was read as the optimistic identity: %+v", rows)
	}
}

// A prompt sent to an existing agent carries its optimistic identity in messageId too.
func TestSendAgentMessageReadsMessageIdAsTheOptimisticIdentity(t *testing.T) {
	srv := newNamingTestDaemon(t)
	ctx, ws := dialNamedConnection(t, srv, "conn_send")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "create_agent_request",
		"requestId": "req_create_send",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	created := readAgentCreated(t, ctx, ws)
	agentID, _ := created["agentId"].(string)
	if agentID == "" {
		t.Fatalf("creation answered with no agent: %+v", created)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "send_agent_message_request",
		"requestId": "req_send_opt",
		"agentId":   agentID,
		"text":      "keep going",
		"messageId": "opt-2",
	})
	readUntilSessionType(t, ctx, ws, "send_agent_message_response", "")

	rows := userRowsOf(t, ctx, ws, agentID, "req_timeline_send")
	assertNoRetiredRowField(t, rows)
	if !slices.Contains(optimisticIdentities(rows), "opt-2") {
		t.Fatalf("no user row echoed the optimistic identity: %+v", rows)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":            "send_agent_message_request",
		"requestId":       "req_send_retired",
		"agentId":         agentID,
		"text":            "and again",
		"clientMessageId": "legacy-2",
	})
	readUntilSessionType(t, ctx, ws, "send_agent_message_response", "")

	rows = userRowsOf(t, ctx, ws, agentID, "req_timeline_send_retired")
	assertNoRetiredRowField(t, rows)
	if slices.Contains(optimisticIdentities(rows), "legacy-2") {
		t.Fatalf("the retired field was read as the optimistic identity: %+v", rows)
	}
}
