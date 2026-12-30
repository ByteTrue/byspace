package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// A generation owns exactly one configured daemon-side endpoint. Changing
// just the advertised address does not interrupt existing devices.
type relayLink struct {
	ctx      context.Context
	cancel   context.CancelFunc
	endpoint string
	tls      bool
	state    string
	last     any
}

func (l *relayLink) serves(s relaySettings) bool {
	if l == nil {
		return !s.enabled || s.endpoint == ""
	}
	return s.enabled && l.endpoint == s.endpoint && l.tls == s.tls
}

func (a *access) relayCount() int {
	n := 0
	for p := range a.peers {
		if p.ws.link != nil && p.ws.link == a.relay.link {
			n++
		}
	}
	return n
}

// Invalidate old admission and dispatch immediately. Only the transport
// stays open until the response to the initiating session has been sent.
func (a *access) applyRelay(caller *peer) {
	r := &a.relay
	s, err := relaySettingsFor(r.live)
	if err != nil || r.link.serves(s) {
		return
	}
	old := r.link
	r.link = nil
	if old != nil {
		for p := range a.peers {
			if p.ws.link == old {
				p.releaseTerminal("")
				a.releaseServices(p)
				delete(a.peers, p)
			}
		}
		if caller != nil {
			caller.flushed = make(chan struct{})
			go func(done <-chan struct{}) {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
				}
				old.cancel()
			}(caller.flushed)
		} else {
			old.cancel()
		}
		a.clientsChanged()
	}
	if !s.enabled || s.endpoint == "" {
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	r.link = &relayLink{ctx: ctx, cancel: cancel, endpoint: s.endpoint, tls: s.tls, state: "connecting"}
	go a.runRelay(r.link)
}

func (l *relayLink) dial(ctx context.Context, server, id string) (*websocket.Conn, error) {
	u := url.URL{Scheme: "ws", Host: l.endpoint, Path: "/ws"}
	if l.tls {
		u.Scheme = "wss"
	}
	q := url.Values{"v": {"2"}, "role": {"server"}, "serverId": {server}}
	if id != "" {
		q.Set("connectionId", id)
	}
	u.RawQuery = q.Encode()
	dial := websocket.Dialer{HandshakeTimeout: 12 * time.Second, Proxy: http.DefaultTransport.(*http.Transport).Proxy}
	ws, resp, err := dial.DialContext(ctx, u.String(), nil)
	if resp != nil {
		resp.Body.Close()
	}
	return ws, err
}

func (a *access) runRelay(l *relayLink) {
	delay := time.Second
	for l.ctx.Err() == nil {
		err := a.watchRelay(l)
		a.mu.Lock()
		if l.state == "connected" {
			l.state = "reconnecting"
			delay = time.Second
		} else {
			l.state = "error"
		}
		l.last = "Relay connection failed"
		if errors.Is(err, syscall.ECONNREFUSED) {
			l.last = "Relay connection refused (ECONNREFUSED)"
		}
		a.mu.Unlock()
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

var relayID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,256}$`)

func (a *access) watchRelay(l *relayLink) error {
	ws, err := l.dial(l.ctx, a.serverID, "")
	if err != nil {
		return err
	}
	defer ws.Close()
	stop := context.AfterFunc(l.ctx, func() { ws.Close() })
	defer stop()
	ws.SetReadLimit(128 << 10)
	ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	renew := func(string) error { return ws.SetReadDeadline(time.Now().Add(65 * time.Second)) }
	ws.SetPongHandler(renew)
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	go func() {
		tick := time.NewTicker(25 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)) != nil {
					ws.Close()
					return
				}
			}
		}
	}()
	active := map[string]context.CancelFunc{}
	ready := false
	for {
		var event struct {
			Type, ConnectionID string
			ConnectionIDs      []string
		}
		if err := ws.ReadJSON(&event); err != nil {
			return err
		}
		if !ready && event.Type != "sync" {
			return invalid
		}
		renew("")
		var ids []string
		switch event.Type {
		case "sync":
			if ready {
				return invalid
			}
			ready = true
			a.mu.Lock()
			l.state = "connected"
			l.last = nil
			a.mu.Unlock()
			ids = event.ConnectionIDs
		case "connected":
			ids = []string{event.ConnectionID}
		case "disconnected":
			if close := active[event.ConnectionID]; close != nil {
				close()
				delete(active, event.ConnectionID)
			}
		default:
			continue
		}
		for _, id := range ids {
			if !relayID.MatchString(id) || active[id] != nil || len(active) >= 256 {
				continue
			}
			child, close := context.WithCancel(ctx)
			active[id] = close
			go func() {
				defer close()
				data, err := l.dial(child, a.serverID, id)
				if err != nil {
					return
				}
				defer data.Close()
				stop := context.AfterFunc(child, func() { data.Close() })
				defer stop()
				socket := &sessionSocket{Conn: data, link: l}
				if socket.handshake(a.relay.key, a.publicKey) == nil {
					a.authenticate(socket, "", false)
				}
			}()
		}
	}
}
