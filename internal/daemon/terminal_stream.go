package daemon

import (
	"bytes"
	"encoding/json"
	"net"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
)

type terminalStream struct {
	id     string
	slot   byte
	h      *terminal.Handle
	c      net.Conn
	ready  chan struct{}
	closed atomic.Bool
}

func (a *access) terminalView(p *peer, r terminalRequest, out result) {
	out["terminals"] = a.terminalList(r)
	if r.Cwd != "" {
		out["cwd"] = r.Cwd
	}
	if r.WorkspaceID != "" {
		out["workspaceId"] = r.WorkspaceID
	}
	p.emit("terminals_changed", out)
}

func (a *access) terminalsChanged() {
	for p := range a.peers {
		if a.caller(p).can("workspace.read") {
			for id, r := range p.terminalViews {
				a.terminalView(p, r, result{"subscriptionId": id})
			}
		}
	}
}

func (p *peer) releaseTerminal(id string) {
	for slot, st := range p.streams {
		if id == "" || id == st.id {
			st.closed.Store(true)
			st.c.Close()
			delete(p.streams, slot)
			delete(p.subscriptions, st.id)
		}
	}
	for k := range p.terminalViews {
		if id == "" || id == k {
			delete(p.terminalViews, k)
			delete(p.subscriptions, k)
		}
	}
}

func (a *access) terminalBinary(p *peer, b []byte) {
	st := p.streams[b[1]]
	if st == nil {
		return
	}
	i := terminal.Input{Type: "input"}
	if b[0] == 3 {
		i.Type = "resize"
		if json.Unmarshal(b[2:], &i.Size) != nil {
			return
		}
	} else {
		i.Data = string(b[2:])
	}
	a.sendTerminal(p, st, i)
}

func (a *access) sendTerminal(p *peer, st *terminalStream, i terminal.Input) {
	select {
	case <-st.ready:
	default:
		return
	}
	h := st.h
	if !a.peers[p] || a.terminals[h.Info.ID] != h || !a.caller(p).can("workspace.write") || !a.caller(p).can("workspace.read") {
		return
	}
	// Archive invalidates the handle and all its streams under the same
	// grant lock. No directory lookup or disk access on each keystroke.
	st.c.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	if json.NewEncoder(st.c).Encode(i) != nil {
		st.c.Close()
	}
}

func (a *access) attachTerminal(p *peer, r terminalRequest) {
	out := result{"requestId": r.RequestID, "terminalId": r.TerminalID, "error": "Terminal not found"}
	h := a.terminals[r.TerminalID]
	if h == nil || len(p.streams) >= 256 {
		p.emit("subscribe_terminal_response", out)
		return
	}
	if _, _, err := a.terminalDirectory(h.Info.WorkspaceID, h.Info.Cwd); err != nil {
		p.emit("subscribe_terminal_response", out)
		return
	}
	c, snap, err := h.Attach()
	if err != nil {
		out["error"] = err.Error()
		p.emit("subscribe_terminal_response", out)
		return
	}
	if p.streams == nil {
		p.streams = map[byte]*terminalStream{}
	}
	var slot byte
	for p.streams[slot] != nil {
		slot++
	}
	p.subscribe(out, "terminal")
	st := &terminalStream{h: h, c: c, slot: slot, id: out["subscriptionId"].(string), ready: make(chan struct{})}
	p.streams[slot] = st
	out["slot"], out["error"] = slot, nil
	// A live-only attachment has committed at registration. The response is
	// queued before the reader can publish data or dispatch more client input.
	p.emit("subscribe_terminal_response", out)
	if r.Restore.Mode == "live" {
		close(st.ready)
	}
	go a.forwardTerminal(p, st, snap, r)
}

func (a *access) forwardTerminal(p *peer, st *terminalStream, s terminal.Snapshot, r terminalRequest) {
	defer st.c.Close()
	emit := func(op byte, data []byte, last bool) {
		msg := outbound{binary: append([]byte{op, st.slot}, data...), stream: st}
		if last {
			msg.flushed = st.ready
		}
		if st.closed.Load() {
			return
		}
		select {
		case p.queue <- msg:
			return
		default:
		}
		// This producer has its own goroutine. Wait here, never under access.mu
		// and never in the PTY pump shared with other devices.
		select {
		case p.queue <- msg:
		case <-time.After(3 * time.Second):
			p.ws.Close()
			st.c.Close()
		}
	}
	if r.Restore.Mode != "live" {
		history := s.Bytes
		lines := bytes.Count(history, []byte{'\n'})
		if r.Restore.Mode == "visible-snapshot" || r.Restore.ScrollbackLines != nil {
			keep := 200
			if n := r.Restore.ScrollbackLines; n != nil {
				keep = max(0, *n)
			}
			for lines >= s.Rows && lines-s.Rows >= keep {
				history = history[bytes.IndexByte(history, '\n')+1:]
				lines--
			}
		}
		if p.ws.replay {
			meta, _ := json.Marshal(result{"rows": s.Rows, "cols": s.Cols, "retainedHistoryLines": max(0, lines+1-s.Rows)})
			emit(6, meta, false)
			for len(history) > 0 {
				n := min(len(history), 128<<10)
				emit(7, history[:n], false)
				history = history[n:]
			}
			emit(8, nil, true)
		} else {
			emit(5, history, true)
		}
	}
	buf := make([]byte, 64<<10)
	for {
		n, err := st.c.Read(buf)
		if n > 0 && !st.closed.Load() {
			emit(1, buf[:n], false)
		}
		if err != nil {
			break
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.streams[st.slot] == st {
		delete(p.streams, st.slot)
		delete(p.subscriptions, st.id)
		if a.peers[p] && a.caller(p).can("workspace.read") {
			p.emit("terminal_stream_exit", result{"subscriptionId": st.id, "terminalId": st.h.Info.ID})
		}
	}
}
