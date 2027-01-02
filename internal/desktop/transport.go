package desktop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"runtime"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
	"github.com/gorilla/websocket"
)

type target struct {
	TransportType, TransportPath, ServerID, Host string
	SSHPort, DaemonPort                          *uint16
}

func (w *Window) Close() {
	w.endOutput(true)
	w.guests.Lock()
	w.guests.closed = true
	for id := range w.guests.tabs {
		w.closeGuest(id)
	}
	w.guests.Unlock()
	w.host.mu.Lock()
	delete(w.host.windows, w)
	w.host.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, cancel := range w.pendingSSH {
		cancel()
	}
	w.pendingSSH = nil
	for _, c := range w.sessions {
		c.Close()
	}
	w.sessions = nil
}

func (w *Window) transport(ctx context.Context, command string, args json.RawMessage) error {
	var req struct {
		SessionID, Text, BinaryBase64 string
		Target                        target
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return err
	}
	id := req.SessionID
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sessions == nil || id == "" {
		return errors.New("Invalid desktop session")
	}
	c := w.sessions[id]
	switch command {
	case "open_local_daemon_transport":
		if c != nil || w.pendingSSH[id] != nil {
			return errors.New("Duplicate desktop session")
		}
		kind := "socket"
		if runtime.GOOS == "windows" {
			kind = "pipe"
		}
		t := req.Target
		var conn *websocket.Conn
		var err error
		if t.TransportType == "ssh" {
			// A native confirmation and network handshake can take minutes.
			// Keep other transports usable and let close invalidate late replies.
			if w.pendingSSH == nil {
				w.pendingSSH = make(map[string]context.CancelFunc)
			}
			dial, cancel := context.WithCancel(ctx)
			defer cancel()
			w.pendingSSH[id] = cancel
			w.mu.Unlock()
			conn, err = w.dialSSH(dial, t)
			w.mu.Lock()
			delete(w.pendingSSH, id)
			if dial.Err() != nil {
				if conn != nil {
					conn.Close()
				}
				return dial.Err()
			}
		} else if t.TransportType == kind && t.TransportPath == local.DesktopPath(w.host.home) {
			// First discovery does not yet know the server ID. Obtain it from
			// the authenticated supervisor for this exact home, never the network.
			if t.ServerID == "" {
				status, err := daemon.Status(ctx, w.host.home)
				if err != nil {
					return err
				}
				t.ServerID, _ = status["serverId"].(string)
			}
			conn, err = daemon.DialDesktop(ctx, w.host.home, t.ServerID)
		} else {
			return errors.New("Untrusted desktop endpoint")
		}

		if err != nil {
			return err
		}
		w.sessions[id] = conn
		w.emit(fields{"kind": "open", "sessionId": id})
		if t.TransportType == "ssh" {
			t.ServerID = ""
		}
		go w.read(id, conn, t.ServerID)
		return nil
	case "close_local_daemon_transport":
		if cancel := w.pendingSSH[id]; cancel != nil {
			cancel()
		}
		if c != nil {
			delete(w.sessions, id)
			c.Close()
		}
		return nil
	}
	if c == nil {
		return errors.New("Unknown desktop session")
	}
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if req.BinaryBase64 != "" {
		b, err := base64.StdEncoding.DecodeString(req.BinaryBase64)
		if err != nil {
			return err
		}
		return c.WriteMessage(websocket.BinaryMessage, b)
	}
	return c.WriteMessage(websocket.TextMessage, []byte(req.Text))
}

func (w *Window) read(id string, c *websocket.Conn, server string) {
	var execute chan string
	var cancel context.CancelFunc
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	defer c.Close()
	c.SetReadLimit(16 << 20)
	for {
		kind, b, err := c.ReadMessage()
		if err != nil {
			w.mu.Lock()
			active := w.sessions[id] == c
			if active {
				delete(w.sessions, id)
			}
			w.mu.Unlock()
			if active {
				e := fields{"kind": "close", "sessionId": id}
				var ce *websocket.CloseError
				if errors.As(err, &ce) {
					e["code"] = ce.Code
					e["reason"] = ce.Text
				}
				w.emit(e)
			}
			return
		}
		e := fields{"kind": "message", "sessionId": id}
		if kind == websocket.TextMessage {
			if server != "" {
				if r, ok := readBrowserFrame(b); ok {
					if r.Execute {
						select {
						case execute <- r.ID:
						default:
						}
					} else if r.ServerID == server {
						if cancel != nil {
							cancel()
						}
						ctx, stop := context.WithTimeout(context.Background(), 40*time.Second)
						cancel = stop
						execute = make(chan string, 1)
						go func(ready <-chan string) {
							defer stop()
							w.browserTool(ctx, c, id, r, ready)
						}(execute)
					}
					continue
				}
			}
			e["text"] = string(b)
		} else {
			e["binaryBase64"] = base64.StdEncoding.EncodeToString(b)
		}
		w.emit(e)
	}
}
