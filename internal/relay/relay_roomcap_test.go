package relay

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// One room's live sockets are bounded: each is a read goroutine plus a write mutex, so an unbounded
// room is a resource-exhaustion vector. The socket past the cap is closed with TryAgainLater (1013)
// so the client backs off instead of hammering.
func TestRelayRoomRejectsSocketsPastCap(t *testing.T) {
	srv := NewServer(Options{})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	query := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?serverId=srv_full&role=client&v=2&connectionId=conn_%d"
	held := fillRoomToCap(t, srv, query)
	defer closeSockets(held)

	// The next socket must be rejected, not registered.
	assertSocketPastTheCapIsRejected(t, query)
}

// A dial returns as soon as the handshake response arrives, which is before the handler has
// registered the socket, and the cap counts registered sockets. So a fill socket still in flight
// holds no place: the socket past the cap must still be rejected once the room is really full, even
// when the last fill socket's handler is slow to get there.
func TestRelayRoomRejectsTheSocketPastTheCapWhileAFillSocketIsStillRegistering(t *testing.T) {
	slowest := "conn_" + strconv.Itoa(MaxRoomConns-1)
	srv := NewServer(Options{
		ObserveSocket: func(conn Connection, _ *websocket.Conn) {
			if conn.ConnectionID() == slowest {
				time.Sleep(2 * time.Second)
			}
		},
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	query := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?serverId=srv_slow&role=client&v=2&connectionId=conn_%d"
	held := fillRoomToCap(t, srv, query)
	defer closeSockets(held)

	assertSocketPastTheCapIsRejected(t, query)
}

// fillRoomToCap dials MaxRoomConns client sockets into one room, each a distinct connection, and
// waits until the room itself reports all of them registered.
func fillRoomToCap(t *testing.T, srv *Server, query string) []*websocket.Conn {
	t.Helper()
	// Filling the room is 512 real handshakes. On a slow CI runner that alone takes ~10s, so the
	// fill gets its own generous budget: sharing one deadline with the overflow read left that read
	// with nothing and it failed with "context deadline exceeded" instead of the close frame it must
	// observe.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	held := make([]*websocket.Conn, 0, MaxRoomConns)
	for i := 0; i < MaxRoomConns; i++ {
		c, _, err := websocket.Dial(ctx, strings.Replace(query, "%d", strconv.Itoa(i), 1), nil)
		if err != nil {
			t.Fatalf("dial %d failed before the room was full: %v", i, err)
		}
		held = append(held, c)
	}
	// The dials returning does not mean the room is full: the overflow socket used to register ahead
	// of a fill socket whose handler had not reached the room yet, so it was admitted and its read
	// timed out instead of seeing the close frame.
	waitForRegisteredClients(t, roomForQuery(t, srv, query), MaxRoomConns, 30*time.Second)
	return held
}

// assertSocketPastTheCapIsRejected dials one more socket into a room already at the cap and expects
// the relay to close it with TryAgainLater.
func assertSocketPastTheCapIsRejected(t *testing.T, query string) {
	t.Helper()
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer dialCancel()
	overflow, _, err := websocket.Dial(dialCtx, strings.Replace(query, "%d", "overflow", 1), nil)
	if err != nil {
		t.Fatalf("overflow dial failed at handshake: %v", err)
	}
	defer overflow.CloseNow()
	// The room is at the cap, so the handler closes this socket right after the handshake; the read
	// only has to outlast a stalled scheduler, not the whole fill.
	readCtx, readCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer readCancel()
	_, _, err = overflow.Read(readCtx)
	var ce websocket.CloseError
	if !errors.As(err, &ce) {
		t.Fatalf("overflow read err = %v, want a websocket.CloseError", err)
	}
	if ce.Code != websocket.StatusCode(StatusTryAgainLater) {
		t.Fatalf("overflow close code = %d, want %d (TryAgainLater)", ce.Code, StatusTryAgainLater)
	}
}

// roomForQuery resolves the room the sockets of one query register in.
func roomForQuery(t *testing.T, srv *Server, query string) Room {
	t.Helper()
	u, err := url.Parse(strings.Replace(query, "%d", "0", 1))
	if err != nil {
		t.Fatalf("parse socket query: %v", err)
	}
	conn, problem := NewConnection(u.Query())
	if problem != "" {
		t.Fatalf("socket query rejected: %s", problem)
	}
	return srv.acquireRoom(conn.RoomKey())
}

// waitForRegisteredClients waits until the room holds want registered client sockets.
func waitForRegisteredClients(t *testing.T, room Room, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		n := len(room.Peers("client"))
		if n >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("room has %d registered client sockets, want %d", n, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func closeSockets(conns []*websocket.Conn) {
	for _, c := range conns {
		_ = c.CloseNow()
	}
}
