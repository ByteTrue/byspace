package relay

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	maxFrames        = 200      // upstream pendingFrames
	maxFrameBytes    = 32 << 20 // MAX_RELAY_WEBSOCKET_MESSAGE_BYTES
	maxBufferedBytes = 64 << 20 // MAX_PHYSICAL_SOCKET_BUFFERED_BYTES
)

// net/http no longer owns an upgraded connection. Enroll before upgrading
// so a concurrent shutdown cannot miss a live WebSocket.
type relayServer struct {
	origins  origins
	mu       sync.Mutex
	sessions map[route]*session
	stopping bool
	active   sync.WaitGroup
}

type frame struct {
	kind int
	data []byte
}

type peer struct {
	handshake bool
	endpoint
	conn       *websocket.Conn
	out        chan frame
	done       chan struct{}
	closeFrame []byte
	drain      bool
	queued     atomic.Int64
}

func (p *peer) isControl() bool { return p.server && p.version == "2" && p.connectionID == "" }

func (s *relayServer) upgrade(w http.ResponseWriter, r *http.Request, e endpoint) {
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "Expected WebSocket upgrade", http.StatusUpgradeRequired)
		return
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		http.Error(w, "Stopping", http.StatusServiceUnavailable)
		return
	}
	s.active.Add(1)
	s.mu.Unlock()
	defer s.active.Done()

	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: s.origins.permits}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	p := &peer{endpoint: e, conn: c, out: make(chan frame, maxFrames), done: make(chan struct{})}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		c.Close()
		return
	}
	room := s.sessions[e.route]
	if room == nil {
		room = &session{links: make(map[string]*link)}
		s.sessions[e.route] = room
	}
	room.attach(p)
	if !p.server && p.version == "2" {
		s.watch(room, room.links[p.connectionID])
	}
	if p.isControl() {
		for _, l := range room.links {
			s.watch(room, l)
		}
	}
	s.mu.Unlock()

	stopped := make(chan struct{})
	go func() { p.writeLoop(); close(stopped) }()
	if p.isControl() {
		c.SetReadLimit(4096)
	} else {
		c.SetReadLimit(maxFrameBytes)
	}
	for {
		kind, data, err := c.ReadMessage()
		if err != nil {
			break
		}
		f := frame{kind, data}
		if !p.accepts(f) {
			s.mu.Lock()
			p.close(1008, "Expected encrypted channel")
			s.mu.Unlock()
			break
		}
		s.mu.Lock()
		room.receive(p, f)
		s.mu.Unlock()
	}
	s.mu.Lock()
	p.close(1000, "")
	room.detach(p)
	if room.empty() && s.sessions[e.route] == room {
		delete(s.sessions, e.route)
	}
	s.mu.Unlock()
	<-stopped
}

func (s *relayServer) stop() {
	s.mu.Lock()
	s.stopping = true
	for _, room := range s.sessions {
		room.stop()
	}
	s.mu.Unlock()
	s.active.Wait()
}

// The server lock protects enqueue and close, never network writes.
func (p *peer) close(code int, reason string) {
	if p == nil || p.closeFrame != nil {
		return
	}
	// A final encrypted refusal or RPC reply may precede the daemon close.
	// Finish that bounded queue before reporting disconnect to this client.
	p.drain = code == 1012
	p.closeFrame = websocket.FormatCloseMessage(code, reason)
	close(p.done)
}

func (p *peer) send(f frame) {
	if p == nil || p.closeFrame != nil {
		return
	}
	if p.queued.Add(int64(len(f.data))) > maxBufferedBytes {
		p.close(1011, "Send failed")
		return
	}
	select {
	case p.out <- f:
	default:
		p.close(1011, "Send failed")
	}
}

func (p *peer) notify(message any) {
	data, _ := json.Marshal(message)
	p.send(frame{websocket.TextMessage, data})
}

func (p *peer) writeLoop() {
	defer p.conn.Close()
	for {
		select {
		case <-p.done:
			deadline := time.Now().Add(time.Second)
			if p.drain {
				p.conn.SetWriteDeadline(deadline)
				for len(p.out) > 0 {
					f := <-p.out
					if p.conn.WriteMessage(f.kind, f.data) != nil {
						return
					}
				}
			}
			p.conn.WriteControl(websocket.CloseMessage, p.closeFrame, deadline)
			return
		case f := <-p.out:
			p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := p.conn.WriteMessage(f.kind, f.data); err != nil {
				return
			}
			p.queued.Add(-int64(len(f.data)))
		}
	}
}
