package terminal

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

type Activity struct {
	State     string `json:"state"`
	Attention string `json:"attentionReason,omitempty"`
	Changed   int64  `json:"changedAt"`
}

// The PTY worker sees each OSC 7501 report once, even without attached
// renderers. Only aggregate state crosses the private watch connection.
type activityTracker struct {
	partial   []byte
	main      string
	children  map[string]string
	current   *Activity
	listeners map[chan *Activity]bool
}

func (t *activityTracker) feed(b []byte) {
	if len(t.partial) != 0 {
		b = append(t.partial, b...)
		t.partial = nil
	}
	for len(b) > 0 {
		start := bytes.IndexByte(b, 27)
		if start < 0 {
			return
		}
		b = b[start:]
		if len(b) < 2 {
			t.partial = bytes.Clone(b)
			return
		}
		if b[1] == 'c' {
			t.update("clear", "")
		}
		if b[1] != ']' {
			b = b[1:]
			continue
		}
		end := bytes.IndexAny(b[2:], "\a\x1b")
		if end < 0 || end+3 == len(b) && b[end+2] == 27 {
			if len(b) <= 4096 {
				t.partial = bytes.Clone(b)
			}
			return
		}
		end += 2
		if b[end] == 27 && b[end+1] != '\\' {
			b = b[end:]
			continue
		}
		if end <= 4096 && bytes.HasPrefix(b, []byte("\x1b]7501;")) {
			var state, id string
			for field := range strings.SplitSeq(string(b[7:end]), ":") {
				k, v, _ := strings.Cut(field, "=")
				switch k {
				case "state":
					state = v
				case "id":
					id = v
				}
			}
			t.update(state, id)
		}
		if b[end] == 27 {
			end++
		}
		b = b[end+1:]
	}
}

func (t *activityTracker) update(state, id string) {
	prev := t.main
	switch state {
	case "idle", "done", "error", "working", "clear", "blocked":
	default:
		return
	}
	if id == "" {
		t.main = state
		if state == "clear" {
			t.main = ""
			t.children = nil
		}
	} else {
		if t.children == nil {
			t.children = map[string]string{}
		}
		if state == "working" || state == "blocked" {
			if len(t.children) < 256 || t.children[id] != "" {
				t.children[id] = state
			}
		} else {
			delete(t.children, id)
			if state == "clear" {
				for child := range t.children {
					if strings.HasPrefix(child, id+"/") {
						delete(t.children, child)
					}
				}
			}
		}
	}
	blocked := t.main == "blocked"
	for _, status := range t.children {
		if status == "blocked" {
			blocked = true
			break
		}
	}
	var next *Activity
	switch {
	case blocked:
		next = &Activity{State: "idle", Attention: "needs_input"}
	case t.main == "working" || t.main == "" && len(t.children) > 0:
		next = &Activity{State: "working"}
	case t.main == "done" || t.main == "error" || t.main == "idle" && (prev == "working" || t.current != nil && t.current.Attention == "finished"):
		next = &Activity{State: "idle", Attention: "finished"}
	case t.main == "idle":
		next = &Activity{State: "idle"}
	}
	if next == nil && t.current == nil || next != nil && t.current != nil && next.State == t.current.State && next.Attention == t.current.Attention {
		return
	}
	if next != nil {
		next.Changed = time.Now().UnixMilli()
		if t.current != nil {
			next.Changed = max(next.Changed, t.current.Changed+1)
		}
	}
	t.current = next
	for ch := range t.listeners {
		select {
		case ch <- next:
		default:
			// Slow observers get the latest state, never backpressure the PTY.
			select {
			case <-ch:
			default:
			}
			ch <- next
		}
	}
}

func (s *screen) watch(c net.Conn, info Info) {
	ch := make(chan *Activity, 16)
	s.mu.Lock()
	if s.activity.listeners == nil {
		s.activity.listeners = map[chan *Activity]bool{}
	}
	s.activity.listeners[ch] = true
	info.Activity = s.activity.current
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.activity.listeners, ch); s.mu.Unlock() }()
	enc := json.NewEncoder(c)
	if enc.Encode(map[string]any{"Version": 1, "WorkerPID": os.Getpid(), "Info": info, "Parsed": true}) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	closed := make(chan struct{})
	go func() { io.Copy(io.Discard, c); close(closed) }()
	for {
		select {
		case <-closed:
			return
		case activity := <-ch:
			c.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if enc.Encode(activity) != nil {
				return
			}
		}
	}
}
