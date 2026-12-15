package tunnel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/coder/websocket"
)

// The initiator URL must carry the peer's serverId and the client role; the relay rejects a
// missing role with a 400 and an unknown path with a 404, and both look like "the tunnel is
// broken" from the outside. It must carry nothing else: the relay reads serverId, role, v and
// connectionId, and a parameter it never reads is a name that promises routing it does not do.
func TestClientURL(t *testing.T) {
	r := &TunnelReconnector{RelayURL: "wss://relay.example.com/", PeerServerID: "srv_abc"}
	got, err := r.clientURL()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"serverId=srv_abc", "role=client", "v=2", "/ws?"} {
		if !strings.Contains(got, want) {
			t.Fatalf("URL %q missing %q", got, want)
		}
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(parsed.Query()))
	for key := range parsed.Query() {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if !slices.Equal(keys, []string{"role", "serverId", "v"}) {
		t.Fatalf("URL %q carries %v, want only the parameters the relay reads", got, keys)
	}
	if _, err := (&TunnelReconnector{RelayURL: "ws://x"}).clientURL(); err == nil {
		t.Fatal("a tunnel without a peer serverId must fail before dialling")
	}
}

// The initiator side of the E2EE handshake is what a daemon never needed: it only ever served
// browsers. Driving it against the real daemon-side session is the only way to know the two
// halves agree, and it needs no relay.
func TestClientSessionHandshakeAndFrame(t *testing.T) {
	daemonKeys, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	clientKeys, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	clientSide := &memoryTransport{}
	daemonSide := &memoryTransport{}
	clientSide.peer = daemonSide
	daemonSide.peer = clientSide

	client := e2ee.NewClientSession(clientSide, clientKeys)
	daemon := e2ee.NewDaemonSession(daemonSide, daemonKeys)

	if err := client.Begin(daemonKeys.PublicKey); err != nil {
		t.Fatal(err)
	}

	// The daemon consumes the hello and answers with ready; the client consumes the ready.
	hello := daemonSide.take()
	if plain, recvErr := daemon.Receive(hello); recvErr != nil || plain != nil {
		t.Fatalf("daemon handshake: plain=%v err=%v", plain, recvErr)
	}
	ready := clientSide.take()
	if plain, recvErr := client.Receive(ready); recvErr != nil || plain != nil {
		t.Fatalf("client handshake: plain=%v err=%v", plain, recvErr)
	}
	// The client answered the daemon's nonce as it read the ready message. Deliver it.
	if _, recvErr := daemon.Receive(daemonSide.take()); recvErr != nil {
		t.Fatal(recvErr)
	}
	if !client.IsReady() || !daemon.IsReady() {
		t.Fatalf("handshake incomplete: client=%v daemon=%v", client.IsReady(), daemon.IsReady())
	}

	// A tunnel frame sealed by the client must decrypt on the daemon side.
	encoded, err := EncodeFrame(OpcodeDataUpstream, "s1", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Send(e2ee.Frame{Data: encoded, IsBinary: true}); err != nil {
		t.Fatal(err)
	}
	sealed := daemonSide.take()
	plain, err := daemon.Receive(sealed)
	if err != nil || plain == nil {
		t.Fatalf("daemon decrypt: plain=%v err=%v", plain, err)
	}
	frame, ok := DecodeFrame(plain.Data)
	if !ok || frame.TunnelID != "s1" || string(frame.Payload) != "payload" {
		t.Fatalf("frame = %+v ok=%v", frame, ok)
	}
}

// memoryTransport is a one-slot in-memory e2ee.Transport pair.
type memoryTransport struct {
	peer  *memoryTransport
	boxed []e2ee.Frame
}

func (m *memoryTransport) SendText(text string) error {
	m.peer.boxed = append(m.peer.boxed, e2ee.Frame{Data: []byte(text), IsBinary: false})
	return nil
}

func (m *memoryTransport) SendBinary(data []byte) error {
	m.peer.boxed = append(m.peer.boxed, e2ee.Frame{Data: append([]byte(nil), data...), IsBinary: true})
	return nil
}

func (m *memoryTransport) Close(int, string) error { return nil }

// take pops the oldest delivered frame.
func (m *memoryTransport) take() e2ee.Frame {
	if len(m.boxed) == 0 {
		panic("no frame delivered")
	}
	f := m.boxed[0]
	m.boxed = m.boxed[1:]
	return f
}

// A tunnel must keep its socket busy even when it is forwarding nothing.
//
// The relay drops a WebSocket that has been silent for about a minute. A tunnel is silent by nature
// — it forwards only while a local client is connected — so it was torn down and rebuilt roughly
// every minute, which is the `StatusServiceRestart "Server disconnected"` that appeared in the
// daemon log while both ends were healthy. A rebuild landing mid-stream would cut a response in half.
func TestTunnelKeepaliveCadence(t *testing.T) {
	// The relay's idle tolerance is about a minute. Pinging must be comfortably inside it, or the
	// socket is reaped before the first ping of the next window.
	if tunnelPingInterval >= time.Minute {
		t.Fatalf("tunnelPingInterval = %v, want well below the relay's one-minute idle window", tunnelPingInterval)
	}
	// A ping must have time to complete, but not so long that a dead socket looks alive.
	if tunnelPingTimeout <= 0 || tunnelPingTimeout >= tunnelPingInterval {
		t.Fatalf("tunnelPingTimeout = %v, want a positive value below the interval", tunnelPingTimeout)
	}
}

// The keepalive actually pings, and a failed ping finishes the peer.
//
// Without this the loop could be wired but never fire — the constants would still look right and
// every existing test would pass, because nothing shortens the twenty-second cadence.
func TestKeepalivePingsAndDiesOnFailure(t *testing.T) {
	prevInterval, prevTimeout := tunnelPingInterval, tunnelPingTimeout
	tunnelPingInterval, tunnelPingTimeout = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { tunnelPingInterval, tunnelPingTimeout = prevInterval, prevTimeout })

	var calls atomic.Int32
	var transport relayTransport
	peer := &relayPeer{
		transport: &transport,
		frames:    make(chan Frame, 8),
		done:      make(chan struct{}),
		logf:      t.Logf,
		ping: func(context.Context) error {
			if calls.Add(1) >= 2 {
				return errors.New("ping failed")
			}
			return nil
		},
	}
	peer.startKeepalive()

	select {
	case <-peer.done:
	case <-time.After(3 * time.Second):
		t.Fatal("a failing ping did not finish the peer")
	}
	if calls.Load() < 2 {
		t.Fatalf("pinged %d times, want at least 2", calls.Load())
	}
	if peer.err == nil {
		t.Fatal("the peer finished without recording why")
	}
}

func TestRelayPeerCloseWhileReadLoopDeliversFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer, socket := newTestRelayPeer(t)
		go peer.readLoop()
		socket <- "buffered"
		socket <- "blocked"
		// The second read completed. With no consumer, delivery must now block.
		synctest.Wait()
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		if frame, ok := <-peer.Frames(); !ok || frame.TunnelID != "buffered" {
			t.Fatalf("first frame = (%+v, %v), want the buffered frame", frame, ok)
		}
		if _, ok := <-peer.Frames(); ok {
			t.Fatal("got another frame after Close")
		}
		if err := peer.Err(); err != nil {
			t.Fatalf("clean close: %v", err)
		}
	})
}

func TestRelayPeerKeepaliveFailureWhileReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer, socket := newTestRelayPeer(t)
		pingErr := errors.New("ping failed")
		peer.ping = func(context.Context) error { return pingErr }
		go peer.readLoop()
		peer.startKeepalive()

		// A failed ping must end the stream even though the socket read is still pending.
		if _, ok := <-peer.Frames(); ok {
			t.Fatal("unexpected frame before the socket read completed")
		}
		if !errors.Is(peer.Err(), pingErr) {
			t.Fatalf("Err = %v, want the ping failure", peer.Err())
		}
		socket <- "late"
	})
}

func newTestRelayPeer(t *testing.T) (*relayPeer, relayTestSocket) {
	socket := make(relayTestSocket)
	return &relayPeer{
		transport: &relayTransport{ctx: t.Context(), ws: socket},
		frames:    make(chan Frame, 1),
		done:      make(chan struct{}),
		logf:      t.Logf,
	}, socket
}

type relayTestSocket chan string

func (s relayTestSocket) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case id, ok := <-s:
		if !ok {
			return 0, nil, ErrPeerClosed
		}
		data, err := EncodeFrame(OpcodeDataDownstream, id, []byte("payload"))
		return websocket.MessageBinary, data, err
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (relayTestSocket) Write(context.Context, websocket.MessageType, []byte) error { return nil }

func (s relayTestSocket) Close(websocket.StatusCode, string) error {
	close(s)
	return nil
}

// A closed peer stops its keepalive, and closing twice is safe.
//
// The loop waits on the peer's done channel; without that it would outlive the connection and keep
// pinging a socket that belongs to nobody.
func TestRelayPeerKeepaliveStopsOnClose(t *testing.T) {
	peer := &relayPeer{
		frames: make(chan Frame, 8),
		done:   make(chan struct{}),
		logf:   t.Logf,
	}
	peer.startKeepalive()

	peer.finish(nil)
	select {
	case <-peer.done:
	case <-time.After(2 * time.Second):
		t.Fatal("finish did not close done")
	}
	// A second close must not panic; sync.Once guards it.
	peer.finish(errors.New("again"))
}

// A tunnel that dies on a timer is not an outage. Every reconnect succeeds, so the delay must fall
// back to the base after one: left doubled, a socket with a 15-second lifetime ends up down for 30
// seconds of every 45, which reads as "constantly disconnecting" while the page still polls a
// Connected row.
func TestRunResetsBackoffAfterAProvenConnection(t *testing.T) {
	requireTCP(t)
	var accepted atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		accepted.Add(1)
		// Proven, then dropped immediately: a flap, not a failure to connect.
		_ = conn.Close(websocket.StatusNormalClosure, "flap")
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	r := &TunnelReconnector{
		RelayURL:     "ws" + strings.TrimPrefix(server.URL, "http"),
		PeerServerID: "srv_flap",
		BaseDelay:    10 * time.Millisecond,
		// Without a reset this is the floor the delay would be pinned to: at most ~5 attempts
		// in the window. With one, each attempt costs BaseDelay.
		MaxDelay: 200 * time.Millisecond,
		Logf:     t.Logf,
	}
	done := make(chan struct{})
	go func() {
		r.Run(ctx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return when its context expired")
	}
	if got := accepted.Load(); got < 20 {
		t.Fatalf("reconnected %d times in 1s, want at least 20 — backoff is not resetting", got)
	}
}
