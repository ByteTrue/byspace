package tunnel

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/coder/websocket"
)

// TunnelReconnector maintains the initiator's connection to a peer daemon through a relay.
//
// Ported from the reconnect block of tunnel-manager.ts. The daemon previously only ever played
// the server role on a relay — it serves browsers — so the client half of the v2 protocol did not
// exist in Go. A tunnel inverts that: the initiator dials the target's serverId as a client, the
// relay pairs it with the target's server-data socket, and the E2EE handshake runs over the
// resulting pipe.
//
// The protocol, from the relay's side (internal/relay/relay.go):
//   - a `role=client` socket is tagged `client:<connectionId>`;
//   - the relay notifies the target's `server-control` socket with {type: connected, connectionId};
//   - the target opens `role=server&connectionId=<cid>`, and frames are then forwarded between the
//     two tagged sockets.
//
// So the initiator only opens one socket and waits: the relay does the pairing.
type TunnelReconnector struct {
	// RelayURL is the base ws(s) URL of the relay, without query parameters.
	RelayURL string
	// PeerServerID is the target daemon's server id, from the pairing offer.
	PeerServerID string
	// PeerPublicKey is the target's E2EE public key, base64. Empty disables E2EE, which is only
	// correct for a loopback relay.
	PeerPublicKey string
	// Token is the daemon password, sent as `byspace.bearer.<token>`.
	Token string
	// LocalKey is this daemon's own key pair. Set, the tunnel handshakes with it, so the target can
	// tell which daemon is connecting and check its grants. Unset, a fresh key is used and the
	// target cannot authorize the connection.
	LocalKey *e2ee.KeyPair

	// OnPeer receives each connection: the caller attaches it to a Manager.
	OnPeer func(PeerConn)
	// OnState reports connected/disconnected so the manager can update port states.
	OnState func(state string)

	Logf func(string, ...any)

	// BaseDelay and MaxDelay bound the reconnect backoff. Zero means the defaults.
	BaseDelay time.Duration
	MaxDelay  time.Duration
}

const (
	defaultReconnectBaseDelay = 500 * time.Millisecond
	defaultReconnectMaxDelay  = 30 * time.Second
	// handshakeTimeout bounds how long a newly dialled peer may take to prove it is alive.
	handshakeTimeout = 10 * time.Second
)

// tunnelPingInterval keeps the tunnel socket from looking idle to the relay in between forwarded
// connections; tunnelPingTimeout bounds the round trip that proves it still works. Variables rather
// than constants so a test can shorten the cadence and observe it.
var (
	tunnelPingInterval = 20 * time.Second
	tunnelPingTimeout  = 10 * time.Second
)

// reconnectJitter and reconnectSleep are seams so a test can observe the backoff without waiting
// out real seconds. reconnectJitter spreads a delay over [d/2, d] (equal jitter) so a fleet of
// daemons that lost the same relay does not reconnect in lockstep.
var (
	reconnectJitter = func(d time.Duration) time.Duration {
		return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
	}
	reconnectSleep = func(ctx context.Context, d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
)

// Run connects and reconnects until ctx is cancelled.
func (r *TunnelReconnector) Run(ctx context.Context) {
	if r.Logf == nil {
		r.Logf = func(string, ...any) {}
	}
	base := r.BaseDelay
	if base <= 0 {
		base = defaultReconnectBaseDelay
	}
	maxDelay := r.MaxDelay
	if maxDelay <= 0 {
		maxDelay = defaultReconnectMaxDelay
	}
	// Read the seams here, in the caller's goroutine, not inside the loop: a test that swaps one
	// while another test's Run is still sleeping would otherwise race the write against this read.
	jitter, sleep := reconnectJitter, reconnectSleep

	delay := base
	for {
		if ctx.Err() != nil {
			return
		}
		var proved bool
		err := r.connectOnce(ctx, func() { proved = true })
		if ctx.Err() != nil {
			return
		}
		if r.OnState != nil {
			r.OnState(StateDisconnected)
		}
		if err != nil {
			r.Logf("tunnel %s: connection ended: %v", r.PeerServerID, err)
		}

		// A connection that reached the peer resets it. Backoff is for an outage, not for a flap:
		// a socket killed on a timer reconnects successfully every time, so without the reset the
		// delay climbs to the cap and stays there — 30s down out of every 45s, forever.
		if proved {
			delay = base
		}

		// Exponential backoff to the cap, with equal jitter so daemons that dropped together do
		// not all retry on the same tick. A relay restart comes back in seconds; a long outage
		// should not be hammered.
		if !sleep(ctx, jitter(delay)) {
			return
		}
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
}

// connectOnce runs one connection lifetime. onConnected fires the moment the peer is proven alive,
// so Run can tell a flap from an outage and reset its backoff.
func (r *TunnelReconnector) connectOnce(ctx context.Context, onConnected func()) error {
	wsURL, err := r.clientURL()
	if err != nil {
		return err
	}

	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var header map[string][]string
	if token := strings.TrimSpace(r.Token); token != "" {
		// The daemon password travels as a subprotocol because a browser cannot set an
		// Authorization header on a WebSocket; the server-side check already accepts this form.
		header = map[string][]string{"Sec-WebSocket-Protocol": {"byspace.bearer." + token}}
	}

	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return fmt.Errorf("cannot reach relay: %w", err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 * 1024 * 1024)

	raw := &relayTransport{ctx: ctx, ws: ws}

	var session *e2ee.ClientSession
	if key := strings.TrimSpace(r.PeerPublicKey); key != "" {
		peerKey, keyErr := e2ee.ImportKey(key)
		if keyErr != nil {
			return fmt.Errorf("invalid peer public key: %w", keyErr)
		}
		// A per-connection key unless this daemon has its own. With its own key the target can see
		// who is connecting; a fresh key is anonymous and can only pass a target that grants nothing.
		localKey, keyErr := e2ee.GenerateKeyPair()
		if r.LocalKey != nil {
			localKey, keyErr = *r.LocalKey, nil
		}
		if keyErr != nil {
			return keyErr
		}
		session = e2ee.NewClientSession(raw, localKey)
		if beginErr := session.Begin(peerKey); beginErr != nil {
			return beginErr
		}
	}

	conn := &relayPeer{
		transport: raw,
		session:   session,
		frames:    make(chan Frame, 64),
		done:      make(chan struct{}),
		logf:      r.Logf,
		ping:      ws.Ping,
	}
	go conn.readLoop()
	conn.startKeepalive()

	// "Connected" has to mean the peer answered, not that the relay accepted our socket.
	//
	// The relay keeps a client socket open when no daemon is registered for that serverId — it has
	// to, because either side may arrive first. So a successful dial proves only that Cloudflare
	// took the connection: a stopped peer looked identical to a live one, and the tunnels page
	// showed "Connected" for a host that was not running.
	//
	// The end-to-end handshake is the proof. It cannot complete without the peer decrypting and
	// replying, so waiting for it turns the state into something the user can trust.
	if session != nil {
		if err := conn.waitHandshake(); err != nil {
			_ = conn.Close()
			<-conn.done
			return err
		}
	}

	if onConnected != nil {
		onConnected()
	}
	if r.OnState != nil {
		r.OnState(StateConnected)
	}
	if r.OnPeer != nil {
		r.OnPeer(conn)
	}

	<-conn.done
	return conn.err
}

// waitHandshake blocks until the end-to-end session is established or the connection ends.
//
// Polled rather than notified because the session reports readiness as a boolean: the alternative
// is plumbing a channel through the e2ee client for the one caller that wants to wait on it.
func (p *relayPeer) waitHandshake() error {
	deadline := time.Now().Add(handshakeTimeout)
	for {
		if p.session == nil || p.session.IsReady() {
			return nil
		}
		select {
		case <-p.done:
			if p.err != nil {
				return p.err
			}
			return errors.New("connection ended before the peer answered")
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return errors.New("peer did not complete the handshake")
		}
	}
}

// clientURL builds the relay URL for the initiator role.
func (r *TunnelReconnector) clientURL() (string, error) {
	if strings.TrimSpace(r.PeerServerID) == "" {
		return "", errors.New("tunnel needs a peer serverId")
	}
	u, err := url.Parse(r.RelayURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("serverId", r.PeerServerID)
	q.Set("role", "client")
	q.Set("v", "2")
	u.RawQuery = q.Encode()
	// Set by hand: url.Encode escapes nothing here, but the relay rejects an empty v or role and
	// silently 404s on a path it does not recognise, which is a much worse error to debug than a
	// 400 with a reason.
	u.Path = "/ws"
	return u.String(), nil
}

type relaySocket interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
	Close(websocket.StatusCode, string) error
}

// relayTransport adapts a websocket to e2ee.Transport.
type relayTransport struct {
	ctx context.Context
	ws  relaySocket
}

func (t *relayTransport) SendText(text string) error {
	return t.ws.Write(t.ctx, websocket.MessageText, []byte(text))
}

func (t *relayTransport) SendBinary(data []byte) error {
	return t.ws.Write(t.ctx, websocket.MessageBinary, data)
}

func (t *relayTransport) Close(code int, reason string) error {
	return t.ws.Close(websocket.StatusCode(code), reason)
}

// relayPeer is the PeerConn backed by a relay websocket.
type relayPeer struct {
	transport *relayTransport
	// ping is the transport's protocol ping. Injected so a test can drive the keepalive without a
	// live relay.
	ping    func(context.Context) error
	session *e2ee.ClientSession

	frameMu sync.Mutex
	frames  chan Frame
	done    chan struct{}
	once    sync.Once
	err     error
	logf    func(string, ...any)
}

// readLoop decrypts inbound frames and delivers them.
func (p *relayPeer) readLoop() {
	defer p.finish(nil)

	for {
		msgType, data, err := p.transport.ws.Read(p.transport.ctx)
		if err != nil {
			p.logf("tunnel relay socket read ended: %v", err)
			p.finish(err)
			return
		}

		rawFrame := e2ee.Frame{Data: data, IsBinary: msgType == websocket.MessageBinary}
		var plain *e2ee.Frame
		var decErr error
		if p.session != nil {
			plain, decErr = p.session.Receive(rawFrame)
			if decErr != nil {
				p.finish(decErr)
				return
			}
			if plain == nil {
				// Handshake traffic; nothing to deliver.
				continue
			}
		} else {
			plain = &rawFrame
		}

		if plain.IsBinary {
			frame, ok := DecodeFrame(plain.Data)
			if !ok {
				// Not a tunnel frame. The relay forwards whatever the peer sends, so a foreign
				// frame is a protocol error worth reporting once rather than ignoring forever.
				p.logf("tunnel: peer sent a frame that is not a tunnel frame")
				continue
			}
			if !p.deliver(frame) {
				return
			}
		}
	}
}

// A socket read can complete after finish has closed frames. Check done under the
// same lock as close so a late frame never enters the select with a closed send.
func (p *relayPeer) deliver(frame Frame) bool {
	p.frameMu.Lock()
	defer p.frameMu.Unlock()
	select {
	case <-p.done:
		return false
	default:
	}

	select {
	case p.frames <- frame:
		return true
	case <-p.done:
		return false
	}
}

// startKeepalive pings the relay so the middle of the path never sees an idle socket.
//
// A tunnel is idle most of the time: it forwards traffic only when a local client connects. Left
// silent, the connection was torn down roughly every minute — observed as a repeating
// `StatusServiceRestart "Server disconnected"` in the daemon log while both ends were healthy. The
// daemon's control channel already pings for the same reason (`relayPingInterval` in server.go);
// this is the tunnel's copy of that, and a protocol ping is answered at Cloudflare's edge without
// waking the Durable Object, so it costs nothing.
//
// A failed ping is fatal on purpose: a socket that cannot complete a round trip within the timeout
// is not usable for a stream, and letting it linger hides the breakage until traffic hits it.
func (p *relayPeer) startKeepalive() {
	// Read the cadence in the calling goroutine, not the spawned one. These are test seams that a
	// test mutates; reading them inside the goroutine races with that write, and the goroutine
	// outlives connectOnce so joining the reconnect loop would not order the read.
	interval, timeout := tunnelPingInterval, tunnelPingTimeout
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.done:
				return
			case <-ticker.C:
				if p.ping == nil {
					return
				}
				ctx, cancel := context.WithTimeout(p.pingContext(), timeout)
				err := p.ping(ctx)
				cancel()
				if err != nil {
					p.finish(fmt.Errorf("tunnel ping failed: %w", err))
					return
				}
			}
		}
	}()
}

// pingContext is the context a ping runs under: the transport's, when there is one.
func (p *relayPeer) pingContext() context.Context {
	if p.transport != nil && p.transport.ctx != nil {
		return p.transport.ctx
	}
	return context.Background()
}

// finish closes the frame channel exactly once.
func (p *relayPeer) finish(err error) {
	p.once.Do(func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			p.err = err
		}
		// Wake a delivery blocked on a full buffer before waiting for its lock.
		close(p.done)
		p.frameMu.Lock()
		close(p.frames)
		p.frameMu.Unlock()
	})
}

func (p *relayPeer) Send(frame Frame) error {
	select {
	case <-p.done:
		return ErrPeerClosed
	default:
	}
	encoded, err := EncodeFrame(frame.Opcode, frame.TunnelID, frame.Payload)
	if err != nil {
		return err
	}
	if p.session != nil {
		if sendErr := p.session.Send(e2ee.Frame{Data: encoded, IsBinary: true}); sendErr != nil {
			return sendErr
		}
		return nil
	}
	return p.transport.SendBinary(encoded)
}

func (p *relayPeer) Frames() <-chan Frame { return p.frames }
func (p *relayPeer) Err() error           { return p.err }

func (p *relayPeer) Close() error {
	p.finish(nil)
	return p.transport.ws.Close(websocket.StatusNormalClosure, "")
}
