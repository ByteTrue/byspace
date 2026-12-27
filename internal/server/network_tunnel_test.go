package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNetworkTunnelTicketStoreLifecycle(t *testing.T) {
	now := int64(1000)
	store := newNetworkTunnelTicketStore(networkTunnelTicketStoreOptions{
		ttlMs: 100, maxTickets: 3,
		clock: func() time.Time { return time.UnixMilli(now) },
		generateToken: func() string {
			storeSeq++
			return fmt.Sprintf("ticket_%d", storeSeq)
		},
	})
	issued := store.issue(networkTunnelTicketIdentity{
		PrincipalID: "alice", Permissions: []string{"workspace.write"}, SessionID: "sess_1",
		Admission: &networkTunnelAdmission{Unprotected: true, ViaRelay: true},
	})
	if issued.Ticket != "ticket_1" || issued.ExpiresAtMs != 1100 {
		t.Fatalf("issued = %+v", issued)
	}
	redeemed := store.redeem(issued.Ticket)
	if redeemed == nil || redeemed.PrincipalID != "alice" || redeemed.SessionID != "sess_1" ||
		len(redeemed.Permissions) != 1 || redeemed.Admission == nil || !redeemed.Admission.Unprotected {
		t.Fatalf("redeemed = %+v", redeemed)
	}
	if store.redeem(issued.Ticket) != nil {
		t.Fatal("ticket must be single-use")
	}
	// Expiration is checked at redemption time.
	expiring := store.issue(networkTunnelTicketIdentity{PrincipalID: "bob", Permissions: []string{"workspace.write"}})
	now += 101
	if store.redeem(expiring.Ticket) != nil {
		t.Fatal("expired ticket must not redeem")
	}
	// Capacity evicts the oldest ticket.
	now = 2000
	first := store.issue(networkTunnelTicketIdentity{PrincipalID: "a"})
	second := store.issue(networkTunnelTicketIdentity{PrincipalID: "b"})
	_ = store.issue(networkTunnelTicketIdentity{PrincipalID: "c"})
	_ = store.issue(networkTunnelTicketIdentity{PrincipalID: "d"})
	if store.size() != 3 {
		t.Fatalf("capacity not enforced: size=%d", store.size())
	}
	if store.redeem(first.Ticket) != nil {
		t.Fatal("oldest ticket should have been evicted")
	}
	if store.redeem(second.Ticket) == nil {
		t.Fatal("newer ticket should remain")
	}

	// Revocation helpers.
	now = 3000
	toRevoke := store.issue(networkTunnelTicketIdentity{PrincipalID: "carol", SessionID: "sess_carol"})
	store.revokePrincipal("carol")
	if store.redeem(toRevoke.Ticket) != nil {
		t.Fatal("revokePrincipal did not remove ticket")
	}
	bySession := store.issue(networkTunnelTicketIdentity{PrincipalID: "dave", SessionID: "sess_dave"})
	store.revokeSession("sess_dave")
	if store.redeem(bySession.Ticket) != nil {
		t.Fatal("revokeSession did not remove ticket")
	}
	bound := store.issue(networkTunnelTicketIdentity{
		PrincipalID: "erin", SessionID: "sess_erin",
		Admission: &networkTunnelAdmission{Unprotected: true},
	})
	store.bindSessionToCredential("sess_erin", "cred_1")
	got := store.redeem(bound.Ticket)
	if got == nil || got.Admission == nil || got.Admission.CredentialID != "cred_1" || got.Admission.Unprotected {
		t.Fatalf("bound ticket = %+v", got.Admission)
	}
	cred := store.issue(networkTunnelTicketIdentity{
		PrincipalID: "frank", Admission: &networkTunnelAdmission{CredentialID: "cred_x"},
	})
	store.revokeWhere(func(_ string, admission *networkTunnelAdmission) bool {
		return admission != nil && admission.CredentialID == "cred_x"
	})
	if store.redeem(cred.Ticket) != nil {
		t.Fatal("revokeWhere did not remove ticket")
	}
	store.clear()
	if store.size() != 0 {
		t.Fatal("clear did not empty the store")
	}
}

var storeSeq int

func TestNetworkTunnelDestinationPolicy(t *testing.T) {
	ctx := context.Background()
	blocked := []string{"169.254.169.254", "100.100.100.200", "fe80::1", "fd00:ec2::254", "::ffff:169.254.169.254"}
	for _, address := range blocked {
		resolution := resolveAndValidateTunnelDestination(ctx, address, 80, nil)
		if resolution.OK || resolution.Code != "policy_denied" {
			t.Fatalf("address %s resolution = %+v, want policy_denied", address, resolution)
		}
	}
	// Lookalike IPv4 prefixes are allowed.
	for _, address := range []string{"127.0.0.1", "10.0.0.5", "169.253.1.1"} {
		resolution := resolveAndValidateTunnelDestination(ctx, address, 80, nil)
		if !resolution.OK || len(resolution.Addresses) != 1 || resolution.Addresses[0].Address != address {
			t.Fatalf("address %s resolution = %+v", address, resolution)
		}
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "metadata.google.internal", 80, nil); resolution.OK || resolution.Code != "policy_denied" {
		t.Fatalf("metadata host resolution = %+v", resolution)
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "  ", 80, nil); resolution.OK || resolution.Code != "invalid_destination" {
		t.Fatalf("whitespace host resolution = %+v", resolution)
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "127.0.0.1", 0, nil); resolution.OK || resolution.Code != "invalid_destination" {
		t.Fatalf("invalid port resolution = %+v", resolution)
	}
	// Any blocked DNS answer fails closed.
	resolver := func(_ context.Context, host string) ([]resolvedTunnelAddress, error) {
		if host == "mixed.example" {
			return []resolvedTunnelAddress{{Address: "10.0.0.1", Family: 4}, {Address: "169.254.169.254", Family: 4}}, nil
		}
		if host == "localhost" {
			return nil, &net.DNSError{Err: "no such host", Name: host}
		}
		return nil, &net.DNSError{Err: "no such host", Name: host}
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "mixed.example", 443, resolver); resolution.OK || resolution.Code != "policy_denied" {
		t.Fatalf("mixed DNS resolution = %+v", resolution)
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "localhost", 443, resolver); !resolution.OK || resolution.Addresses[0].Address != "127.0.0.1" {
		t.Fatalf("localhost fallback resolution = %+v", resolution)
	}
	if resolution := resolveAndValidateTunnelDestination(ctx, "missing.example", 443, resolver); resolution.OK || resolution.Code != "dns_failed" {
		t.Fatalf("dns failure resolution = %+v", resolution)
	}
}

func TestNetworkTunnelDestinationPolicyRejectsUnspecifiedAddresses(t *testing.T) {
	ctx := context.Background()
	for _, address := range []string{"0.0.0.0", "::", "[::]", "0:0:0:0:0:0:0:0", "::ffff:0.0.0.0"} {
		resolution := resolveAndValidateTunnelDestination(ctx, address, 80, nil)
		if resolution.OK || resolution.Code != "policy_denied" {
			t.Fatalf("unspecified address %s resolution = %+v, want policy_denied", address, resolution)
		}
	}
	for _, resolved := range []string{"0.0.0.0", "::"} {
		resolver := func(_ context.Context, host string) ([]resolvedTunnelAddress, error) {
			if host == "unspecified.example" {
				return []resolvedTunnelAddress{{Address: resolved, Family: 4}}, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host}
		}
		resolution := resolveAndValidateTunnelDestination(ctx, "unspecified.example", 443, resolver)
		if resolution.OK || resolution.Code != "policy_denied" {
			t.Fatalf("hostname resolving to %s = %+v, want policy_denied", resolved, resolution)
		}
	}
}

func TestNetworkTunnelCodecRoundTripAndErrors(t *testing.T) {
	frames := []networkTunnelFrame{
		{Type: "open", StreamID: 1, Host: "example.com", Port: 443},
		{Type: "opened", StreamID: 1, InitialWindowBytes: 1024},
		{Type: "data", StreamID: 1, Data: []byte{1, 2, 3}},
		{Type: "window_update", StreamID: 1, CreditBytes: 512},
		{Type: "window_update", StreamID: 0, CreditBytes: 4096},
		{Type: "half_close", StreamID: 1},
		{Type: "close", StreamID: 1, Reason: tunnelClosePolicyDenied, Message: "denied"},
		{Type: "ping", Payload: []byte("hi")},
		{Type: "pong", Payload: []byte("hi")},
	}
	for _, frame := range frames {
		encoded, err := encodeNetworkTunnelFrame(frame)
		if err != nil {
			t.Fatalf("encode %s: %v", frame.Type, err)
		}
		decoded, err := decodeNetworkTunnelFrame(encoded)
		if err != nil || decoded.Type != frame.Type || decoded.StreamID != frame.StreamID {
			t.Fatalf("decode %s = %+v err=%v", frame.Type, decoded, err)
		}
	}
	if _, err := decodeNetworkTunnelFrame([]byte{1, 2, 3}); err == nil || err.(*networkTunnelCodecError).code != "truncated_header" {
		t.Fatalf("truncated error = %v", err)
	}
	badVersion := []byte{99, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if _, err := decodeNetworkTunnelFrame(badVersion); err == nil || err.(*networkTunnelCodecError).code != "unsupported_version" {
		t.Fatalf("version error = %v", err)
	}
	if _, err := encodeNetworkTunnelFrame(networkTunnelFrame{Type: "open", StreamID: 0, Host: "x", Port: 1}); err == nil {
		t.Fatal("streamId 0 must be rejected")
	}
	if _, err := encodeNetworkTunnelFrame(networkTunnelFrame{Type: "close", StreamID: 1, Reason: 99}); err == nil {
		t.Fatal("invalid close reason must be rejected")
	}
}

func startTunnelEchoServer(t *testing.T) (string, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	addr := listener.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func readTopLevelType(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType string) map[string]any {
	t.Helper()
	for {
		messageType, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read %s: %v", wantType, err)
		}
		if messageType != websocket.MessageText {
			continue
		}
		var frame map[string]any
		if json.Unmarshal(data, &frame) != nil {
			continue
		}
		if frame["type"] == wantType {
			return frame
		}
	}
}

func readTunnelBinaryFrame(t *testing.T, ctx context.Context, ws *websocket.Conn) decodedNetworkTunnelFrame {
	t.Helper()
	for {
		messageType, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read tunnel frame: %v", err)
		}
		if messageType != websocket.MessageBinary {
			continue
		}
		frame, err := decodeNetworkTunnelFrame(data)
		if err != nil {
			t.Fatalf("decode tunnel frame: %v", err)
		}
		return frame
	}
}

func sendTunnelFrame(t *testing.T, ctx context.Context, ws *websocket.Conn, frame networkTunnelFrame) {
	t.Helper()
	encoded, err := encodeNetworkTunnelFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, encoded); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkTunnelTicketAndSessionOverWebSocket(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ownerWS := dialOpenSession(t, ctx, wsURL, "tunnel-owner")
	ticketPayload := hostRPCRequest(t, ctx, ownerWS, map[string]any{
		"type": "network.tunnel.create_ticket.request", "requestId": "ticket_1",
	}, "network.tunnel.create_ticket.response")
	ticket, _ := ticketPayload["ticket"].(string)
	if ticket == "" || ticketPayload["expiresAtMs"] == nil {
		t.Fatalf("ticket payload = %+v", ticketPayload)
	}

	// Invalid ticket is refused with the structured tunnel_error frame.
	invalidWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = invalidWS.CloseNow() })
	_ = invalidWS.Write(ctx, websocket.MessageText, []byte(`{"type":"tunnel_hello","ticket":"bogus"}`))
	invalidErr := readTopLevelType(t, ctx, invalidWS, "tunnel_error")
	if invalidErr["code"] != "invalid_ticket" {
		t.Fatalf("invalid ticket error = %+v", invalidErr)
	}

	// A tunnel opened with the ticket forwards streams to local TCP destinations.
	host, port := startTunnelEchoServer(t)
	tunnelWS, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnelWS.CloseNow() })
	hello, _ := json.Marshal(map[string]any{"type": "tunnel_hello", "ticket": ticket})
	if err := tunnelWS.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	ready := readTopLevelType(t, ctx, tunnelWS, "tunnel_ready")
	if ready["maxFramePayloadBytes"].(float64) != float64(networkTunnelMaxDataPayloadBytes) {
		t.Fatalf("tunnel_ready = %+v", ready)
	}
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "open", StreamID: 1, Host: host, Port: port})
	opened := readTunnelBinaryFrame(t, ctx, tunnelWS)
	if opened.Type != "opened" || opened.StreamID != 1 || opened.InitialWindowBytes == 0 {
		t.Fatalf("opened frame = %+v", opened)
	}
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "data", StreamID: 1, Data: []byte("hello tunnel")})
	echoed := readTunnelBinaryFrame(t, ctx, tunnelWS)
	if echoed.Type != "data" || echoed.StreamID != 1 || string(echoed.Data) != "hello tunnel" {
		t.Fatalf("echo frame = %+v", echoed)
	}
	// Policy-denied destinations close just that stream with PolicyDenied.
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "open", StreamID: 2, Host: "169.254.169.254", Port: 80})
	denied := readTunnelBinaryFrame(t, ctx, tunnelWS)
	if denied.Type != "close" || denied.StreamID != 2 || denied.Reason != tunnelClosePolicyDenied {
		t.Fatalf("policy close = %+v", denied)
	}
	// Ping receives pong alongside the stream traffic.
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "ping", Payload: []byte("ping")})
	// Close stream and session cleanly.
	sendTunnelFrame(t, ctx, tunnelWS, networkTunnelFrame{Type: "close", StreamID: 1})
	_ = tunnelWS.Close(websocket.StatusNormalClosure, "done")
}

type fakeTunnelExposureHandle struct{ closed bool }

func (h *fakeTunnelExposureHandle) Close() error {
	h.closed = true
	return nil
}

type fakeTunnelExposureProvider struct {
	handle *fakeTunnelExposureHandle
	events *tunnelExposureProviderEvents
}

func (p *fakeTunnelExposureProvider) ID() string          { return "fake-cloudflared" }
func (p *fakeTunnelExposureProvider) PluginID() string    { return "builtin" }
func (p *fakeTunnelExposureProvider) Label() string       { return "Fake Tunnel" }
func (p *fakeTunnelExposureProvider) Description() string { return "Test provider" }
func (p *fakeTunnelExposureProvider) DocsURL() string     { return "" }
func (p *fakeTunnelExposureProvider) Status(context.Context) map[string]any {
	return map[string]any{"status": "available", "detail": "ready"}
}
func (p *fakeTunnelExposureProvider) Open(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	p.events = &events
	return p.handle, nil
}

func TestNetworkTunnelClosedStreamDoesNotDoubleReturnConnectionCredit(t *testing.T) {
	client, conn := net.Pipe()
	t.Cleanup(func() {
		_ = client.Close()
		_ = conn.Close()
	})
	done := make(chan struct{})
	close(done)
	stream := &networkTunnelStream{
		id: 1, state: "open", conn: conn,
		recvWindow: 1024, inboundCh: make(chan []byte, 1), done: done,
	}
	stream.inboundCh <- []byte("filler")
	session := &networkTunnelSession{
		ctx:            context.Background(),
		streams:        map[uint32]*networkTunnelStream{1: stream},
		connRecvWindow: 100,
	}
	// The stream was already cleaned up, which returned its queued bytes' connection
	// credit before closing done. Rejecting this late chunk must not credit it again.
	lateData := []byte("late-data")
	session.handleInboundData(1, lateData)
	wantWindow := int64(100 - len(lateData))
	if session.connRecvWindow != wantWindow {
		t.Fatalf("connection receive window = %d, want %d (chunk consumed, no double credit)", session.connRecvWindow, wantWindow)
	}

	closing := &networkTunnelStream{
		id: 2, state: "open", recvWindow: 1024, pendingRecv: 40, done: make(chan struct{}),
	}
	session.streams[2] = closing
	session.cleanupStreamLocked(closing)
	wantWindow += 40
	if session.connRecvWindow != wantWindow || closing.pendingRecv != 0 {
		t.Fatalf("cleanup credit = window %d pending %d, want window %d pending 0", session.connRecvWindow, closing.pendingRecv, wantWindow)
	}
}

func TestNetworkTunnelStreamCleanupSendsConnectionWindowUpdate(t *testing.T) {
	sink := &recordingSink{}
	service := newNetworkTunnelService(networkTunnelServiceOptions{})
	session := newNetworkTunnelSession(service, sink, struct {
		principalID string
		sessionID   string
		admission   *networkTunnelAdmission
	}{principalID: "owner", sessionID: "sess"})
	defer session.cancel()
	stream := &networkTunnelStream{
		session: session, id: 7, state: "open", recvWindow: 1024, pendingRecv: 40, done: make(chan struct{}),
	}
	session.mu.Lock()
	session.streams[7] = stream
	session.mu.Unlock()
	before := session.connRecvWindow
	session.cleanupStream(stream)
	if session.connRecvWindow != before+40 {
		t.Fatalf("connection receive window = %d, want %d", session.connRecvWindow, before+40)
	}
	frames := sink.binarySnapshot()
	if len(frames) != 1 {
		t.Fatalf("cleanup sent %d frames, want 1 window_update", len(frames))
	}
	frame, err := decodeNetworkTunnelFrame(frames[0])
	if err != nil {
		t.Fatalf("decode cleanup frame: %v", err)
	}
	if frame.Type != "window_update" || frame.StreamID != 0 || frame.CreditBytes != 40 {
		t.Fatalf("cleanup frame = %+v, want connection-level window_update credit 40", frame)
	}
}

func TestTunnelExposureRejectsUnspecifiedTargetHosts(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "[::]", "0:0:0:0:0:0:0:0", "::ffff:0.0.0.0"} {
		if isValidTunnelTargetHost(host) {
			t.Fatalf("isValidTunnelTargetHost(%q) = true, want false", host)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "example.test", "[::1]"} {
		if !isValidTunnelTargetHost(host) {
			t.Fatalf("isValidTunnelTargetHost(%q) = false, want true", host)
		}
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	provider := &fakeTunnelExposureProvider{handle: &fakeTunnelExposureHandle{}}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-reject-target")
	for _, host := range []string{"0.0.0.0", "[::]"} {
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "tunnel.exposure.open.request", "requestId": "bad_" + host,
			"providerId": "fake-cloudflared", "host": host, "port": 3000,
		})
		response := readUntilSessionType(t, ctx, ws, "rpc_error", "")
		if response["code"] != "invalid_target" {
			t.Fatalf("exposure target %q response = %+v, want invalid_target", host, response)
		}
	}
}

func TestTunnelExposureLifecycleAndAuthorization(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	provider := &fakeTunnelExposureProvider{handle: &fakeTunnelExposureHandle{}}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-app")

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.providers.list.request", "requestId": "req-providers"})
	providers := readUntilSessionType(t, ctx, ws, "tunnel.providers.list.response", "")
	list := providers["providers"].([]any)
	var fake map[string]any
	for _, entry := range list {
		if item, ok := entry.(map[string]any); ok && item["id"] == "fake-cloudflared" {
			fake = item
		}
	}
	if fake == nil {
		t.Fatalf("providers response missing fake provider = %+v", providers)
	}
	if fake["availability"].(map[string]any)["status"] != "available" {
		t.Fatalf("providers availability = %+v", fake)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "tunnel.exposure.open.request", "requestId": "req-open",
		"providerId": "fake-cloudflared", "host": "example.test", "port": 3000,
		"id": "exp_1", "label": "web",
	})
	opened := readUntilSessionType(t, ctx, ws, "tunnel.exposure.open.response", "")
	exposure := opened["exposure"].(map[string]any)
	if exposure["state"] != "connecting" || exposure["id"] != "exp_1" {
		t.Fatalf("open response = %+v", opened)
	}
	provider.events.OnEvent("ready", "https://demo.example.test", "stable", "done", "")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.exposures.list.request", "requestId": "req-list", "observe": true})
	listed := readUntilSessionType(t, ctx, ws, "tunnel.exposures.list.response", "")
	if listed["subscriptionId"] == "" || listed["subscriptionId"] == nil {
		t.Fatalf("list missing subscription: %+v", listed)
	}
	exposures := listed["exposures"].([]any)
	if len(exposures) != 1 || exposures[0].(map[string]any)["url"] != "https://demo.example.test" {
		t.Fatalf("list response = %+v", listed)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.exposure.close.request", "requestId": "req-close", "exposureId": "exp_1"})
	closed := readUntilSessionType(t, ctx, ws, "tunnel.exposure.close.response", "")
	if closed["closed"] != true || !provider.handle.closed {
		t.Fatalf("close response = %+v closed=%v", closed, provider.handle.closed)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "tunnel.exposure.open.request", "requestId": "req-bad",
		"providerId": "fake-cloudflared", "host": "bad host", "port": 3000,
	})
	bad := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if bad["code"] != "invalid_target" {
		t.Fatalf("bad target = %+v", bad)
	}
}

func TestTunnelExposureCloseFailureReturnsRPCErrorAndRetries(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	closeErr := errors.New("process tree still alive after forced shutdown")
	handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr}
	provider := &orderedTestProvider{
		id: "fake-retry-close",
		open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			return handle, nil
		},
	}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-app")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "tunnel.exposure.open.request", "requestId": "req-open",
		"providerId": "fake-retry-close", "host": "example.test", "port": 3000,
		"id": "exp_retry", "label": "web",
	})
	opened := readUntilSessionType(t, ctx, ws, "tunnel.exposure.open.response", "")
	if exposure := opened["exposure"].(map[string]any); exposure["id"] != "exp_retry" {
		t.Fatalf("open response = %+v", opened)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "tunnel.exposure.close.request", "requestId": "req-close-fail", "exposureId": "exp_retry",
	})
	closeFailure := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if closeFailure["requestId"] != "req-close-fail" ||
		closeFailure["requestType"] != "tunnel.exposure.close.request" ||
		closeFailure["code"] != "handler_error" ||
		!strings.Contains(closeFailure["error"].(string), closeErr.Error()) {
		t.Fatalf("close failure rpc_error = %+v", closeFailure)
	}
	if calls, closed := handle.snapshot(); calls != 1 || closed {
		t.Fatalf("handle after failed RPC close calls=%d closed=%v, want calls=1 closed=false", calls, closed)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.exposures.list.request", "requestId": "req-list-failed"})
	listed := readUntilSessionType(t, ctx, ws, "tunnel.exposures.list.response", "")
	exposures := listed["exposures"].([]any)
	if len(exposures) != 1 {
		t.Fatalf("exposures after failed close = %+v, want retryable exposure still listed", listed)
	}
	exposure := exposures[0].(map[string]any)
	if exposure["id"] != "exp_retry" || exposure["state"] != "error" ||
		!strings.Contains(exposure["error"].(string), closeErr.Error()) {
		t.Fatalf("failed close exposure = %+v, want visible error state", exposure)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "tunnel.exposure.close.request", "requestId": "req-close-retry", "exposureId": "exp_retry",
	})
	closed := readUntilSessionType(t, ctx, ws, "tunnel.exposure.close.response", "")
	if closed["requestId"] != "req-close-retry" || closed["exposureId"] != "exp_retry" || closed["closed"] != true {
		t.Fatalf("retry close response = %+v", closed)
	}
	if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
		t.Fatalf("handle after retry RPC close calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.exposures.list.request", "requestId": "req-list-done"})
	after := readUntilSessionType(t, ctx, ws, "tunnel.exposures.list.response", "")
	if len(after["exposures"].([]any)) != 0 {
		t.Fatalf("exposures after successful retry = %+v, want none", after)
	}
}
