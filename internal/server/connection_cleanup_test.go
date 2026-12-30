package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// hostLinkAccountingForSink reports the shared flow and parent-output bytes currently reserved by
// one sink. Both maps are keyed by the physical parent sink, so a leak is attributed to the
// connection that owns it rather than to the virtual channel.
func hostLinkAccountingForSink(srv *Server, sink frameSink) (flowBytes, outputBytes int64) {
	srv.hostLinkFlowMu.Lock()
	flowBytes = srv.hostLinkFlowBytes[sink]
	srv.hostLinkFlowMu.Unlock()
	srv.hostLinkOutputMu.Lock()
	outputBytes = srv.hostLinkOutputBytes[sink]
	srv.hostLinkOutputMu.Unlock()
	return flowBytes, outputBytes
}

// connectionTablesSnapshot counts every server table keyed by a connection.
func connectionTablesSnapshot(srv *Server) map[string]int {
	srv.mu.Lock()
	snapshot := map[string]int{
		"connections":                  len(srv.connections),
		"timelineViews":                len(srv.timelineViews),
		"directorySyncSinks":           len(srv.directorySyncSinks),
		"directorySubscribers":         len(srv.directorySubscribers),
		"terminalDirectorySubscribers": len(srv.terminalDirectorySubscribers),
		"terminalUnsubscribers":        len(srv.terminalUnsubscribers),
		"terminalDelivered":            len(srv.terminalDelivered),
		"connectionPresence":           len(srv.connectionPresence),
		"sinkPermissions":              len(srv.sinkPermissions),
		"sinkAgentIDs":                 len(srv.sinkAgentIDs),
		"sinkAuthMethods":              len(srv.sinkAuthMethods),
		"sinkClients":                  len(srv.sinkClients),
		"clientSubscriptions":          len(srv.clientSubscriptions),
		"sinkTransports":               len(srv.sinkTransports),
		"sinkRemoteIPs":                len(srv.sinkRemoteIPs),
		"sinkLocalEndpoints":           len(srv.sinkLocalEndpoints),
		"sinkUserAgents":               len(srv.sinkUserAgents),
		"sinkProducers":                len(srv.sinkProducers),
		"sinkSourceIDs":                len(srv.sinkSourceIDs),
		"sinkPermissionCeilings":       len(srv.sinkPermissionCeilings),
		"ownerSinks":                   len(srv.ownerSinks),
		"accessSubscriptions":          len(srv.accessSubscriptions),
		"sinkScopes":                   len(srv.sinkScopes),
		"sinkAccountIDs":               len(srv.sinkAccountIDs),
		"sinkCredentialIDs":            len(srv.sinkCredentialIDs),
		"sinkProvenDevices":            len(srv.sinkProvenDevices),
		"pendingChallenges":            len(srv.pendingChallenges),
		"hostsSubscriptions":           len(srv.hostsSubscriptions),
		"sinkRouted":                   len(srv.sinkRouted),
		"sinkServesHostLink":           len(srv.sinkServesHostLink),
		"tunnelSessions":               len(srv.tunnelSessions),
		"tunnelExposureSubscriptions":  len(srv.tunnelExposureSubscriptions),
		"mcpStatusSubscriptions":       len(srv.mcpStatusSubscriptions),
		"mcpAccessSubscriptions":       len(srv.mcpAccessSubscriptions),
		"relayAuthPending":             len(srv.relayAuthPending_),
		"relayPasswordAuthed":          len(srv.relayPasswordAuthed),
		"labelSubscribers":             len(srv.labelSubscribers),
		"fileSubs":                     len(srv.fileSubs),
		"diffSubs":                     len(srv.diffSubs),
		"diffSent":                     len(srv.diffSent),
		"hostRoutes":                   len(srv.hostRoutes),
		"hostLinkChannels":             len(srv.hostLinkChannels),
	}
	srv.mu.Unlock()
	srv.hostLinkFlowMu.Lock()
	snapshot["hostLinkFlowBytes"] = len(srv.hostLinkFlowBytes)
	srv.hostLinkFlowMu.Unlock()
	srv.hostLinkOutputMu.Lock()
	snapshot["hostLinkOutputBytes"] = len(srv.hostLinkOutputBytes)
	srv.hostLinkOutputMu.Unlock()
	return snapshot
}

// servedSinkResources lists every connection-owned table that still points at sink.
func servedSinkResources(srv *Server, sink frameSink) []string {
	if sink == nil {
		return []string{"<nil sink>"}
	}
	srv.mu.Lock()
	var held []string
	if _, ok := srv.connections[sink]; ok {
		held = append(held, "connections")
	}
	if _, ok := srv.timelineViews[sink]; ok {
		held = append(held, "timelineViews")
	}
	if _, ok := srv.directorySyncSinks[sink]; ok {
		held = append(held, "directorySyncSinks")
	}
	if _, ok := srv.directorySubscribers[sink]; ok {
		held = append(held, "directorySubscribers")
	}
	if _, ok := srv.terminalDirectorySubscribers[sink]; ok {
		held = append(held, "terminalDirectorySubscribers")
	}
	if _, ok := srv.terminalUnsubscribers[sink]; ok {
		held = append(held, "terminalUnsubscribers")
	}
	if _, ok := srv.terminalDelivered[sink]; ok {
		held = append(held, "terminalDelivered")
	}
	if _, ok := srv.connectionPresence[sink]; ok {
		held = append(held, "connectionPresence")
	}
	if _, ok := srv.sinkPermissions[sink]; ok {
		held = append(held, "sinkPermissions")
	}
	if _, ok := srv.sinkAgentIDs[sink]; ok {
		held = append(held, "sinkAgentIDs")
	}
	if _, ok := srv.sinkAuthMethods[sink]; ok {
		held = append(held, "sinkAuthMethods")
	}
	if _, ok := srv.sinkClients[sink]; ok {
		held = append(held, "sinkClients")
	}
	if _, ok := srv.clientSubscriptions[sink]; ok {
		held = append(held, "clientSubscriptions")
	}
	if _, ok := srv.sinkTransports[sink]; ok {
		held = append(held, "sinkTransports")
	}
	if _, ok := srv.sinkRemoteIPs[sink]; ok {
		held = append(held, "sinkRemoteIPs")
	}
	if _, ok := srv.sinkLocalEndpoints[sink]; ok {
		held = append(held, "sinkLocalEndpoints")
	}
	if _, ok := srv.sinkUserAgents[sink]; ok {
		held = append(held, "sinkUserAgents")
	}
	if _, ok := srv.sinkProducers[sink]; ok {
		held = append(held, "sinkProducers")
	}
	if _, ok := srv.sinkSourceIDs[sink]; ok {
		held = append(held, "sinkSourceIDs")
	}
	if _, ok := srv.sinkPermissionCeilings[sink]; ok {
		held = append(held, "sinkPermissionCeilings")
	}
	if _, ok := srv.ownerSinks[sink]; ok {
		held = append(held, "ownerSinks")
	}
	if _, ok := srv.accessSubscriptions[sink]; ok {
		held = append(held, "accessSubscriptions")
	}
	if _, ok := srv.sinkScopes[sink]; ok {
		held = append(held, "sinkScopes")
	}
	if _, ok := srv.sinkAccountIDs[sink]; ok {
		held = append(held, "sinkAccountIDs")
	}
	if _, ok := srv.sinkCredentialIDs[sink]; ok {
		held = append(held, "sinkCredentialIDs")
	}
	if _, ok := srv.sinkProvenDevices[sink]; ok {
		held = append(held, "sinkProvenDevices")
	}
	if _, ok := srv.pendingChallenges[sink]; ok {
		held = append(held, "pendingChallenges")
	}
	if _, ok := srv.hostsSubscriptions[sink]; ok {
		held = append(held, "hostsSubscriptions")
	}
	if _, ok := srv.sinkRouted[sink]; ok {
		held = append(held, "sinkRouted")
	}
	if _, ok := srv.sinkServesHostLink[sink]; ok {
		held = append(held, "sinkServesHostLink")
	}
	if _, ok := srv.tunnelSessions[sink]; ok {
		held = append(held, "tunnelSessions")
	}
	if _, ok := srv.tunnelExposureSubscriptions[sink]; ok {
		held = append(held, "tunnelExposureSubscriptions")
	}
	if _, ok := srv.mcpStatusSubscriptions[sink]; ok {
		held = append(held, "mcpStatusSubscriptions")
	}
	if _, ok := srv.mcpAccessSubscriptions[sink]; ok {
		held = append(held, "mcpAccessSubscriptions")
	}
	if _, ok := srv.relayAuthPending_[sink]; ok {
		held = append(held, "relayAuthPending")
	}
	if _, ok := srv.relayPasswordAuthed[sink]; ok {
		held = append(held, "relayPasswordAuthed")
	}
	if _, ok := srv.labelSubscribers[sink]; ok {
		held = append(held, "labelSubscribers")
	}
	for id, sub := range srv.fileSubs {
		if sub.sink == sink {
			held = append(held, "fileSubs:"+id.id)
		}
	}
	for id, sub := range srv.diffSubs {
		if sub.sink == sink {
			held = append(held, "diffSubs:"+id)
			if _, ok := srv.diffSent[id]; ok {
				held = append(held, "diffSent:"+id)
			}
		}
	}
	for id, route := range srv.hostRoutes {
		if route.sink == sink {
			held = append(held, "hostRoutes:"+id)
		}
	}
	for id, channel := range srv.hostLinkChannels {
		if channel.parentSink == sink || frameSink(channel.virtualSink) == sink {
			held = append(held, "hostLinkChannels:"+id)
		}
	}
	for id, session := range srv.clientSessions {
		if session != nil && session.Sinks[sink] {
			held = append(held, "clientSessions:"+id)
		}
	}
	srv.mu.Unlock()
	if flowBytes, outputBytes := hostLinkAccountingForSink(srv, sink); flowBytes > 0 || outputBytes > 0 {
		if flowBytes > 0 {
			held = append(held, fmt.Sprintf("hostLinkFlowBytes:%d", flowBytes))
		}
		if outputBytes > 0 {
			held = append(held, fmt.Sprintf("hostLinkOutputBytes:%d", outputBytes))
		}
	}
	return held
}

func cleanupTestHeld(held []string, prefix string) bool {
	for _, name := range held {
		if name == prefix || strings.HasPrefix(name, prefix+":") {
			return true
		}
	}
	return false
}

func waitForSinkReleased(t *testing.T, srv *Server, sink frameSink) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var held []string
	for {
		held = servedSinkResources(srv, sink)
		if len(held) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("connection sink still holds resources after disconnect: %v", held)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForNoConnectionResources(t *testing.T, srv *Server) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		nonzero := map[string]int{}
		for name, count := range connectionTablesSnapshot(srv) {
			if count != 0 {
				nonzero[name] = count
			}
		}
		if len(nonzero) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("connection resources remain after every connection closed: %v", nonzero)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForSinkResources(t *testing.T, srv *Server, sink frameSink, required ...string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var missing []string
	for {
		held := servedSinkResources(srv, sink)
		missing = missing[:0]
		for _, name := range required {
			if !cleanupTestHeld(held, name) {
				missing = append(missing, name)
			}
		}
		if len(missing) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("connection sink never registered %v; held=%v", missing, held)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func soleConnectionSink(t *testing.T, srv *Server) frameSink {
	t.Helper()
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.connections) != 1 {
		t.Fatalf("connections = %d, want exactly one live connection", len(srv.connections))
	}
	for sink := range srv.connections {
		return sink
	}
	return nil
}

func activeConnectionSinks(srv *Server) []frameSink {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	sinks := make([]frameSink, 0, len(srv.connections))
	for sink := range srv.connections {
		sinks = append(sinks, sink)
	}
	return sinks
}

func connectionSinkForClientID(t *testing.T, srv *Server, clientID string) frameSink {
	t.Helper()
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for sink, meta := range srv.sinkClients {
		if meta != nil && meta.ClientID == clientID && srv.connections[sink] {
			return sink
		}
	}
	t.Fatalf("no connected sink for client %q", clientID)
	return nil
}

func assertNoConnectionResources(t *testing.T, srv *Server) {
	t.Helper()
	if sinks := activeConnectionSinks(srv); len(sinks) != 0 {
		t.Fatalf("connections still registered: %d", len(sinks))
	}
	nonzero := map[string]int{}
	for name, count := range connectionTablesSnapshot(srv) {
		if count != 0 {
			nonzero[name] = count
		}
	}
	if len(nonzero) != 0 {
		t.Fatalf("connection resources remain: %v", nonzero)
	}
}

// writeBarrierConn is a controlled local socket that blocks one selected server write until the
// peer closes, modelling a full TCP send buffer while keeping the reservation deterministic.
type writeBarrierConn struct {
	net.Conn
	mu               sync.Mutex
	armed            bool
	marker           []byte
	attempted        chan struct{}
	attemptedOnce    sync.Once
	readFailed       chan struct{}
	readFailedOnce   sync.Once
	finishRouteClose chan struct{}
}

func newWriteBarrierConn(conn net.Conn) *writeBarrierConn {
	return &writeBarrierConn{
		Conn:             conn,
		attempted:        make(chan struct{}),
		readFailed:       make(chan struct{}),
		finishRouteClose: make(chan struct{}),
	}
}

func (c *writeBarrierConn) arm(marker string) {
	c.mu.Lock()
	c.armed = true
	c.marker = []byte(marker)
	c.mu.Unlock()
}

func (c *writeBarrierConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return n, err
		}
		c.readFailedOnce.Do(func() { close(c.readFailed) })
	}
	return n, err
}

func (c *writeBarrierConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	armed := c.armed
	marker := append([]byte(nil), c.marker...)
	c.mu.Unlock()
	if armed && bytes.Contains(p, marker) {
		c.attemptedOnce.Do(func() { close(c.attempted) })
		<-c.readFailed
		return 0, io.ErrClosedPipe
	}
	n, err := c.Conn.Write(p)
	if err == nil && bytes.Contains(p, []byte("hosts.route.closed")) {
		// The peer can read this frame before Write returns to the WebSocket.
		select {
		case <-c.finishRouteClose:
		case <-c.readFailed:
		}
	}
	return n, err
}

func (c *writeBarrierConn) Close() error {
	c.readFailedOnce.Do(func() { close(c.readFailed) })
	return c.Conn.Close()
}

type writeBarrierListener struct {
	net.Listener
	accepted chan *writeBarrierConn
}

func newWriteBarrierListener(inner net.Listener) *writeBarrierListener {
	return &writeBarrierListener{Listener: inner, accepted: make(chan *writeBarrierConn, 4)}
}

func (l *writeBarrierListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	wrapped := newWriteBarrierConn(conn)
	l.accepted <- wrapped
	return wrapped, nil
}

func (l *writeBarrierListener) waitAccepted(ctx context.Context) (*writeBarrierConn, error) {
	select {
	case conn := <-l.accepted:
		return conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func subscriptionRaw(t *testing.T, message map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sendSessionAwait(t *testing.T, ctx context.Context, conn *websocket.Conn, message map[string]any, wantType string) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, conn, message)
	return readUntilSessionType(t, ctx, conn, wantType, "")
}

func subscribeConnectionResources(t *testing.T, ctx context.Context, conn *websocket.Conn, suffix, termID, repo string, watched string) {
	t.Helper()
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "project.list.request", "requestId": "project_" + suffix,
		"sync": map[string]any{},
	}, "project.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "agent.list.request", "requestId": "agents_" + suffix,
		"scope": "active", "subscribe": map[string]any{},
	}, "agent.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "workspace.list.request", "requestId": "workspaces_" + suffix,
		"subscribe": map[string]any{},
	}, "workspace.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "terminal.list.subscribe.request", "requestId": "terminal_list_" + suffix, "cwd": repo,
	}, "terminal.list.subscribe.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.list.request", "requestId": "label_" + suffix,
		"subscribe": map[string]any{"subscriptionId": "label_sub_" + suffix},
	}, "workspace.label.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "fs.file.subscribe.request", "requestId": "file_" + suffix,
		"subscriptionId": "file_sub_" + suffix, "cwd": filepath.Dir(watched), "path": filepath.Base(watched),
	}, "fs.file.subscribe.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "checkout.diff.subscribe.request", "requestId": "diff_" + suffix,
		"subscriptionId": "diff_sub_" + suffix, "cwd": repo,
		"compare": map[string]any{"mode": "uncommitted"},
	}, "checkout.diff.subscribe.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "terminal.subscribe.request", "requestId": "terminal_" + suffix,
		"terminalId": termID, "restore": map[string]any{"mode": "live"},
	}, "terminal.subscribe.response")
	mcp := sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "mcp_server.get_status.request", "requestId": "mcp_" + suffix, "observe": true,
	}, "mcp_server.get_status.response")
	if id, _ := mcp["subscriptionId"].(string); id == "" {
		t.Fatalf("MCP observe response missing subscriptionId: %+v", mcp)
	}
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "tunnel.exposures.list.request", "requestId": "tunnel_" + suffix, "observe": true,
	}, "tunnel.exposures.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_" + suffix, "observe": true,
	}, "daemon.clients.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "hosts.list.request", "requestId": "hosts_" + suffix, "observe": true,
	}, "hosts.list.response")
	_ = sendSessionAwait(t, ctx, conn, map[string]any{
		"type": "access.accounts.list.request", "requestId": "access_" + suffix, "observe": true,
	}, "access.accounts.list.response")
}

var connectionCleanupRequiredResources = []string{
	"directorySyncSinks",
	"directorySubscribers",
	"terminalDirectorySubscribers",
	"labelSubscribers",
	"terminalUnsubscribers",
	"terminalDelivered",
	"fileSubs",
	"diffSubs",
	"mcpStatusSubscriptions",
	"clientSubscriptions",
	"hostsSubscriptions",
	"tunnelExposureSubscriptions",
	"accessSubscriptions",
	"sinkPermissions",
}

// A sink can be absent from every table before its out-of-lock callbacks run.
// Wait for the unsubscribe itself and keep counting duplicate invocations.
func registerCleanupProbe(t *testing.T, ctx context.Context, srv *Server, sink frameSink, id string) func() {
	t.Helper()
	var calls atomic.Int32
	done := make(chan struct{})
	if !srv.registerTerminalSubscription(sink, id, func() {
		if calls.Add(1) == 1 {
			close(done)
		}
	}) {
		t.Fatalf("terminal cleanup probe %s was not registered", id)
	}
	return func() {
		t.Helper()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("terminal cleanup probe %s did not run: %v", id, ctx.Err())
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("terminal cleanup probe %s ran %d times, want 1", id, got)
		}
	}
}

// Revoking a connection must release every resource through the same idempotent exit path as a
// normal disconnect. Repeated cleanup after eviction must not rerun callbacks, and a fresh
// connection must recover cleanly.
func TestEvictedConnectionReleasesConnectionResources(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "tracked.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "tracked.txt", "one\ntwo\n")
	watched := filepath.Join(t.TempDir(), "watched.txt")
	if err := os.WriteFile(watched, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newIsolatedTestServer(t, home)
	close(srv.pollStop)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	shell, shellArgs := tokenWritingShell(t)

	owner := dialOpenSession(t, ctx, wsURL, "evict-owner")
	victim := dialOpenSession(t, ctx, wsURL, "evict-victim")
	victimSink := connectionSinkForClientID(t, srv, "evict-victim")
	victimSessionID := srv.clientSessionID(victimSink)
	if victimSessionID == "" {
		t.Fatal("victim session has no id")
	}
	termID := createTerminal(t, ctx, owner, repo, shell, shellArgs)
	subscribeConnectionResources(t, ctx, victim, "0", termID, repo, watched)
	waitForSinkResources(t, srv, victimSink, connectionCleanupRequiredResources...)
	checkVictim := registerCleanupProbe(t, ctx, srv, victimSink, "evict_probe")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.evict.request", "requestId": "evict_1", "sessionId": victimSessionID,
	})
	evicted := readUntilSessionType(t, ctx, owner, "access.session.evict.response", "")
	if evicted["requestId"] != "evict_1" || evicted["evicted"] != float64(1) {
		t.Fatalf("evict response = %+v", evicted)
	}
	waitForSinkReleased(t, srv, victimSink)
	checkVictim()
	if _, ok := srv.connectionRegistry.snapshot(victimSink); ok {
		t.Fatal("evicted sink still has a session context")
	}
	for {
		_, _, err := victim.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != wsCloseAuthFailed {
			t.Fatalf("evicted socket close = %v, want 4401", websocket.CloseStatus(err))
		}
		break
	}

	// Repeating the exit path after eviction is a no-op and cannot resurrect or rerun cleanup.
	srv.cleanupConnection(victimSink)
	srv.cleanupConnection(victimSink)
	checkVictim()
	if held := servedSinkResources(srv, victimSink); len(held) != 0 {
		t.Fatalf("duplicate cleanup resurrected evicted resources: %v", held)
	}

	// A fresh connection with the same client identity recovers with a new context.
	recovered := dialOpenSession(t, ctx, wsURL, "evict-victim")
	sendSessionFrame(t, ctx, recovered, map[string]any{
		"type": "workspace.list.request", "requestId": "recovered_after_evict",
	})
	recoveredResp := readUntilSessionType(t, ctx, recovered, "workspace.list.response", "")
	if recoveredResp["requestId"] != "recovered_after_evict" {
		t.Fatalf("recovered response = %+v", recoveredResp)
	}
	recoveredSink := connectionSinkForClientID(t, srv, "evict-victim")
	if err := recovered.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close recovered client: %v", err)
	}
	waitForSinkReleased(t, srv, recoveredSink)
	ownerSink := connectionSinkForClientID(t, srv, "evict-owner")
	if err := owner.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close owner: %v", err)
	}
	waitForSinkReleased(t, srv, ownerSink)
	waitForNoConnectionResources(t, srv)
}

// A real client connect/subscribe/disconnect must release every table and callback the
// connection owns, including when a handler starts after the socket is already gone.
func TestRealClientDisconnectReleasesConnectionResources(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "tracked.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "tracked.txt", "one\ntwo\n")
	watched := filepath.Join(t.TempDir(), "watched.txt")
	if err := os.WriteFile(watched, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newIsolatedTestServer(t, home)
	// The background poller is a fallback for orphaned subscriptions; disconnect cleanup must
	// not depend on waiting for its next tick.
	close(srv.pollStop)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	shell, shellArgs := tokenWritingShell(t)

	dial := func(clientID string) *websocket.Conn {
		t.Helper()
		conn := dialOpenSession(t, ctx, wsURL, clientID)
		return conn
	}

	first := dial("cleanup-real-0")
	firstSink := soleConnectionSink(t, srv)
	termID := createTerminal(t, ctx, first, repo, shell, shellArgs)
	subscribeConnectionResources(t, ctx, first, "0", termID, repo, watched)
	waitForSinkResources(t, srv, firstSink, connectionCleanupRequiredResources...)
	checkFirst := registerCleanupProbe(t, ctx, srv, firstSink, "real_probe_0")
	srv.mu.Lock()
	if len(srv.diffSent) != 1 {
		srv.mu.Unlock()
		t.Fatalf("diffSent = %d, want one active diff subscription", len(srv.diffSent))
	}
	srv.mu.Unlock()

	if err := first.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close first client: %v", err)
	}
	waitForSinkReleased(t, srv, firstSink)
	checkFirst()
	waitForNoConnectionResources(t, srv)

	// A handler that starts after the socket was torn down must not re-register a stale sink.
	lateSink := &recordingSink{}
	lateCtx, lateCancel := context.WithTimeout(context.Background(), 3*time.Second)
	lateMessages := []map[string]any{
		{"type": "workspace.label.list.request", "requestId": "late_label", "subscribe": map[string]any{"subscriptionId": "late_label_sub"}},
		{"type": "project.list.request", "requestId": "late_project", "sync": map[string]any{}},
		{"type": "agent.list.request", "requestId": "late_agents", "scope": "active", "subscribe": map[string]any{}},
		{"type": "workspace.list.request", "requestId": "late_workspaces", "subscribe": map[string]any{}},
		{"type": "terminal.list.subscribe.request", "requestId": "late_terminal_list", "cwd": repo},
		{"type": "mcp_server.get_status.request", "requestId": "late_mcp", "observe": true},
		{"type": "agent.timeline.set_subscription.request", "requestId": "late_timeline", "agentIds": []string{"agent_late"}},
		{"type": "fs.file.subscribe.request", "requestId": "late_file", "subscriptionId": "late_file_sub",
			"cwd": filepath.Dir(watched), "path": filepath.Base(watched)},
		{"type": "checkout.diff.subscribe.request", "requestId": "late_diff", "subscriptionId": "late_diff_sub",
			"cwd": repo, "compare": map[string]any{"mode": "uncommitted"}},
		{"type": "terminal.subscribe.request", "requestId": "late_terminal", "terminalId": termID,
			"restore": map[string]any{"mode": "live"}},
	}
	for _, message := range lateMessages {
		srv.handleSessionMessage(lateCtx, lateSink, subscriptionRaw(t, message))
	}
	lateCancel()
	if held := servedSinkResources(srv, lateSink); len(held) != 0 {
		t.Fatalf("late handler registered resources for a closed sink: %v", held)
	}
	waitForNoConnectionResources(t, srv)

	// Reconnecting and subscribing again must not accumulate old sinks or callbacks.
	for round := 1; round <= 2; round++ {
		suffix := string(rune('0' + round))
		conn := dial("cleanup-real-" + suffix)
		sink := soleConnectionSink(t, srv)
		subscribeConnectionResources(t, ctx, conn, suffix, termID, repo, watched)
		waitForSinkResources(t, srv, sink, connectionCleanupRequiredResources...)
		checkRound := registerCleanupProbe(t, ctx, srv, sink, "real_probe_"+suffix)
		if err := conn.Close(websocket.StatusNormalClosure, "done"); err != nil {
			t.Fatalf("close round %d: %v", round, err)
		}
		waitForSinkReleased(t, srv, sink)
		checkRound()
		waitForNoConnectionResources(t, srv)
	}
}

func sendRouteSessionFrame(t *testing.T, ctx context.Context, conn *websocket.Conn, routeID string, message map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "session", "message": message})
	if err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, conn, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(raw),
	})
}

func readRouteSessionResponse(t *testing.T, ctx context.Context, conn *websocket.Conn, routeID, wantType, requestID string) map[string]any {
	t.Helper()
	for {
		frame := readUntilSessionType(t, ctx, conn, "hosts.route.frame", "")
		if frame["subscriptionId"] != routeID {
			continue
		}
		data, _ := frame["data"].(string)
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(data), &envelope) != nil || envelope.Type != "session" {
			continue
		}
		if envelope.Message.Type != wantType {
			continue
		}
		if requestID != "" && envelope.Message.Payload["requestId"] != requestID {
			continue
		}
		return envelope.Message.Payload
	}
}

func sendRouteAwait(t *testing.T, ctx context.Context, conn *websocket.Conn, routeID string, message map[string]any, wantType string) map[string]any {
	t.Helper()
	requestID, _ := message["requestId"].(string)
	sendRouteSessionFrame(t, ctx, conn, routeID, message)
	return readRouteSessionResponse(t, ctx, conn, routeID, wantType, requestID)
}

func subscribeVirtualConnectionResources(t *testing.T, ctx context.Context, conn *websocket.Conn, routeID, suffix, termID, repo, watched string) {
	t.Helper()
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "project.list.request", "requestId": "vproject_" + suffix, "sync": map[string]any{},
	}, "project.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "agent.list.request", "requestId": "vagents_" + suffix,
		"scope": "active", "subscribe": map[string]any{},
	}, "agent.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "workspace.list.request", "requestId": "vworkspaces_" + suffix,
		"subscribe": map[string]any{},
	}, "workspace.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "terminal.list.subscribe.request", "requestId": "vterminal_list_" + suffix, "cwd": repo,
	}, "terminal.list.subscribe.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "workspace.label.list.request", "requestId": "vlabel_" + suffix,
		"subscribe": map[string]any{"subscriptionId": "vlabel_sub_" + suffix},
	}, "workspace.label.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "fs.file.subscribe.request", "requestId": "vfile_" + suffix,
		"subscriptionId": "vfile_sub_" + suffix, "cwd": filepath.Dir(watched), "path": filepath.Base(watched),
	}, "fs.file.subscribe.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "checkout.diff.subscribe.request", "requestId": "vdiff_" + suffix,
		"subscriptionId": "vdiff_sub_" + suffix, "cwd": repo,
		"compare": map[string]any{"mode": "uncommitted"},
	}, "checkout.diff.subscribe.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "terminal.subscribe.request", "requestId": "vterminal_" + suffix,
		"terminalId": termID, "restore": map[string]any{"mode": "live"},
	}, "terminal.subscribe.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "mcp_server.get_status.request", "requestId": "vmcp_" + suffix, "observe": true,
	}, "mcp_server.get_status.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "tunnel.exposures.list.request", "requestId": "vtunnel_" + suffix, "observe": true,
	}, "tunnel.exposures.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "vclients_" + suffix, "observe": true,
	}, "daemon.clients.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "hosts.list.request", "requestId": "vhosts_" + suffix, "observe": true,
	}, "hosts.list.response")
	_ = sendRouteAwait(t, ctx, conn, routeID, map[string]any{
		"type": "access.accounts.list.request", "requestId": "vaccess_" + suffix, "observe": true,
	}, "access.accounts.list.response")
}

// Revoking a virtual host connection through its session id must release the same per-connection
// resources and notify the physical parent, and a fresh channel must still be usable.
func TestVirtualHostConnectionEvictionReleasesResourcesAndRecovers(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "tracked.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "tracked.txt", "one\ntwo\n")
	watched := filepath.Join(t.TempDir(), "watched.txt")
	if err := os.WriteFile(watched, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, ts, _ := hostTestServer(t, home)
	close(srv.pollStop)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "virtual-evict-owner")
	shell, shellArgs := tokenWritingShell(t)
	termID := createTerminal(t, ctx, owner, repo, shell, shellArgs)

	openVirtual := func(name string) (string, frameSink) {
		t.Helper()
		opened := hostRPCRequest(t, ctx, owner, map[string]any{
			"type": "hosts.link.open.request", "requestId": "open_" + name, "channelId": "channel_" + name,
		}, "hosts.link.open.response")
		routeID, _ := opened["routeId"].(string)
		if routeID == "" {
			t.Fatalf("hosts.link.open.response missing routeId: %+v", opened)
		}
		hello, _ := json.Marshal(map[string]any{
			"type": "hello", "clientId": "virtual-" + name, "clientType": "browser", "protocolVersion": 1,
		})
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(hello),
		})
		readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
		srv.mu.Lock()
		channel := srv.hostLinkChannels[routeID]
		var sink frameSink
		if channel != nil {
			sink = channel.virtualSink
		}
		srv.mu.Unlock()
		if channel == nil || sink == nil {
			t.Fatalf("virtual channel %s was not admitted", routeID)
		}
		return routeID, sink
	}

	routeID, virtualSink := openVirtual("evict-one")
	subscribeVirtualConnectionResources(t, ctx, owner, routeID, "1", termID, repo, watched)
	waitForSinkResources(t, srv, virtualSink, connectionCleanupRequiredResources...)
	checkVirtual := registerCleanupProbe(t, ctx, srv, virtualSink, "virtual_evict_probe")
	virtualSessionID := srv.clientSessionID(virtualSink)
	if virtualSessionID == "" {
		t.Fatal("virtual session has no id")
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.evict.request", "requestId": "evict_virtual", "sessionId": virtualSessionID,
	})
	evicted := readUntilSessionType(t, ctx, owner, "access.session.evict.response", "")
	if evicted["requestId"] != "evict_virtual" || evicted["evicted"] != float64(1) {
		t.Fatalf("virtual eviction response = %+v", evicted)
	}
	closed := readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID || closed["code"] == "" {
		t.Fatalf("virtual eviction close = %+v", closed)
	}
	waitForSinkReleased(t, srv, virtualSink)
	checkVirtual()
	srv.cleanupConnection(virtualSink)
	srv.cleanupConnection(virtualSink)
	checkVirtual()
	if held := servedSinkResources(srv, virtualSink); len(held) != 0 {
		t.Fatalf("duplicate virtual cleanup resurrected resources: %v", held)
	}

	routeID2, virtualSink2 := openVirtual("evict-two")
	subscribeVirtualConnectionResources(t, ctx, owner, routeID2, "2", termID, repo, watched)
	waitForSinkResources(t, srv, virtualSink2, connectionCleanupRequiredResources...)
	checkChild := registerCleanupProbe(t, ctx, srv, virtualSink2, "virtual_evict_probe_two")
	if err := owner.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close owner: %v", err)
	}
	waitForSinkReleased(t, srv, virtualSink2)
	checkChild()
	waitForNoConnectionResources(t, srv)
}

// A socket that closes before hello must release its pre-admission context, and a later client
// must recover with fresh resources.
func TestPreHelloDisconnectReleasesContextAndRecovers(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
	close(srv.pollStop)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	preHello, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = preHello.CloseNow() })
	var sink frameSink
	deadline := time.Now().Add(3 * time.Second)
	for sink == nil {
		sinks := activeConnectionSinks(srv)
		if len(sinks) == 1 {
			sink = sinks[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pre-hello connection was not registered: %d sinks", len(sinks))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := srv.connectionRegistry.snapshot(sink); !ok {
		t.Fatal("pre-hello connection was not registered")
	}
	if err := preHello.Close(websocket.StatusNormalClosure, "no hello"); err != nil {
		t.Fatalf("close pre-hello connection: %v", err)
	}
	waitForSinkReleased(t, srv, sink)
	if _, ok := srv.connectionRegistry.snapshot(sink); ok {
		t.Fatal("pre-hello disconnect left a session context")
	}
	waitForNoConnectionResources(t, srv)

	recovered := dialOpenSession(t, ctx, wsURL, "recovered-client")
	sendSessionFrame(t, ctx, recovered, map[string]any{"type": "ping", "requestId": "recovered_ping"})
	_ = readUntilSessionType(t, ctx, recovered, "pong", "")
	if err := recovered.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close recovered client: %v", err)
	}
	waitForNoConnectionResources(t, srv)
}

// A virtual host connection multiplexed over hosts.link owns the same per-connection resources as
// a physical socket and must release them on explicit close, duplicate close and parent disconnect.
func TestVirtualHostConnectionDisconnectReleasesConnectionResources(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "tracked.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "tracked.txt", "one\ntwo\n")
	watched := filepath.Join(t.TempDir(), "watched.txt")
	if err := os.WriteFile(watched, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, ts, _ := hostTestServer(t, home)
	close(srv.pollStop)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "cleanup-virtual-owner")
	shell, shellArgs := tokenWritingShell(t)
	termID := createTerminal(t, ctx, owner, repo, shell, shellArgs)

	openVirtual := func(name string) (string, frameSink, *hostLinkChannel) {
		t.Helper()
		opened := hostRPCRequest(t, ctx, owner, map[string]any{
			"type": "hosts.link.open.request", "requestId": "open_" + name, "channelId": "channel_" + name,
		}, "hosts.link.open.response")
		routeID, _ := opened["routeId"].(string)
		if routeID == "" {
			t.Fatalf("hosts.link.open.response missing routeId: %+v", opened)
		}
		hello, _ := json.Marshal(map[string]any{
			"type": "hello", "clientId": "virtual-" + name, "clientType": "browser", "protocolVersion": 1,
		})
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(hello),
		})
		readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
		srv.mu.Lock()
		channel := srv.hostLinkChannels[routeID]
		var sink frameSink
		if channel != nil {
			sink = channel.virtualSink
		}
		srv.mu.Unlock()
		if channel == nil || sink == nil {
			t.Fatalf("virtual channel %s was not admitted", routeID)
		}
		return routeID, sink, channel
	}

	routeID, virtualSink, channel := openVirtual("one")
	subscribeVirtualConnectionResources(t, ctx, owner, routeID, "1", termID, repo, watched)
	waitForSinkResources(t, srv, virtualSink, append(append([]string{}, connectionCleanupRequiredResources...), "sinkRouted")...)
	checkVirtual := registerCleanupProbe(t, ctx, srv, virtualSink, "virtual_probe")
	srv.mu.Lock()
	if len(srv.diffSent) != 1 {
		srv.mu.Unlock()
		t.Fatalf("diffSent = %d, want one active virtual diff subscription", len(srv.diffSent))
	}
	srv.mu.Unlock()

	sendSessionFrame(t, ctx, owner, map[string]any{"type": "hosts.route.close.request", "routeId": routeID})
	closed := readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID {
		t.Fatalf("hosts.route.closed = %+v, want route %s", closed, routeID)
	}
	waitForSinkReleased(t, srv, virtualSink)
	checkVirtual()
	srv.mu.Lock()
	if len(srv.diffSent) != 0 {
		srv.mu.Unlock()
		t.Fatalf("diffSent leaked after virtual close: %d", len(srv.diffSent))
	}
	srv.mu.Unlock()

	// Repeating close on an already closed channel and repeating the unified cleanup are no-ops
	// and must not re-run callbacks.
	srv.closeHostChannel(channel, websocket.StatusNormalClosure, "duplicate")
	srv.closeHostChannel(channel, websocket.StatusNormalClosure, "duplicate")
	srv.cleanupConnection(virtualSink)
	srv.cleanupConnection(virtualSink)
	checkVirtual()
	if held := servedSinkResources(srv, virtualSink); len(held) != 0 {
		t.Fatalf("duplicate close resurrected virtual resources: %v", held)
	}

	// A fresh virtual connection reuses the same tables without accumulating entries, and closing
	// the physical parent closes the virtual connection with it.
	routeID2, virtualSink2, _ := openVirtual("two")
	subscribeVirtualConnectionResources(t, ctx, owner, routeID2, "2", termID, repo, watched)
	waitForSinkResources(t, srv, virtualSink2, connectionCleanupRequiredResources...)
	checkChild := registerCleanupProbe(t, ctx, srv, virtualSink2, "virtual_probe_two")
	if err := owner.Close(websocket.StatusNormalClosure, "parent done"); err != nil {
		t.Fatalf("close owner: %v", err)
	}
	waitForSinkReleased(t, srv, virtualSink2)
	waitForNoConnectionResources(t, srv)
	checkChild()
}

// An in-flight flow-controlled host channel and a blocked parent output write both hold quota.
// Closing the channel or losing the physical parent socket must release every reservation and make
// the full shared/output budget available again.
func TestHostLinkInFlightFlowAndOutputQuotaReleasedOnDisconnect(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
	close(srv.pollStop)
	ts := httptest.NewUnstartedServer(srv)
	barrier := newWriteBarrierListener(ts.Listener)
	ts.Listener = barrier
	ts.Start()
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, wsURL, "flow-quota-owner")
	barrierConn, err := barrier.waitAccepted(ctx)
	if err != nil {
		t.Fatalf("wait for controlled owner socket: %v", err)
	}
	ownerSink := soleConnectionSink(t, srv)

	openFlow := func(name string) (string, *hostLinkChannel) {
		t.Helper()
		opened := hostRPCRequest(t, ctx, owner, map[string]any{
			"type": "hosts.link.open.request", "requestId": "flow_open_" + name,
			"channelId": "flow_channel_" + name, "flowControl": true,
		}, "hosts.link.open.response")
		if opened["flowControl"] != true {
			t.Fatalf("flow channel open response = %+v", opened)
		}
		routeID, _ := opened["routeId"].(string)
		if routeID == "" {
			t.Fatalf("hosts.link.open.response missing routeId: %+v", opened)
		}
		hello, _ := json.Marshal(map[string]any{
			"type": "hello", "clientId": "flow-" + name, "clientType": "browser", "protocolVersion": 1,
		})
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "hosts.route.frame.request", "routeId": routeID, "binary": false, "data": string(hello),
		})
		readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
		srv.mu.Lock()
		channel := srv.hostLinkChannels[routeID]
		srv.mu.Unlock()
		if channel == nil || channel.flow == nil || channel.parentSink != ownerSink {
			t.Fatalf("flow channel %s was not registered on parent: %+v", routeID, channel)
		}
		return routeID, channel
	}
	releaseSharedQuota := func() {
		t.Helper()
		release, ok := srv.reserveHostLinkShared(ownerSink, hostLinkSharedMaxPendingBytes)
		if !ok {
			t.Fatal("shared host-link quota was not released")
		}
		release()
	}
	releaseOutputQuota := func() {
		t.Helper()
		release, ok := srv.reserveHostLinkOutput(ownerSink, hostLinkParentOutputLimitBytes)
		if !ok {
			buffered, _ := sinkBuffered(ownerSink)
			flow, output := hostLinkAccountingForSink(srv, ownerSink)
			t.Fatalf("host-link output quota was not released: flow=%d output=%d buffered=%d", flow, output, buffered)
		}
		release()
	}

	// Closing the channel while its server_info frame is still unacknowledged releases the
	// shared reservation.
	routeID, channel := openFlow("one")
	if flowBytes, _ := hostLinkAccountingForSink(srv, ownerSink); flowBytes <= 0 {
		t.Fatalf("in-flight channel reserved %d flow bytes, want > 0", flowBytes)
	}
	if held := servedSinkResources(srv, ownerSink); !cleanupTestHeld(held, "hostLinkFlowBytes") {
		t.Fatalf("per-sink accounting did not report the in-flight flow reservation: %v", held)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "hosts.route.close.request", "routeId": routeID})
	closed := readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID {
		t.Fatalf("hosts.route.closed = %+v, want route %s", closed, routeID)
	}
	if flowBytes, outputBytes := hostLinkAccountingForSink(srv, ownerSink); flowBytes != 0 || outputBytes != 0 {
		t.Fatalf("in-flight reservations survived channel close: flow=%d output=%d", flowBytes, outputBytes)
	}
	if held := servedSinkResources(srv, channel.virtualSink); len(held) != 0 {
		t.Fatalf("virtual sink still holds resources after channel close: %v", held)
	}
	releaseSharedQuota()
	// The reservations are gone, but the close notification is still buffered.
	// Backpressure must reject the entire budget until that write returns.
	if release, ok := srv.reserveHostLinkOutput(ownerSink, hostLinkParentOutputLimitBytes); ok {
		release()
		t.Fatal("reserved the full output budget during a buffered close notification")
	}
	close(barrierConn.finishRouteClose)
	// A synchronous write on the same transport joins the preceding write. A
	// second observation on the peer alone would have the same race as above.
	if err := ownerSink.SendText(ctx, `{"type":"pong"}`); err != nil {
		t.Fatalf("flush parent transport: %v", err)
	}
	releaseOutputQuota()

	// A parent disconnect while both an unacknowledged flow entry and a blocked output write are
	// in flight must release both kinds of quota.
	routeID2, channel2 := openFlow("two")
	if flowBytes, _ := hostLinkAccountingForSink(srv, ownerSink); flowBytes <= 0 {
		t.Fatalf("in-flight channel reserved %d flow bytes, want > 0", flowBytes)
	}
	marker := "inflight-output-" + routeID2
	barrierConn.arm(marker)
	pingData, err := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type": "ping", "requestId": marker,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID2, "binary": false, "data": string(pingData),
	})
	select {
	case <-barrierConn.attempted:
	case <-ctx.Done():
		t.Fatalf("host-link output write was never attempted: %v", ctx.Err())
	}
	flowBytes, outputBytes := hostLinkAccountingForSink(srv, ownerSink)
	if flowBytes <= 0 || outputBytes <= 0 {
		t.Fatalf("in-flight reservations = flow %d output %d, want both positive", flowBytes, outputBytes)
	}
	held := servedSinkResources(srv, ownerSink)
	if !cleanupTestHeld(held, "hostLinkFlowBytes") || !cleanupTestHeld(held, "hostLinkOutputBytes") {
		t.Fatalf("per-sink accounting did not report both in-flight reservations: %v", held)
	}
	if err := owner.CloseNow(); err != nil {
		t.Fatalf("close owner during in-flight output: %v", err)
	}
	waitForNoConnectionResources(t, srv)
	if flowBytes, outputBytes := hostLinkAccountingForSink(srv, ownerSink); flowBytes != 0 || outputBytes != 0 {
		t.Fatalf("in-flight reservations survived parent disconnect: flow=%d output=%d", flowBytes, outputBytes)
	}
	if held := servedSinkResources(srv, channel2.virtualSink); len(held) != 0 {
		t.Fatalf("virtual sink still holds resources after parent disconnect: %v", held)
	}
	releaseSharedQuota()
	releaseOutputQuota()
}

// Relay data sockets use the same cleanup path; repeated reconnects must not leave labels,
// directory cursors, terminal/diff/MCP callbacks or relay auth marks behind. Each round waits for
// every callback-backed resource to be registered before closing so an early disconnect cannot
// mask a cleanup gap.
func TestRelayConnectionDisconnectReleasesConnectionResources(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "tracked.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "tracked.txt", "one\ntwo\n")
	shell, shellArgs := tokenWritingShell(t)

	srv, observed, relayURL, ctx, cancel := startObservedDaemon(t, Options{})
	defer cancel()
	// Check the resources the services actually own, not just the connection
	// bookkeeping. A dropped unsubscribe leaves the corresponding metric high.
	baseline, _ := srv.runtimeCounts()
	checkListeners := func(delta int) {
		t.Helper()
		sessions, _ := srv.runtimeCounts()
		for _, name := range []string{"terminalOutputListeners", "diffTargets", "diffListeners", "mcpStatusListeners", "mcpAccessListeners"} {
			base, ok := baseline[name].(int)
			if !ok || sessions[name] != base+delta {
				t.Fatalf("%s = %v, baseline %v, want delta %d", name, sessions[name], baseline[name], delta)
			}
		}
	}
	for round := 0; round < 3; round++ {
		cid := "cleanup-relay-" + string(rune('a'+round))
		client := newRelayTestClient(t, ctx, relayURL, srv, cid)
		client.hello(t, ctx, "remote-"+cid)
		sink := soleConnectionSink(t, srv)

		if err := client.send(ctx, map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "workspace.label.list.request", "requestId": "relay_label_" + cid,
				"subscribe": map[string]any{"subscriptionId": "relay_label_sub_" + cid},
			},
		}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := client.nextSession(ctx, "workspace.label.list.response"); err != nil {
			t.Fatal(err)
		}
		if err := client.send(ctx, map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "project.list.request", "requestId": "relay_project_" + cid, "sync": map[string]any{},
			},
		}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := client.nextSession(ctx, "project.list.response"); err != nil {
			t.Fatal(err)
		}
		if err := client.send(ctx, map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "agent.list.request", "requestId": "relay_agents_" + cid,
				"scope": "active", "subscribe": map[string]any{},
			},
		}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := client.nextSession(ctx, "agent.list.response"); err != nil {
			t.Fatal(err)
		}
		if err := client.send(ctx, map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "workspace.list.request", "requestId": "relay_workspaces_" + cid,
				"subscribe": map[string]any{},
			},
		}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := client.nextSession(ctx, "workspace.list.response"); err != nil {
			t.Fatal(err)
		}
		if err := client.send(ctx, map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "terminal.list.subscribe.request", "requestId": "relay_terminal_list_" + cid, "cwd": repo,
			},
		}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := client.nextSession(ctx, "terminal.list.subscribe.response"); err != nil {
			t.Fatal(err)
		}

		created := client.request(t, ctx, "terminal.create.request", map[string]any{
			"requestId": "relay_term_" + cid, "cwd": repo, "command": shell, "args": shellArgs,
		})
		terminalInfo, _ := created["terminal"].(map[string]any)
		terminalID, _ := terminalInfo["id"].(string)
		if terminalID == "" {
			t.Fatalf("relay create_terminal response has no terminal: %+v", created)
		}
		_ = client.request(t, ctx, "terminal.subscribe.request", map[string]any{
			"requestId": "relay_terminal_sub_" + cid, "terminalId": terminalID,
			"restore": map[string]any{"mode": "live"},
		})
		diffSubID := "relay_diff_sub_" + cid
		_ = client.request(t, ctx, "checkout.diff.subscribe.request", map[string]any{
			"requestId": "relay_diff_" + cid, "subscriptionId": diffSubID, "cwd": repo,
			"compare": map[string]any{"mode": "uncommitted"},
		})
		statusPayload := client.requestResponse(t, ctx, "mcp_server.get_status.request", map[string]any{
			"requestId": "relay_mcp_status_" + cid, "observe": true,
		})
		if id, _ := statusPayload["subscriptionId"].(string); id == "" {
			t.Fatalf("relay MCP status observe response missing subscriptionId: %+v", statusPayload)
		}
		accessPayload := client.requestResponse(t, ctx, "mcp_server.access.list.request", map[string]any{
			"requestId": "relay_mcp_access_" + cid, "observe": true,
		})
		if id, _ := accessPayload["subscriptionId"].(string); id == "" {
			t.Fatalf("relay MCP access observe response missing subscriptionId: %+v", accessPayload)
		}
		opened := client.requestResponse(t, ctx, "hosts.link.open.request", map[string]any{
			"requestId": "relay_link_open_" + cid, "channelId": "relay_channel_" + cid,
		})
		routeID, _ := opened["routeId"].(string)
		if routeID == "" {
			t.Fatalf("relay hosts.link.open response missing routeId: %+v", opened)
		}
		checkRelay := registerCleanupProbe(t, ctx, srv, sink, "relay_probe_"+cid)

		waitForSinkResources(t, srv, sink,
			"labelSubscribers", "directorySyncSinks", "directorySubscribers", "terminalDirectorySubscribers",
			"terminalUnsubscribers", "terminalDelivered",
			"diffSubs:"+diffSubID, "diffSent:"+diffSubID,
			"mcpStatusSubscriptions", "mcpAccessSubscriptions",
			"hostLinkChannels:"+routeID,
		)
		checkListeners(1)

		client.close(t, ctx)
		if err := observed.waitDataSocketClosed(ctx, cid); err != nil {
			t.Fatal(err)
		}
		// hostLinkChannels closes only after every cleanup callback returns, so observing it gone
		// also proves the terminal, MCP and diff callbacks finished before the checks below.
		waitForSinkReleased(t, srv, sink)
		checkRelay()
		checkListeners(0)
		waitForNoConnectionResources(t, srv)
	}
}
