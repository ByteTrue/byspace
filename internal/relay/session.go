package relay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"github.com/gorilla/websocket"
)

// The relayServer mutex owns all route membership, so attach, sync and
// draining pending frames cannot overtake one another.
type session struct {
	control *peer
	links   map[string]*link
}

type link struct {
	nudge        *time.Timer
	server       *peer
	clients      map[*peer]bool
	pending      []frame
	pendingBytes int
}

func (r *session) sync() {
	ids := make([]string, 0, len(r.links))
	for id, l := range r.links {
		if len(l.clients) > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	r.control.notify(struct {
		Type string   `json:"type"`
		IDs  []string `json:"connectionIds"`
	}{"sync", ids})
}

func (r *session) event(kind, id string) {
	if r.control != nil {
		r.control.notify(struct {
			Type string `json:"type"`
			ID   string `json:"connectionId"`
		}{kind, id})
	}
}

func (r *session) attach(p *peer) {
	if p.isControl() {
		r.control.close(1008, "Replaced by new connection")
		r.control = p
		r.sync()
		return
	}

	if p.version == "2" && p.connectionID == "" {
		var id [8]byte
		rand.Read(id[:])
		p.connectionID = "conn_" + hex.EncodeToString(id[:])
	}
	id := p.connectionID
	l := r.links[id]
	// COMPAT(relay-v1): a single pair, with neither control socket nor buffering.
	if p.version == "1" {
		if l == nil {
			l = &link{clients: make(map[*peer]bool)}
			r.links[id] = l
		}
		if p.server {
			l.server.close(1008, "Replaced by new connection")
			l.server = p
		} else {
			for client := range l.clients {
				client.close(1008, "Replaced by new connection")
				delete(l.clients, client)
			}
			l.clients[p] = true
		}
		return
	}
	if p.server {
		if l == nil {
			p.close(1008, "Unknown connectionId")
			return
		}
		l.server.close(1008, "Replaced by new connection")
		l.server = p
		l.cancelNudge()
		for _, f := range l.pending {
			p.send(f)
		}
		l.pending = nil
		l.pendingBytes = 0
		return
	}
	if l == nil {
		l = &link{clients: make(map[*peer]bool)}
		r.links[id] = l
	}
	l.clients[p] = true
	r.event("connected", id)
}

func (r *session) receive(p *peer, f frame) {
	if p.closeFrame != nil {
		return
	}
	if p == r.control {
		// COMPAT(relay-json-ping): current daemons use WebSocket pings.
		var msg struct {
			Type string `json:"type"`
		}
		if f.kind == websocket.TextMessage && json.Unmarshal(f.data, &msg) == nil && msg.Type == "ping" {
			p.notify(map[string]any{"type": "pong", "ts": time.Now().UnixMilli()})
		}
		return
	}
	l := r.links[p.connectionID]
	if l == nil {
		return
	}
	switch {
	case p == l.server:
		for c := range l.clients {
			c.send(f)
		}
	case l.clients[p] && l.server != nil:
		l.server.send(f)
	case l.clients[p] && p.version == "2":
		if len(l.pending) >= maxFrames || l.pendingBytes+len(f.data) > maxBufferedBytes {
			p.close(1011, "Send failed")
			return
		}
		l.pending = append(l.pending, f)
		l.pendingBytes += len(f.data)
	}
}

func (r *session) detach(p *peer) {
	if p == r.control {
		r.control = nil
		return
	}
	id := p.connectionID
	l := r.links[id]
	if l == nil {
		return
	}
	switch {
	case p == l.server:
		l.server = nil
		if p.version == "1" {
			break
		}
		// A new daemon channel must start with a new endpoint handshake.
		for client := range l.clients {
			client.close(1012, "Server disconnected")
		}
	case l.clients[p]:
		delete(l.clients, p)
	default:
		return // A replaced socket does not own its replacement.
	}
	if len(l.clients) == 0 && (p.version == "2" || l.server == nil) {
		l.cancelNudge()
		l.server.close(1001, "Client disconnected")
		delete(r.links, id)
		r.event("disconnected", id)
	}
}

func (r *session) empty() bool { return r.control == nil && len(r.links) == 0 }

func (r *session) stop() {
	r.control.close(1001, "Relay stopping")
	for _, l := range r.links {
		l.cancelNudge()
		l.server.close(1001, "Relay stopping")
		for c := range l.clients {
			c.close(1001, "Relay stopping")
		}
	}
}

// A half-open control socket can accept writes without the daemon receiving
// the event. Request a sync after 10s, then reset only that same control
// after 5s if the daemon still hasn't attached its data socket.
func (s *relayServer) watch(room *session, l *link) {
	control := room.control
	if l.server != nil || control == nil {
		return
	}
	l.cancelNudge()
	var timer *time.Timer
	synced := false
	timer = time.AfterFunc(10*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stopping || l.nudge != timer || room.control != control {
			return
		}
		if !synced {
			room.sync()
			synced = true
			timer.Reset(5 * time.Second)
			return
		}
		control.close(1011, "Control unresponsive")
	})
	l.nudge = timer
}

func (l *link) cancelNudge() {
	if l.nudge != nil {
		l.nudge.Stop()
		l.nudge = nil
	}
}
