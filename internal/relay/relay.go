package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/webui"
)

// Options configures a Relay HTTP/WebSocket handler.
type Options struct {
	WebDir      string
	WebUI       *webui.Handler
	UpstreamURL string
	// ObserveFrame runs before the shared router handles an inbound frame. Tests use it to count
	// uploads at the relay boundary without replacing the router or any socket behavior.
	ObserveFrame func(conn Connection)
	// ObserveSocket exposes accepted data sockets to lifecycle tests. Production leaves it nil.
	ObserveSocket func(conn Connection, ws *websocket.Conn)
}

// StatsSnapshot holds anonymous aggregate counters for a self-hosted relay instance.
type StatsSnapshot struct {
	ActiveConns int64 `json:"activeConns"`
	ActiveRooms int   `json:"activeRooms"`
	FramesIn    int64 `json:"framesIn"`
	BytesIn     int64 `json:"bytesIn"`
	BytesOut    int64 `json:"bytesOut"`
}

// Server implements the BySpace Relay HTTP and WebSocket protocol (v2)
// on top of a plain Go HTTP server.
type Server struct {
	mu            sync.Mutex
	rooms         map[string]*sessionRoom
	webUI         *webui.Handler
	cutoverProxy  http.Handler
	observeFrame  func(Connection)
	observeSocket func(Connection, *websocket.Conn)
	activeConns   atomic.Int64
	framesIn      atomic.Int64
	bytesIn       atomic.Int64
	bytesOut      atomic.Int64
}

// Stats returns the current anonymous aggregate relay counters.
func (s *Server) Stats() StatsSnapshot {
	s.mu.Lock()
	activeRooms := len(s.rooms)
	s.mu.Unlock()
	return StatsSnapshot{
		ActiveConns: s.activeConns.Load(),
		ActiveRooms: activeRooms,
		FramesIn:    s.framesIn.Load(),
		BytesIn:     s.bytesIn.Load(),
		BytesOut:    s.bytesOut.Load(),
	}
}

// StatsHandler returns an HTTP handler serving Stats as JSON for a loopback/private metrics port.
func (s *Server) StatsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Stats())
	})
	return mux
}

// NewServer creates a new Relay Server instance.
func NewServer(opts Options) *Server {
	ui := opts.WebUI
	if ui == nil {
		ui = webui.NewHandler(opts.WebDir)
	}
	upstream := strings.TrimSpace(opts.UpstreamURL)
	if upstream == "" {
		upstream = strings.TrimSpace(os.Getenv("BYSPACE_RELAY_UPSTREAM"))
	}
	var proxy http.Handler
	if upstream != "" {
		if target, err := url.Parse(upstream); err == nil && target.Host != "" {
			proxy = httputil.NewSingleHostReverseProxy(target)
		}
	}
	return &Server{
		rooms:         make(map[string]*sessionRoom),
		webUI:         ui,
		cutoverProxy:  proxy,
		observeFrame:  opts.ObserveFrame,
		observeSocket: opts.ObserveSocket,
	}
}

func (s *Server) acquireRoom(key string) *sessionRoom {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[key]
	if !ok {
		room = newSessionRoom()
		s.rooms[key] = room
	}
	return room
}

// ServeHTTP handles /health, /ws, and optional static web UI routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.cutoverProxy != nil {
		s.cutoverProxy.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		return
	}

	if r.URL.Path == "/ws" {
		s.handleWS(w, r)
		return
	}

	if s.webUI != nil && s.webUI.TryServe(w, r) {
		return
	}

	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("Not found"))
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, problem := NewConnection(r.URL.Query())
	if problem != "" {
		http.Error(w, problem, http.StatusBadRequest)
		return
	}

	// The upgrade and closing a replaced peer can both block across ID reuse.
	// Bind the incoming data handler before either can yield to a new client.
	var lifetime *clientLifetime
	if conn.meta.ServerData() {
		s.mu.Lock()
		existing := s.rooms[conn.RoomKey()]
		s.mu.Unlock()
		if existing != nil {
			lifetime = existing.lifetime(conn.ConnectionID())
		}
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(64 * 1024 * 1024)
	if s.observeSocket != nil {
		s.observeSocket(conn, ws)
	}

	room := s.acquireRoom(conn.RoomKey())
	var peer Peer = &peerConn{ws: ws, conn: conn, bytesOut: &s.bytesOut}
	if conn.Role() == "client" {
		peer = &clientPeer{Peer: peer, room: room}
	} else if conn.meta.ServerControl() {
		peer = &controlPeer{Peer: peer, synced: make(chan struct{})}
	}
	router := Router{}

	if conn.meta.ServerControl() {
		router.BeforeRegister(room, conn)
	}
	if !room.add(r.Context(), peer, conn, lifetime) {
		return
	}
	s.activeConns.Add(1)
	defer func() {
		s.activeConns.Add(-1)
		room.remove(peer)
	}()

	room.connected(r.Context(), peer, conn)

	for {
		msgType, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		s.framesIn.Add(1)
		s.bytesIn.Add(int64(len(data)))
		if s.observeFrame != nil {
			s.observeFrame(conn)
		}
		router.Message(r.Context(), room, room.frames, peer, conn, fromWebsocketType(msgType), data)
	}
}

// peerConn adapts a coder/websocket connection to the transport-neutral Peer
// the routing code works with.
type peerConn struct {
	ws       *websocket.Conn
	conn     Connection
	writeMu  sync.Mutex
	bytesOut *atomic.Int64
}

func (p *peerConn) Send(ctx context.Context, mt MessageType, data []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.ws.Write(wctx, toWebsocketType(mt), data); err != nil {
		return err
	}
	if p.bytesOut != nil {
		p.bytesOut.Add(int64(len(data)))
	}
	return nil
}

func (p *peerConn) Close(code StatusCode, reason string) {
	_ = p.ws.Close(websocket.StatusCode(code), reason)
}

func (p *peerConn) ConnectionID() string {
	return p.conn.ConnectionID()
}

// An overflow closes just the sending client. Retire its routing identity
// before the transport waits for an acknowledgement. The reader still owns
// the physical connection slot until remove runs.
type clientPeer struct {
	Peer
	room *sessionRoom
}

func (p *clientPeer) Close(code StatusCode, reason string) {
	if code == StatusTryAgainLater {
		p.room.retire(p)
	}
	p.Peer.Close(code, reason)
}

// The registry publishes a control before its first sync. A forced
// departure and a new client must not overtake that initial snapshot.
type controlPeer struct {
	Peer
	synced chan struct{}
}

func (p *controlPeer) Send(ctx context.Context, kind MessageType, data []byte) error {
	select {
	case <-p.synced:
		return p.Peer.Send(ctx, kind, data)
	case <-ctx.Done():
		return ctx.Err()
	}
}

type clientLifetime struct {
	done       chan struct{}
	announcing sync.WaitGroup
}

// The registry and queue share frames.mu so a zero-client interval cannot
// disappear between removing a socket and running its teardown.
type sessionRoom struct {
	tagged    map[string][]Peer
	frames    *frameBuffer
	conns     int
	lifetimes map[string]*clientLifetime
}

func newSessionRoom() *sessionRoom {
	frames := newFrameBuffer()
	frames.attaching = make(map[string]*destination)
	return &sessionRoom{
		tagged:    make(map[string][]Peer),
		frames:    frames,
		lifetimes: make(map[string]*clientLifetime),
	}
}

// add registers a peer unless the room is at its socket cap. The check and the increment share one
// lock acquisition: checking first and adding later let concurrent handshakes all pass at conns-1
// and overshoot the cap by the number in flight.
func (r *sessionRoom) add(ctx context.Context, p Peer, conn Connection, lifetime *clientLifetime) bool {
	cid := conn.ConnectionID()
	r.frames.mu.Lock()
	if conn.meta.ServerData() {
		if code := r.replaceDataLocked(ctx, cid, lifetime); code != 0 {
			r.frames.mu.Unlock()
			p.Close(code, "Data registration superseded")
			return false
		}
	}
	if r.conns >= MaxRoomConns {
		r.frames.mu.Unlock()
		p.Close(StatusTryAgainLater, "relay room full")
		return false
	}
	r.conns++
	var unbound []Peer
	// Reserve capacity, but don't publish a reused ID to connected or sync
	// until the previous disconnected notification has left the room.
	if conn.Role() == "client" {
		for len(r.tagged["client:"+cid]) == 0 {
			previous := r.lifetimes[cid]
			if previous == nil {
				unbound = r.detachDataLocked(cid)
				r.lifetimes[cid] = &clientLifetime{done: make(chan struct{})}
				break
			}
			r.frames.mu.Unlock()
			select {
			case <-previous.done:
			case <-ctx.Done():
			}
			r.frames.mu.Lock()
			if ctx.Err() != nil {
				r.conns--
				r.frames.mu.Unlock()
				p.Close(StatusGoingAway, "Registration cancelled")
				return false
			}
		}
	}
	if conn.meta.ServerData() {
		// Retire the verified predecessors only when publishing their
		// replacement under the same lock. Until then their removal must
		// still force 1012. They count toward capacity until remove runs.
		delete(r.tagged, "server:"+cid)
		r.frames.registerLocked(ctx, cid, p)
	}
	for _, tag := range conn.Tags() {
		r.tagged[tag] = append(r.tagged[tag], p)
	}
	r.frames.mu.Unlock()
	closeUnboundPeers(unbound)
	return true
}

func (r *sessionRoom) activeClientLocked(cid string, p Peer) bool {
	return slices.Contains(r.tagged["client:"+cid], p)
}

func (r *sessionRoom) connected(ctx context.Context, p Peer, conn Connection) {
	if control, ok := p.(*controlPeer); ok {
		defer close(control.synced)
		p = control.Peer
	}
	if conn.Role() == "client" {
		// Closing an unbound data peer may have outlived this client.
		// Once a notification starts, order it before the last departure.
		cid := conn.ConnectionID()
		r.frames.mu.Lock()
		if !r.activeClientLocked(cid, p) {
			r.frames.mu.Unlock()
			return
		}
		lifetime := r.lifetimes[cid]
		lifetime.announcing.Add(1)
		r.frames.mu.Unlock()
		defer lifetime.announcing.Done()
	}
	Router{}.Connected(ctx, r, r.frames, p, conn)
}

func (r *sessionRoom) detachDataLocked(cid string) []Peer {
	// An empty queue fences a failed direct write that could not fit.
	// Its sender already owns the 1011 close. A replacement waiting for
	// Connected has a separate registration and still needs normal 1001.
	q := r.frames.queues[cid]
	failed := q != nil && len(q.pending) == 0 && r.frames.attaching[cid] == nil
	r.frames.dropLocked(cid)
	servers := r.tagged["server:"+cid]
	delete(r.tagged, "server:"+cid)
	if failed {
		return nil
	}
	return servers
}

func (r *sessionRoom) lifetime(cid string) *clientLifetime {
	r.frames.mu.Lock()
	defer r.frames.mu.Unlock()
	return r.lifetimes[cid]
}

// Check before taking the replacement snapshot and again before publication.
// The lifetime identifies the entire group of concurrent client sockets.
func (r *sessionRoom) replaceDataLocked(ctx context.Context, cid string, lifetime *clientLifetime) StatusCode {
	eligible := func() bool {
		departing := lifetime != nil && len(r.tagged["client:"+cid]) == 0
		return ctx.Err() == nil && !departing && r.lifetimes[cid] == lifetime
	}
	if !eligible() {
		return StatusGoingAway
	}
	old := slices.Clone(r.tagged["server:"+cid])
	if len(old) == 0 {
		return 0
	}
	r.frames.mu.Unlock()
	closeReplacedPeers(old)
	r.frames.mu.Lock()
	if !eligible() {
		return StatusGoingAway
	}
	// Another upgrade can finish while we close the same predecessor.
	// Only publish if every remaining peer was included in our close.
	for _, peer := range r.tagged["server:"+cid] {
		if !slices.Contains(old, peer) {
			return StatusPolicyViolation
		}
	}
	return 0
}

func (r *sessionRoom) remove(p Peer) {
	r.frames.mu.Lock()
	r.conns--
	r.retireLocked(p)
}

func (r *sessionRoom) retire(p Peer) {
	r.frames.mu.Lock()
	r.retireLocked(p)
}

// retireLocked consumes the lock. A late close can release a physical slot
// but cannot retire a different socket registered under the same ID.
func (r *sessionRoom) retireLocked(p Peer) {
	cid := p.ConnectionID()
	isClient := r.activeClientLocked(cid, p)
	isData := slices.Contains(r.tagged["server:"+cid], p)
	for tag, list := range r.tagged {
		next := slices.DeleteFunc(list, func(item Peer) bool { return item == p })
		if len(next) == 0 {
			delete(r.tagged, tag)
		} else {
			r.tagged[tag] = next
		}
	}
	var restarting []Peer
	if isData {
		r.frames.unregisterLocked(cid, p)
		// All of these exact clients are about to receive 1012. Fence
		// them together before waiting for even the first close reply.
		restarting = r.tagged["client:"+cid]
		delete(r.tagged, "client:"+cid)
		r.tagged["client"] = slices.DeleteFunc(r.tagged["client"], func(item Peer) bool {
			return slices.Contains(restarting, item)
		})
	}
	lastClient := isClient && len(r.tagged["client:"+cid]) == 0
	if !lastClient && len(restarting) == 0 {
		r.frames.mu.Unlock()
		return
	}
	servers := r.detachDataLocked(cid)
	lifetime := r.lifetimes[cid]
	r.frames.mu.Unlock()
	lifetime.announcing.Wait()
	clientGone(context.Background(), r, cid, servers)
	r.frames.mu.Lock()
	close(lifetime.done)
	delete(r.lifetimes, cid)
	r.frames.mu.Unlock()
	serverGone(restarting)
}

func (r *sessionRoom) Peers(tag string) []Peer {
	r.frames.mu.Lock()
	defer r.frames.mu.Unlock()
	return slices.Clone(r.tagged[tag])
}

func (r *sessionRoom) clientsForData(cid string, self Peer) []Peer {
	r.frames.mu.Lock()
	defer r.frames.mu.Unlock()
	if !slices.Contains(r.tagged["server:"+cid], self) {
		return nil
	}
	return slices.Clone(r.tagged["client:"+cid])
}

func toWebsocketType(mt MessageType) websocket.MessageType {
	if mt == MessageBinary {
		return websocket.MessageBinary
	}
	return websocket.MessageText
}

func fromWebsocketType(mt websocket.MessageType) MessageType {
	if mt == websocket.MessageBinary {
		return MessageBinary
	}
	return MessageText
}
