package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

type testRoom map[string][]Peer

func (r testRoom) Peers(tag string) []Peer { return r[tag] }

type deliveryPeer struct {
	id     string
	write  func(context.Context, MessageType, []byte) error
	closed StatusCode
}

func (p *deliveryPeer) ConnectionID() string            { return p.id }
func (p *deliveryPeer) Close(code StatusCode, _ string) { p.closed = code }
func (p *deliveryPeer) Send(ctx context.Context, mt MessageType, data []byte) error {
	return p.write(ctx, mt, data)
}

func deliveryConn(t *testing.T, role, id string) Connection {
	t.Helper()
	c, problem := NewConnection(url.Values{"serverId": {"srv"}, "v": {"2"}, "role": {role}, "connectionId": {id}})
	if problem != "" {
		t.Fatal(problem)
	}
	return c
}

func TestRouterRetriesFailedHeadAndUnsentSuffix(t *testing.T) {
	ctx := t.Context()
	r, b := Router{}, NewFrameBuffer()
	c := &deliveryPeer{id: "x"}
	room := testRoom{"client:x": {c}}
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	send := func(v string) { r.Message(ctx, room, b, c, client, MessageText, []byte(v)) }
	var first, second []string
	p := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
		first = append(first, string(data))
		if string(data) == "B" {
			return errors.New("write outcome unknown")
		}
		return nil
	}}
	send("A")
	send("B")
	send("C")
	room["server:x"] = []Peer{p}
	r.Connected(ctx, room, b, p, server)
	send("D")
	q := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
		second = append(second, string(data))
		return nil
	}}
	room["server:x"] = []Peer{q}
	r.Connected(ctx, room, b, q, server)
	if !slices.Equal(first, []string{"A", "B"}) || p.closed != 1011 || !slices.Equal(second, []string{"B", "C", "D"}) {
		t.Fatalf("first attempted %v, close %d, replacement attempted %v", first, p.closed, second)
	}
}

func TestLastClientRemovalRetiresQueueBeforeCallbacks(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	room.add(old, client.Tags())
	r.Message(t.Context(), room, room.frames, old, client, MessageText, []byte("A"))
	room.remove(old)
	room.add(fresh, client.Tags())
	r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
	var got []string
	data := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
		got = append(got, string(data))
		return nil
	}}
	room.add(data, server.Tags())
	r.Connected(t.Context(), room, room.frames, data, server)
	if !slices.Equal(got, []string{"C"}) {
		t.Fatalf("new client delivered %v", got)
	}
}

func TestRouterDelayedRegistrationCannotDrainNewerBacklog(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	room.add(c, client.Tags())
	var attempts []string
	peer := func(name string) *deliveryPeer {
		return &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
			attempts = append(attempts, name+string(data))
			return errors.New("send failed")
		}}
	}
	old, current := peer("old"), peer("new")
	room.add(old, server.Tags())
	room.add(current, server.Tags())
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	r.Connected(t.Context(), room, room.frames, current, server)
	r.Connected(t.Context(), room, room.frames, old, server)
	if !slices.Equal(attempts, []string{"newA"}) {
		t.Fatalf("attempted %v", attempts)
	}
}

func TestLiveFailureKeepsHeadWhenFollowerWouldExceedBudget(t *testing.T) {
	r, b, room := Router{}, NewFrameBuffer(), testRoom{}
	c := &deliveryPeer{id: "x"}
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	other := &deliveryPeer{id: "x"}
	failed := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error {
		r.Message(t.Context(), room, b, other, client, MessageText, []byte("B"))
		return errors.New("A may have arrived")
	}}
	room["server:x"] = []Peer{failed}
	r.Message(t.Context(), room, b, c, client, MessageBinary, make([]byte, 4<<20))
	var got []int
	fresh := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
		got = append(got, len(data))
		return nil
	}}
	r.Connected(t.Context(), room, b, fresh, server)
	if !slices.Equal(got, []int{4 << 20}) || c.closed != 0 || other.closed != 1013 || failed.closed != 1011 {
		t.Fatalf("replacement %v, close codes %d/%d/%d", got, c.closed, other.closed, failed.closed)
	}
}

func blockFirstWrite(t *testing.T, ctx context.Context, room *sessionRoom, server Connection, result error) (*deliveryPeer, func()) {
	t.Helper()
	start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p := &deliveryPeer{id: server.ConnectionID(), write: func(_ context.Context, _ MessageType, d []byte) error {
		if string(d) != "A" {
			t.Errorf("unexpected attempt %q", d)
		}
		close(start)
		<-release
		return result
	}}
	room.add(p, server.Tags())
	go func() { defer close(done); Router{}.Connected(ctx, room, room.frames, p, server) }()
	finish := sync.OnceFunc(func() { close(release); <-done })
	t.Cleanup(finish)
	<-start
	return p, finish
}

func TestRouterTransfersBlockedWriteToLatestAttachment(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result error
		want   []string
	}{
		{"success", nil, []string{"B", "C", "D"}},
		{"unknown", errors.New("recorded before error"), []string{"A", "B", "C", "D"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, room := Router{}, newSessionRoom()
			client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
			c := &deliveryPeer{id: "x"}
			room.add(c, client.Tags())
			send := func(v string) { r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte(v)) }
			send("A")
			send("B")
			send("C")
			var second []string
			oldCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, finish := blockFirstWrite(t, oldCtx, room, server, tc.result)
			send("D")
			cancel()
			for _, name := range []string{"superseded", ""} {
				p := &deliveryPeer{id: "x", write: func(ctx context.Context, _ MessageType, d []byte) error {
					if err := ctx.Err(); err != nil {
						t.Errorf("replacement context: %v", err)
					}
					second = append(second, name+string(d))
					return nil
				}}
				room.add(p, server.Tags())
				r.Connected(t.Context(), room, room.frames, p, server)
			}
			progress := false
			other := &deliveryPeer{id: "y", write: func(context.Context, MessageType, []byte) error { progress = true; return nil }}
			anotherServer := deliveryConn(t, "server", "y")
			room.add(other, anotherServer.Tags())
			r.Connected(t.Context(), room, room.frames, other, anotherServer)
			r.Message(t.Context(), room, room.frames, &deliveryPeer{id: "y"}, deliveryConn(t, "client", "y"), MessageText, []byte("independent"))
			finish()
			if !progress || !slices.Equal(second, tc.want) {
				t.Fatalf("unrelated progress %v, replacement %v", progress, second)
			}
		})
	}
}

func TestRouterLateFailureCannotReviveRetiredClient(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	room.add(c, client.Tags())
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("B"))
	old, finish := blockFirstWrite(t, t.Context(), room, server, errors.New("A may already have been written"))
	room.remove(c)
	room.add(fresh, client.Tags())
	r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
	finish()
	room.remove(old)
	var got []string
	p := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, d []byte) error {
		got = append(got, string(d))
		return nil
	}}
	room.add(p, server.Tags())
	r.Connected(t.Context(), room, room.frames, p, server)
	if fresh.closed != 0 || old.closed != 1001 || !slices.Equal(got, []string{"C"}) {
		t.Fatalf("received %v, new client close %d, retired server close %d", got, fresh.closed, old.closed)
	}
	room.remove(p)
	if fresh.closed != 1012 {
		t.Fatalf("data disconnect closed client with %d", fresh.closed)
	}
}

func TestRouterSuccessfulSiblingSettlesLargeDirectFrame(t *testing.T) {
	r, b := Router{}, NewFrameBuffer()
	c := &deliveryPeer{id: "x"}
	bad := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error { return errors.New("send failed") }}
	payload := make([]byte, 4<<20+1)
	var sizes []int
	good := &deliveryPeer{id: "x", write: func(_ context.Context, mt MessageType, d []byte) error {
		if mt != MessageBinary {
			t.Errorf("frame type %d", mt)
		}
		sizes = append(sizes, len(d))
		return nil
	}}
	room := testRoom{"server:x": {bad, good}}
	for _, d := range [][]byte{payload, []byte("small")} {
		r.Message(t.Context(), room, b, c, deliveryConn(t, "client", "x"), MessageBinary, d)
	}
	r.Connected(t.Context(), room, b, good, deliveryConn(t, "server", "x"))
	if c.closed != 0 || good.closed != 0 || !slices.Equal(sizes, []int{4<<20 + 1, 5}) {
		t.Fatalf("delivered lengths %v, client close %d, sibling close %d", sizes, c.closed, good.closed)
	}
}

func TestRemovedAttachmentCannotTakeOverFailedWrite(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	room.add(c, client.Tags())
	removed := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error {
		t.Error("handed a frame to a removed socket")
		return nil
	}}
	p := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error {
		room.add(removed, server.Tags())
		r.Connected(t.Context(), room, room.frames, removed, server)
		room.remove(removed)
		return errors.New("write failed")
	}}
	room.add(p, server.Tags())
	r.Connected(t.Context(), room, room.frames, p, server)
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	if c.closed != 1012 {
		t.Fatalf("client close %d", c.closed)
	}
}

func TestEarlierRemovalKeepsActiveReplacement(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c, old := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	room.add(c, client.Tags())
	room.add(old, server.Tags())
	r.Connected(t.Context(), room, room.frames, old, server)
	var got []string
	current := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, d []byte) error {
		got = append(got, string(d))
		if string(d) == "A" {
			room.remove(old)
		}
		return nil
	}}
	room.add(current, server.Tags())
	for _, v := range []string{"A", "B"} {
		r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte(v))
	}
	r.Connected(t.Context(), room, room.frames, current, server)
	if c.closed != 1012 || !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("close %d, replacement got %v", c.closed, got)
	}
}

func TestRetiredServerCannotSendToReusedID(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, data := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	room.add(old, client.Tags())
	room.add(data, server.Tags())
	r.Connected(t.Context(), room, room.frames, data, server)
	room.remove(old)
	var got []string
	fresh := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, d []byte) error {
		got = append(got, string(d))
		return nil
	}}
	room.add(fresh, client.Tags())
	r.Message(t.Context(), room, room.frames, data, server, MessageText, []byte("stale"))
	current := &deliveryPeer{id: "x"}
	room.add(current, server.Tags())
	r.Connected(t.Context(), room, room.frames, current, server)
	r.Message(t.Context(), room, room.frames, current, server, MessageText, []byte("current"))
	if !slices.Equal(got, []string{"current"}) {
		t.Fatalf("reused ID received %v", got)
	}
}

func TestControlDisconnectPrecedesReusedID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, room := Router{}, newSessionRoom()
		client := deliveryConn(t, "client", "x")
		old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
		room.add(old, client.Tags())
		start, release := make(chan struct{}), make(chan struct{})
		var got []string
		ctrl := &deliveryPeer{write: func(_ context.Context, _ MessageType, d []byte) error {
			var evt struct{ Type, ConnectionID string }
			if err := json.Unmarshal(d, &evt); err != nil {
				t.Error(err)
			}
			if evt.Type == "disconnected" {
				close(start)
				<-release
			}
			got = append(got, evt.Type+" "+evt.ConnectionID)
			return nil
		}}
		room.add(ctrl, deliveryConn(t, "server", "").Tags())
		go room.remove(old)
		<-start
		go func() {
			room.add(fresh, client.Tags())
			r.Connected(t.Context(), room, room.frames, fresh, client)
		}()
		synctest.Wait()
		y := deliveryConn(t, "client", "y")
		sibling := &deliveryPeer{id: "y"}
		room.add(sibling, y.Tags())
		r.Connected(t.Context(), room, room.frames, sibling, y)
		close(release)
		synctest.Wait()
		if !slices.Equal(got, []string{"connected y", "disconnected x", "connected x"}) {
			t.Fatalf("events %v", got)
		}
	})
}
