package relay_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/relay"
	"github.com/gorilla/websocket"
)

// Start the public command on an ephemeral port. Never share a user daemon or relay.
func start(t *testing.T, flags ...string) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r, w := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		err := relay.Run(ctx, append([]string{"--listen", "127.0.0.1:0"}, flags...), w, io.Discard)
		w.CloseWithError(err)
		finished <- err
	}()
	t.Cleanup(cancel)
	stop := func() {
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Errorf("relay exit: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("relay did not stop")
		}
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	r.Close()
	if err != nil {
		t.Fatalf("starting relay: %v", err)
	}
	address, ok := strings.CutPrefix(strings.TrimSpace(line), "Ready on http://")
	if !ok || !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatalf("unexpected address %q", line)
	}
	return address, stop
}

func TestRunServesHealthUntilCanceled(t *testing.T) {
	address, stop := start(t)
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + address + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || string(body) != `{"status":"ok"}` {
		t.Fatalf("health: %v %s %s", err, resp.Status, body)
	}
	if err := relay.Run(t.Context(), []string{"--listen", address}, io.Discard, io.Discard); err == nil {
		t.Fatal("second listener unexpectedly started")
	}
	stop()
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(fmt.Errorf("port not released: %w", err))
	}
	l.Close()
}

// Frozen route vector from packages/relay/src/route-auth.test.ts (32 zero bytes).
const route = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
const bearer = "Bearer preimage.v1.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestAdmissionBeforeUpgrade(t *testing.T) {
	addr, stop := start(t)
	defer stop()
	client := http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		query  string
		auth   []string
		status int
		reason string
	}{
		{"serverId=" + route + "&role=server", nil, 403, "missing_auth"},
		{"serverId=" + route + "&role=server", []string{""}, 403, "missing_auth"},
		{"serverId=" + route + "&role=server&v=2&connectionId=conn_one", nil, 403, "missing_auth"},
		{"serverId=RT-bad&role=server", []string{bearer}, 403, "route_denied"},
		{"serverId=" + route + "&role=server", []string{bearer, bearer}, 403, "invalid_auth"},
		{"serverId=" + route + "&role=server", []string{bearer[:len(bearer)-1] + "B"}, 403, "invalid_auth"},
		{"serverId=" + route + "&role=server", []string{bearer[:len(bearer)-1] + "E"}, 403, "route_denied"},
		{"serverId=" + route + "&role=server", []string{bearer}, 426, ""},
		{"serverId=" + route + "&role=client&v=2", nil, 426, ""},
		{"serverId=srv_test&role=server", nil, 426, ""},
		{"serverId=srv_test&role=other", nil, 400, ""},
		{"serverId=srv_test&role=client&v=3", nil, 400, ""},
		{"role=server", nil, 400, ""},
		{"serverId=srv_test&role=client&role=server", nil, 400, ""},
		{"serverId=srv_test&role=client&url=other", nil, 400, ""},
	} {
		req, err := http.NewRequest("GET", "http://"+addr+"/ws?"+tc.query, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, header := range tc.auth {
			req.Header.Add("Authorization", header)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if reason := r.Header.Get("x-paseo-relay-error"); r.StatusCode != tc.status || reason != tc.reason {
			t.Errorf("%s: got %d %q, want %d %q", tc.query, r.StatusCode, reason, tc.status, tc.reason)
		}
	}
}

func dial(t *testing.T, addr, query string, headers http.Header) *websocket.Conn {
	t.Helper()
	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	c, r, err := d.Dial("ws://"+addr+"/ws?"+query, headers)
	if err != nil {
		t.Fatalf("WebSocket upgrade: %v (%v)", err, r)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	return c
}

func expectFrame(t *testing.T, c *websocket.Conn, kind int, expected string) {
	t.Helper()
	typ, data, err := c.ReadMessage()
	if err != nil || typ != kind || string(data) != expected {
		t.Fatalf("got frame %d %q (%v), expected %d %q", typ, data, err, kind, expected)
	}
}

func expectClose(t *testing.T, c *websocket.Conn, code int) {
	t.Helper()
	_, _, err := c.ReadMessage()
	if !websocket.IsCloseError(err, code) {
		t.Fatalf("expected close %d, got %v", code, err)
	}
}

func TestDaemonControlSyncReplacementAndShutdown(t *testing.T) {
	address, stop := start(t)
	query := "v=2&role=server&serverId=" + route
	headers := http.Header{"Authorization": {bearer}}
	old := dial(t, address, query, headers)
	expectFrame(t, old, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	current := dial(t, address, query, headers)
	expectClose(t, old, 1008)
	expectFrame(t, current, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	if err := current.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	var pong struct {
		Type string
		Ts   int64
	}
	if err := current.ReadJSON(&pong); err != nil || pong.Type != "pong" || pong.Ts <= 0 {
		t.Fatalf("expected pong, got %v %v", pong, err)
	}
	stop()
	expectClose(t, current, 1001)
}

// Public envelope examples and an opaque record. Cryptographic negotiation
// and authentication are exercised by the baseline SDK/daemon E2E suite.
const hello = `{"type":"e2ee_hello","key":"MeAwP9ZBjS+MDni5HyLoyu0Pvkhlbc9HZ+SDT3Abj2I="}`
const ready = `{"type":"e2ee_ready"}`
const record = "\x00\x16\x91\x99\xd9\x86\x49\xa6\xff\x2a\x97\x51\xa0\x7f\x08\x84\x00\xef\xbb\x01\x33\x56\xa1\xee"

func send(t *testing.T, c *websocket.Conn, kind int, data string) {
	t.Helper()
	c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := c.WriteMessage(kind, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func TestClientFirstSyncOrderedDataAndDisconnect(t *testing.T) {
	addr, stop := start(t)
	defer stop()
	const base = "v=2&serverId=srv_one&role="
	client := dial(t, addr, base+"client", nil)
	send(t, client, websocket.TextMessage, hello)
	send(t, client, websocket.BinaryMessage, record)
	control := dial(t, addr, base+"server", nil)
	var sync struct {
		Type          string
		ConnectionIDs []string
	}
	if err := control.ReadJSON(&sync); err != nil || sync.Type != "sync" || len(sync.ConnectionIDs) != 1 || !strings.HasPrefix(sync.ConnectionIDs[0], "conn_") {
		t.Fatalf("sync %v %v", sync, err)
	}
	id := sync.ConnectionIDs[0]
	server := dial(t, addr, base+"server&connectionId="+id, nil)
	expectFrame(t, server, websocket.TextMessage, hello)
	expectFrame(t, server, websocket.BinaryMessage, record)
	send(t, server, websocket.TextMessage, ready)
	send(t, server, websocket.BinaryMessage, record)
	expectFrame(t, client, websocket.TextMessage, ready)
	expectFrame(t, client, websocket.BinaryMessage, record)
	server.Close()
	expectClose(t, client, 1012)
	expectFrame(t, control, websocket.TextMessage, `{"type":"disconnected","connectionId":"`+id+`"}`)
	next := dial(t, addr, base+"client&connectionId="+id, nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"`+id+`"}`)
	server = dial(t, addr, base+"server&connectionId="+id, nil)
	send(t, next, websocket.TextMessage, hello)
	expectFrame(t, server, websocket.TextMessage, hello)
	next.Close()
	expectClose(t, server, 1001)
}

// COMPAT(relay-v1): a missing version uses one data socket per role.
// It must never deliver a frame to the v2 control socket for the same ID.
func TestLegacyAndCurrentVersionsStaySeparate(t *testing.T) {
	addr, stop := start(t)
	defer stop()
	const base = "serverId=srv_mixed&role="
	control := dial(t, addr, base+"server&v=2", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	server := dial(t, addr, base+"server", nil)
	old := dial(t, addr, base+"client", nil)
	client := dial(t, addr, base+"client&v=1", nil)
	expectClose(t, old, 1008)
	send(t, client, websocket.TextMessage, hello)
	expectFrame(t, server, websocket.TextMessage, hello)
	send(t, server, websocket.TextMessage, ready)
	expectFrame(t, client, websocket.TextMessage, ready)
	current := dial(t, addr, base+"client&v=2&connectionId=other", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"other"}`)
	current.Close()
	expectFrame(t, control, websocket.TextMessage, `{"type":"disconnected","connectionId":"other"}`)
}

func TestOnlyTrustedBrowserOriginAndEncryptedChannel(t *testing.T) {
	addr, stop := start(t, "--allow-origin", "http://127.0.0.1:6867")
	defer stop()
	const query = "role=client&v=2&serverId=srv_browser"
	untrusted := http.Header{"Origin": {"http://127.0.0.1:9000"}}
	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	c, r, err := d.Dial("ws://"+addr+"/ws?"+query, untrusted)
	if err == nil {
		c.Close()
		t.Fatal("unexpected browser origin admitted")
	}
	if r == nil || r.StatusCode != 403 {
		t.Fatalf("browser rejection: %v %v", r, err)
	}
	trusted := http.Header{"Origin": {"http://127.0.0.1:6867"}}
	client := dial(t, addr, query, trusted)
	send(t, client, websocket.TextMessage, `{"type":"hello"}`)
	expectClose(t, client, 1008)
	client = dial(t, addr, query, trusted)
	send(t, client, websocket.TextMessage, hello)
	send(t, client, websocket.TextMessage, `{"type":"ping"}`)
	expectClose(t, client, 1008)
}

func TestUnresponsiveControlGetsSyncThenReset(t *testing.T) {
	if testing.Short() {
		t.Skip("uses the upstream 10 + 5 second control deadlines")
	}
	addr, stop := start(t)
	defer stop()
	const base = "v=2&serverId=srv_stuck&role="
	control := dial(t, addr, base+"server", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	client := dial(t, addr, base+"client&connectionId=slow", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"slow"}`)
	control.SetReadDeadline(time.Now().Add(22 * time.Second))
	expectFrame(t, control, websocket.TextMessage, `{"type":"sync","connectionIds":["slow"]}`)
	expectClose(t, control, 1011)
	replacement := dial(t, addr, base+"server", nil)
	expectFrame(t, replacement, websocket.TextMessage, `{"type":"sync","connectionIds":["slow"]}`)
	client.Close()
	expectFrame(t, replacement, websocket.TextMessage, `{"type":"disconnected","connectionId":"slow"}`)
}

func TestConcurrentConnectionsIsolateStalledClients(t *testing.T) {
	addr, stop := start(t)
	defer stop()
	const base = "v=2&serverId=srv_concurrent&role="
	control := dial(t, addr, base+"server", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	slow := dial(t, addr, base+"client&connectionId=one", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"one"}`)
	fast := dial(t, addr, base+"client&connectionId=two", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"two"}`)
	server := dial(t, addr, base+"server&connectionId=two", nil)
	send(t, slow, websocket.TextMessage, hello)
	for range 200 {
		send(t, slow, websocket.BinaryMessage, record)
	}
	expectClose(t, slow, 1011)
	send(t, fast, websocket.TextMessage, hello)
	expectFrame(t, server, websocket.TextMessage, hello)
	send(t, server, websocket.TextMessage, ready)
	expectFrame(t, fast, websocket.TextMessage, ready)
	expectFrame(t, control, websocket.TextMessage, `{"type":"disconnected","connectionId":"one"}`)
	replay := dial(t, addr, base+"client&connectionId=one", nil)
	expectFrame(t, control, websocket.TextMessage, `{"type":"connected","connectionId":"one"}`)
	restarted := dial(t, addr, base+"server&connectionId=one", nil)
	const nextHello = `{"type":"e2ee_hello","key":"MeAwP9ZBjS+MDni5HyLoyu0Pvkhlbc9HZ+SDT3Abj2I=","capabilities":{"binaryCiphertext":true}}`
	send(t, replay, websocket.TextMessage, nextHello)
	expectFrame(t, restarted, websocket.TextMessage, nextHello)
}

func TestFinalFramesArriveBeforeDaemonClose(t *testing.T) {
	addr, stop := start(t)
	defer stop()
	const base = "v=2&serverId=srv_final&connectionId=final&role="
	ctrl := dial(t, addr, "v=2&serverId=srv_final&role=server", nil)
	expectFrame(t, ctrl, websocket.TextMessage, `{"type":"sync","connectionIds":[]}`)
	client := dial(t, addr, base+"client", nil)
	expectFrame(t, ctrl, websocket.TextMessage, `{"type":"connected","connectionId":"final"}`)
	server := dial(t, addr, base+"server", nil)
	send(t, client, websocket.TextMessage, hello)
	expectFrame(t, server, websocket.TextMessage, hello)
	send(t, server, websocket.TextMessage, ready)
	// A daemon can send an encrypted admission decision then immediately
	// close its side. The client needs the decision before reconnecting.
	for range 24 {
		send(t, server, websocket.BinaryMessage, record)
	}
	server.Close()
	expectFrame(t, client, websocket.TextMessage, ready)
	for range 24 {
		expectFrame(t, client, websocket.BinaryMessage, record)
	}
	expectClose(t, client, 1012)
}
