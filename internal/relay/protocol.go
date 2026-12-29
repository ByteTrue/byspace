package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// CurrentVersion is the relay protocol version: one control channel plus one
	// data channel per client connection. The relay rejects every other value,
	// including an absent one, so a stale client fails loudly instead of being
	// routed as a data socket.
	CurrentVersion = "2"
	// MaxBufferedFrames caps the frames held for a daemon that is not connected.
	MaxBufferedFrames = 200
	// MaxBufferedBytesPerConn bounds retained copies. A direct write can still
	// carry a frame up to the 64 MiB read limit.
	MaxBufferedBytesPerConn = 4 << 20
	// MaxBufferedBytesTotal is the hard ceiling for one room's offline buffer. The hosted relay runs
	// in a 128MiB Durable Object, so the buffer must leave room for sockets and heap; one client
	// flooding bytes while its daemon is offline must not exhaust it.
	MaxBufferedBytesTotal = 32 << 20
	// MaxBufferedConns caps how many distinct connections a room buffers for. Without it a client
	// could open endless connections, each holding a few bytes, and grow the map without bound.
	MaxBufferedConns = 256
	// MaxRoomConns caps live sockets one room holds on the self-hosted Go relay. Each socket is a
	// read goroutine plus a write mutex, so an unbounded room is a resource-exhaustion vector. The
	// hosted relay bounds this per Durable Object instead; this is the Go server's own ceiling.
	MaxRoomConns = 512
)

// Router holds the transport-independent relay behaviour. It carries no state:
// everything it needs arrives per call, because the Cloudflare Workers build
// gets a fresh instance per request trigger.
type Router struct{}

func randomID16() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// MessageType mirrors the WebSocket message kinds the relay forwards. It is
// deliberately the relay's own type rather than coder/websocket's: the same
// routing code has to run on the Go server build and on the Cloudflare
// Workers build, and only the transport adapter should know which library is
// underneath.
type MessageType int

const (
	MessageText MessageType = iota + 1
	MessageBinary
)

// StatusCode is a WebSocket close code.
type StatusCode int

const (
	// StatusNormalClosure closes without a reason.
	StatusNormalClosure StatusCode = 1000
	// StatusGoingAway closes a peer whose counterpart disconnected.
	StatusGoingAway StatusCode = 1001
	// StatusPolicyViolation closes a peer that a newer connection replaced.
	StatusPolicyViolation StatusCode = 1008
	// StatusInternalError closes a peer the relay could no longer write to.
	StatusInternalError StatusCode = 1011
	// StatusServiceRestart closes a client because its daemon went away.
	StatusServiceRestart StatusCode = 1012
	// StatusTryAgainLater asks a client to use its reconnect backoff, not retry in a tight loop.
	StatusTryAgainLater StatusCode = 1013
)

// Peer is one connection as the routing code sees it.
type Peer interface {
	// Send writes one frame to the connection.
	Send(ctx context.Context, mt MessageType, data []byte) error
	// Close ends the connection. It must be safe to call more than once.
	Close(code StatusCode, reason string)
	// ConnectionID is the connection this peer carries on a data socket, or ""
	// for the control channel.
	ConnectionID() string
}

// Room resolves the peers a tag currently points at. On the Go server the
// implementation is an in-memory map; inside a Durable Object it is the
// runtime's own WebSocket registry.
type Room interface {
	Peers(tag string) []Peer
}

// connMeta is everything the routing code needs to know about one connection.
type connMeta struct {
	ServerID     string
	Role         string
	ConnectionID string
}

// ServerControl reports whether this connection is the control channel.
func (m connMeta) ServerControl() bool {
	return m.Role == "server" && m.ConnectionID == ""
}

// ServerData reports whether this connection is a server data channel.
func (m connMeta) ServerData() bool {
	return m.Role == "server" && m.ConnectionID != ""
}

// parseWSQuery validates a /ws query string. It returns the parsed metadata
// and, on failure, the message the caller should answer with.
func parseWSQuery(q url.Values) (connMeta, string) {
	meta := connMeta{
		ServerID:     strings.TrimSpace(q.Get("serverId")),
		Role:         strings.TrimSpace(q.Get("role")),
		ConnectionID: strings.TrimSpace(q.Get("connectionId")),
	}

	if meta.Role != "server" && meta.Role != "client" {
		return meta, "Missing or invalid role parameter"
	}
	if meta.ServerID == "" {
		return meta, "Missing serverId parameter"
	}
	if strings.TrimSpace(q.Get("v")) != CurrentVersion {
		return meta, "Invalid v parameter (expected 2)"
	}
	if meta.Role == "client" && meta.ConnectionID == "" {
		meta.ConnectionID = "conn_" + randomID16()
	}
	return meta, ""
}

// closeReplaced closes whichever connection this new one supersedes. It must
// run before the new peer is registered, or it would close itself.
func (Router) closeReplaced(room Room, meta connMeta) {
	if meta.Role == "client" {
		// A data socket can precede its client, including a late dial from a
		// previous lifetime. It cannot stand in for the new client's handshake.
		if len(room.Peers("client:"+meta.ConnectionID)) == 0 {
			closeUnboundPeers(room.Peers("server:" + meta.ConnectionID))
		}
		return
	}
	if meta.ServerControl() {
		closeReplacedPeers(room.Peers("server-control"))
		return
	}
	if meta.ServerData() {
		closeReplacedPeers(room.Peers("server:" + meta.ConnectionID))
	}
}

// connected runs the bookkeeping a freshly registered peer needs: tell the
// control channel about a new client, hand a control channel the current
// roster, and replay anything buffered while a daemon was disconnected.
func (Router) connected(ctx context.Context, room Room, buf *frameBuffer, self Peer, meta connMeta) {
	if meta.Role == "client" {
		notifyControls(ctx, room, map[string]any{
			"type":         "connected",
			"connectionId": meta.ConnectionID,
		})
	}
	if meta.ServerControl() {
		_ = sendJSON(ctx, self, map[string]any{
			"type":          "sync",
			"connectionIds": listConnectionIDs(room),
		})
	}
	if meta.ServerData() {
		buf.attach(ctx, meta.ConnectionID, self)
	}
}

// frame routes one inbound frame. It is the whole of the relay's per-message
// behaviour, shared by the blocking read loop on the server and by the
// per-message trigger inside a Durable Object.
func (Router) frame(ctx context.Context, room Room, buf *frameBuffer, self Peer, meta connMeta, mt MessageType, data []byte) {
	if meta.ConnectionID == "" {
		// Only the control channel reaches here; it speaks ping/pong and
		// nothing else.
		if mt == MessageText {
			var ping struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(data, &ping) == nil && ping.Type == "ping" {
				_ = sendJSON(ctx, self, map[string]any{
					"type": "pong",
					"ts":   time.Now().UnixMilli(),
				})
			}
		}
		return
	}

	if meta.Role == "client" {
		buf.forward(ctx, room, meta.ConnectionID, self, rawFrame{mt, data})
		return
	}

	for _, cli := range clientsForData(room, meta.ConnectionID, self) {
		_ = cli.Send(ctx, mt, data)
	}
}

// Concurrent registries must validate the sender and snapshot its clients
// together. The Worker resolves its tags synchronously within one trigger.
func clientsForData(room Room, cid string, self Peer) []Peer {
	if registry, ok := room.(interface{ clientsForData(string, Peer) []Peer }); ok {
		return registry.clientsForData(cid, self)
	}
	return room.Peers("client:" + cid)
}

// disconnected runs the teardown a dropped peer needs.
func (Router) disconnected(ctx context.Context, room Room, buf *frameBuffer, meta connMeta) {
	if meta.ConnectionID == "" {
		return
	}
	if meta.Role == "client" {
		if len(room.Peers("client:"+meta.ConnectionID)) > 0 {
			// Another socket is still carrying this connection.
			return
		}
		buf.Drop(meta.ConnectionID)
		clientGone(ctx, room, meta.ConnectionID, room.Peers("server:"+meta.ConnectionID))
		return
	}
	serverGone(room.Peers("client:" + meta.ConnectionID))
}

func clientGone(ctx context.Context, room Room, cid string, servers []Peer) {
	notifyControls(ctx, room, map[string]any{"type": "disconnected", "connectionId": cid})
	closeUnboundPeers(servers)
}

func closeUnboundPeers(servers []Peer) {
	for _, srv := range servers {
		srv.Close(StatusGoingAway, "Client disconnected")
	}
}

func serverGone(clients []Peer) {
	for _, cli := range clients {
		cli.Close(StatusServiceRestart, "Server disconnected")
	}
}

func closeReplacedPeers(peers []Peer) {
	for _, peer := range peers {
		peer.Close(StatusPolicyViolation, "Replaced by new connection")
	}
}

func notifyControls(ctx context.Context, room Room, msg any) {
	for _, ctrl := range room.Peers("server-control") {
		if err := sendJSON(ctx, ctrl, msg); err != nil {
			ctrl.Close(StatusInternalError, "Control send failed")
		}
	}
}

func sendJSON(ctx context.Context, peer Peer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return peer.Send(ctx, MessageText, b)
}

func listConnectionIDs(room Room) []string {
	seen := make(map[string]struct{})
	out := []string{}
	for _, peer := range room.Peers("client") {
		cid := peer.ConnectionID()
		if cid == "" {
			continue
		}
		if _, ok := seen[cid]; ok {
			continue
		}
		seen[cid] = struct{}{}
		out = append(out, cid)
	}
	return out
}

// rawFrame is one buffered frame.
type rawFrame struct {
	mt   MessageType
	data []byte
}

// Each queue belongs to one uninterrupted client lifetime. Only its elected
// caller drains it. A new attachment can hand that caller a new destination
// while a write is blocked, without starting another writer.
type deliveryQueue struct {
	pending      []rawFrame
	borrowedFrom Peer
	sending      bool
	target       *destination
}

type destination struct {
	ctx   context.Context
	peers []Peer
}

type bufferUsage struct {
	frames, bytes int
}

// Retained heads stay charged while outside the lock, even if their client
// leaves and the same ID is reused before Send returns.
type frameBuffer struct {
	mu     sync.Mutex
	queues map[string]*deliveryQueue
	held   map[string]bufferUsage
	total  int
	// The concurrent Go registry records a socket before Connected can run.
	// Worker registration is synchronous and has no stable Peer wrappers.
	attaching map[string]*destination
}

func newFrameBuffer() *frameBuffer {
	return &frameBuffer{queues: make(map[string]*deliveryQueue), held: make(map[string]bufferUsage)}
}

// Reject excess input instead of silently removing part of an ordered stream.
func (b *frameBuffer) retain(cid string, f *rawFrame) bool {
	used, exists := b.held[cid]
	noSlot := !exists && len(b.held) >= MaxBufferedConns
	size := len(f.data)
	connectionFull := used.frames >= MaxBufferedFrames || used.bytes+size > MaxBufferedBytesPerConn
	overBudget := noSlot || connectionFull || b.total+size > MaxBufferedBytesTotal
	if overBudget {
		return false
	}
	used.frames++
	used.bytes += size
	b.held[cid] = used
	b.total += size
	owned := make([]byte, size)
	copy(owned, f.data)
	f.data = owned
	return true
}

func (b *frameBuffer) release(cid string, f rawFrame) {
	used := b.held[cid]
	used.frames--
	used.bytes -= len(f.data)
	b.total -= len(f.data)
	if used.frames == 0 {
		delete(b.held, cid)
	} else {
		b.held[cid] = used
	}
}

// Drop retires all queued frames when the registry confirms the last client
// has left. A hibernating host can also observe that boundary on admission.
func (b *frameBuffer) Drop(cid string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dropLocked(cid)
}

func (b *frameBuffer) dropLocked(cid string) {
	delete(b.attaching, cid)
	q := b.queues[cid]
	if q == nil {
		return
	}
	delete(b.queues, cid)
	q.target = nil
	// The returning sender owns the in-flight head's charge.
	pending := q.pending
	if q.sending {
		pending = pending[1:]
		q.pending = q.pending[:1]
	}
	for _, f := range pending {
		b.release(cid, f)
	}
	clear(pending)
}

// An idle live send borrows the input slice, even above the offline limit.
// Before admitting a follower reserve the head first, in case its write fails.
func (b *frameBuffer) ownHead(cid string, q *deliveryQueue) bool {
	if q.borrowedFrom == nil {
		return true
	}
	if !b.retain(cid, &q.pending[0]) {
		return false
	}
	q.borrowedFrom = nil
	return true
}

func (b *frameBuffer) forward(ctx context.Context, room Room, cid string, client Peer, f rawFrame) {
	b.mu.Lock()
	// A Go reader can pause after Read while 1012 retires its socket and
	// a new client takes the ID. The registry shares this queue lock.
	registry, concurrent := room.(interface{ activeClientLocked(string, Peer) bool })
	if concurrent && !registry.activeClientLocked(cid, client) {
		b.mu.Unlock()
		return
	}
	if q := b.queues[cid]; q != nil {
		// An empty queue fences an ambiguous write that could not fit.
		ok := len(q.pending) != 0 && b.ownHead(cid, q) && b.retain(cid, &f)
		if ok {
			q.pending = append(q.pending, f)
		}
		b.mu.Unlock()
		if !ok {
			client.Close(StatusTryAgainLater, "Relay buffer full")
		}
		return
	}

	// Elect before lookup so neither an arrival nor an attach can overtake f.
	q := &deliveryQueue{sending: true, pending: []rawFrame{f}, borrowedFrom: client}
	b.queues[cid] = q
	// Registration makes the socket eligible immediately. Claim it once,
	// so its delayed Connected cannot retry its own failed direct write.
	if target := b.attaching[cid]; target != nil {
		q.target = target
		delete(b.attaching, cid)
	}
	// A concurrent removal invalidates the snapshot, but a surviving
	// sibling can still carry the frame. An attach supplies its own target.
	for {
		needsLookup := b.queues[cid] == q && q.target == nil
		if !needsLookup {
			break
		}
		lookup := &destination{ctx: ctx}
		q.target = lookup
		b.mu.Unlock()
		peers := room.Peers("server:" + cid)
		b.mu.Lock()
		if q.target == lookup {
			lookup.peers = peers
		}
	}
	b.drainLocked(cid, q)
}

// The Go registry calls these transitions under the room lock. A delayed
// Connected cannot take over a newer peer's drain.
func (b *frameBuffer) registerLocked(ctx context.Context, cid string, peer Peer) {
	target := &destination{ctx, []Peer{peer}}
	q := b.queues[cid]
	active := q != nil && q.sending
	if active {
		q.target = target
		delete(b.attaching, cid)
		return
	}
	b.attaching[cid] = target
}

func (b *frameBuffer) unregisterLocked(cid string, peer Peer) {
	registration := b.attaching[cid]
	stillRegistering := registration != nil && registration.peers[0] == peer
	if stillRegistering {
		delete(b.attaching, cid)
	}
	q := b.queues[cid]
	noTarget := q == nil || q.target == nil
	if noTarget {
		return
	}
	peers := slices.Clone(q.target.peers)
	q.target.peers = slices.DeleteFunc(peers, func(other Peer) bool { return other == peer })
	if len(q.target.peers) == 0 {
		q.target = nil
	}
}

func (b *frameBuffer) attach(ctx context.Context, cid string, peer Peer) {
	b.mu.Lock()
	target := b.attaching[cid]
	if b.attaching != nil {
		stale := target == nil || target.peers[0] != peer
		if stale {
			b.mu.Unlock()
			return
		}
		delete(b.attaching, cid)
	}
	q := b.queues[cid]
	if q == nil {
		b.mu.Unlock()
		return
	}
	if len(q.pending) == 0 {
		delete(b.queues, cid)
		b.mu.Unlock()
		return
	}
	if target == nil {
		target = &destination{ctx, []Peer{peer}}
	}
	q.target = target
	if q.sending {
		b.mu.Unlock()
		return
	}
	q.sending = true
	b.drainLocked(cid, q)
}

func (d destination) send(f rawFrame) bool {
	delivered := false
	for _, peer := range d.peers {
		if peer.Send(d.ctx, f.mt, f.data) == nil {
			delivered = true
		}
	}
	return delivered
}

func (b *frameBuffer) pop(cid string, q *deliveryQueue) {
	if q.borrowedFrom == nil {
		b.release(cid, q.pending[0])
	}
	q.borrowedFrom = nil
	q.pending[0] = rawFrame{}
	q.pending = q.pending[1:]
}

// drainLocked consumes the lock. A write error leaves delivery unknown.
// Retry the same head before the unattempted suffix only on another attach
// in this lifetime. A successful sibling settles the head.
func (b *frameBuffer) drainLocked(cid string, q *deliveryQueue) {
	for b.queues[cid] == q {
		target := q.target
		// Removal may replace the peer list during a write. Take a stable
		// snapshot while keeping the attachment identity for completion.
		var dest destination
		if target != nil {
			dest = *target
		}
		head := q.pending[0]
		b.mu.Unlock()
		delivered := dest.send(head)
		b.mu.Lock()
		if b.queues[cid] != q {
			break
		}
		if delivered {
			b.pop(cid, q)
			if len(q.pending) == 0 {
				delete(b.queues, cid)
				b.mu.Unlock()
				return
			}
			continue
		}
		if !b.ownHead(cid, q) {
			client := q.borrowedFrom
			// A failed live write must still block followers when no copy
			// can fit. Keep no bytes, and clear only on attach or departure.
			newTarget := q.target != nil && q.target != target
			canForget := len(dest.peers) == 0 || newTarget
			if canForget {
				delete(b.queues, cid)
			} else {
				*q = deliveryQueue{}
			}
			b.mu.Unlock()
			client.Close(StatusTryAgainLater, "Relay buffer full")
			dest.closeFailedPeers()
			return
		}
		if q.target == target {
			q.target = nil
		}
		b.mu.Unlock()
		dest.closeFailedPeers()
		b.mu.Lock()
		waitForAttach := b.queues[cid] == q && q.target == nil
		if waitForAttach {
			q.sending = false
			b.mu.Unlock()
			return
		}
	}
	b.pop(cid, q)
	b.mu.Unlock()
}

func (d destination) closeFailedPeers() {
	for _, peer := range d.peers {
		peer.Close(StatusInternalError, "Send failed")
	}
}

// Connection is one accepted WebSocket as the routing code sees it. A
// transport adapter parses the query string once and hands the result to every
// Router method, so the Cloudflare build (which has no long-lived read loop)
// and the Go server build share the exact same decisions.
type Connection struct {
	meta connMeta
}

// NewConnection validates a /ws query string. problem is non-empty when the
// request must be rejected with it.
func NewConnection(query url.Values) (Connection, string) {
	meta, problem := parseWSQuery(query)
	return Connection{meta: meta}, problem
}

// Role is "server" or "client".
func (c Connection) Role() string { return c.meta.Role }

// ConnectionID is the connection this socket carries on a data socket, or ""
// for the control channel.
func (c Connection) ConnectionID() string { return c.meta.ConnectionID }

// ServerID is the server this socket belongs to. The Durable Object writes it
// onto the socket so a later, post-hibernation instance can rebuild the
// Connection without the original request.
func (c Connection) ServerID() string { return c.meta.ServerID }

// Tags are the Room tags a peer with this connection must be registered under.
func (c Connection) Tags() []string {
	switch {
	case c.meta.Role == "client":
		return []string{"client", "client:" + c.meta.ConnectionID}
	case c.meta.ServerControl():
		return []string{"server-control"}
	default:
		return []string{"server", "server:" + c.meta.ConnectionID}
	}
}

// FrameBuffer holds frames a client sent while its daemon was disconnected.
type FrameBuffer = frameBuffer

// NewFrameBuffer returns the buffer a Room needs to hold frames for a daemon
// that is not currently connected.
func NewFrameBuffer() *FrameBuffer { return newFrameBuffer() }

// BeforeRegister closes whichever connection this one supersedes.
func (r Router) BeforeRegister(room Room, conn Connection) {
	r.closeReplaced(room, conn.meta)
}

// Connected runs the bookkeeping a freshly registered peer needs.
func (r Router) Connected(ctx context.Context, room Room, buf *frameBuffer, self Peer, conn Connection) {
	r.connected(ctx, room, buf, self, conn.meta)
}

// Message routes one inbound frame.
func (r Router) Message(ctx context.Context, room Room, buf *frameBuffer, self Peer, conn Connection, mt MessageType, data []byte) {
	r.frame(ctx, room, buf, self, conn.meta, mt, data)
}

// Disconnected runs the teardown a dropped peer needs.
func (r Router) Disconnected(ctx context.Context, room Room, buf *frameBuffer, conn Connection) {
	r.disconnected(ctx, room, buf, conn.meta)
}

// RoomKey identifies the room a connection belongs to. The version prefix is part of the Durable
// Object name; it is not the wire protocol version. A Durable Object never moves after it is
// created, so bumping the version is the only way to move a room (see RoomKeyVersion), and a bump
// strands the sockets still in the old room until they reconnect.
const RoomKeyVersion = 3

// RoomKey is the Durable Object name for one server's room.
func (c Connection) RoomKey() string {
	return "relay-v" + strconv.Itoa(RoomKeyVersion) + ":" + c.meta.ServerID
}
