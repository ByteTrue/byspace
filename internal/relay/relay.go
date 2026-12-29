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
	peer := &peerConn{ws: ws, conn: conn, bytesOut: &s.bytesOut}
	router := Router{}

	router.BeforeRegister(room, conn)
	if !room.add(peer, conn.Tags()) {
		// One room's socket count is bounded; a full room asks the client to back off instead of
		// spawning another read goroutine. Close after Accept so the client sees a real close code.
		_ = ws.Close(websocket.StatusCode(StatusTryAgainLater), "relay room full")
		return
	}
	s.activeConns.Add(1)
	defer func() {
		s.activeConns.Add(-1)
		room.remove(peer)
	}()

	router.Connected(r.Context(), room, room.frames, peer, conn)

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

// The registry and queue share frames.mu so a zero-client interval cannot
// disappear between removing a socket and running its teardown.
type sessionRoom struct {
	tagged map[string][]Peer
	frames *frameBuffer
	conns  int
}

func newSessionRoom() *sessionRoom {
	frames := newFrameBuffer()
	frames.attaching = make(map[string]Peer)
	return &sessionRoom{
		tagged: make(map[string][]Peer),
		frames: frames,
	}
}

// add registers a peer unless the room is at its socket cap. The check and the increment share one
// lock acquisition: checking first and adding later let concurrent handshakes all pass at conns-1
// and overshoot the cap by the number in flight.
func (r *sessionRoom) add(p Peer, tags []string) bool {
	r.frames.mu.Lock()
	defer r.frames.mu.Unlock()
	if r.conns >= MaxRoomConns {
		return false
	}
	r.conns++
	for _, tag := range tags {
		r.tagged[tag] = append(r.tagged[tag], p)
		if cid, ok := strings.CutPrefix(tag, "server:"); ok {
			r.frames.attaching[cid] = p
			if q := r.frames.queues[cid]; q != nil {
				q.next = nil
			}
		}
	}
	return true
}

func (r *sessionRoom) remove(p Peer) {
	cid := p.ConnectionID()
	r.frames.mu.Lock()
	isClient := slices.Contains(r.tagged["client:"+cid], p)
	isData := slices.Contains(r.tagged["server:"+cid], p)
	r.conns--
	for tag, list := range r.tagged {
		next := slices.DeleteFunc(list, func(item Peer) bool { return item == p })
		if len(next) == 0 {
			delete(r.tagged, tag)
		} else {
			r.tagged[tag] = next
		}
	}
	clients := r.tagged["client:"+cid]
	if isClient && len(clients) == 0 {
		r.frames.dropLocked(cid)
		delete(r.frames.attaching, cid)
		servers := r.tagged["server:"+cid]
		delete(r.tagged, "server:"+cid)
		r.frames.mu.Unlock()
		clientGone(context.Background(), r, cid, servers)
		return
	}
	if isData {
		if r.frames.attaching[cid] == p {
			delete(r.frames.attaching, cid)
		}
		// A replacement may leave before the old write returns. Park the
		// suffix unless another attachment has already claimed it.
		q := r.frames.queues[cid]
		if q != nil && q.sending && (q.next == nil || slices.Contains(q.next.peers, p)) {
			q.next = &destination{}
		}
		remaining := slices.Clone(clients)
		r.frames.mu.Unlock()
		serverGone(remaining)
		return
	}
	r.frames.mu.Unlock()
}

func (r *sessionRoom) Peers(tag string) []Peer {
	r.frames.mu.Lock()
	defer r.frames.mu.Unlock()
	src := r.tagged[tag]
	out := make([]Peer, len(src))
	copy(out, src)
	return out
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
