package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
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

func recordText(id string, got *[]string) *deliveryPeer {
	return &deliveryPeer{id: id, write: func(_ context.Context, _ MessageType, data []byte) error {
		*got = append(*got, string(data))
		return nil
	}}
}

func (p *deliveryPeer) checkClose(t *testing.T, want StatusCode) {
	t.Helper()
	if p.closed != want {
		t.Errorf("peer %s close %d, want %d", p.id, p.closed, want)
	}
}

func registerPeer(room *sessionRoom, ctx context.Context, p Peer, conn Connection) bool {
	return room.add(ctx, p, conn, room.lifetime(p.ConnectionID()))
}

func connectPeer(t *testing.T, room *sessionRoom, p Peer, c Connection) {
	t.Helper()
	if !registerPeer(room, t.Context(), p, c) {
		t.Errorf("registration refused for %s", c.ConnectionID())
		return
	}
	room.connected(t.Context(), p, c)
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
	q := recordText("x", &second)
	room["server:x"] = []Peer{q}
	r.Connected(ctx, room, b, q, server)
	p.checkClose(t, 1011)
	if !slices.Equal(first, []string{"A", "B"}) {
		t.Fatalf("initial attempts %v", first)
	}
	if !slices.Equal(second, []string{"B", "C", "D"}) {
		t.Fatalf("first attempted %v, close %d, replacement attempted %v", first, p.closed, second)
	}
}

func TestLastClientRemovalRetiresQueueBeforeCallbacks(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), old, client)
	r.Message(t.Context(), room, room.frames, old, client, MessageText, []byte("A"))
	room.remove(old)
	registerPeer(room, t.Context(), fresh, client)
	r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
	var got []string
	data := recordText("x", &got)
	connectPeer(t, room, data, server)
	if !slices.Equal(got, []string{"C"}) {
		t.Fatalf("new client delivered %v", got)
	}
}

func TestForcedRestartRejectsPausedReaderAfterReuse(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}}
	data, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	connectPeer(t, room, old, client)
	connectPeer(t, room, data, server)
	var got []string
	old.duringClose = func() {
		// The old reader has returned from Read but has not entered the FIFO.
		connectPeer(t, room, fresh, client)
		r.Message(t.Context(), room, room.frames, old, client, MessageText, []byte("A"))
		r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
		connectPeer(t, room, recordText("x", &got), server)
	}
	room.remove(data)
	old.checkClose(t, 1012)
	room.remove(old)
	r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("D"))
	if !slices.Equal(got, []string{"C", "D"}) {
		t.Fatalf("received %v", got)
	}
}

func TestForcedRestartProtectsQueuedAndLiveSiblingTraffic(t *testing.T) {
	router, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, data := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	connectPeer(t, room, old, client)
	connectPeer(t, room, data, server)
	room.remove(data)
	old.checkClose(t, 1012)

	first, second := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	connectPeer(t, room, first, client)
	connectPeer(t, room, second, client)
	send := func(p Peer, value string) {
		router.Message(t.Context(), room, room.frames, p, client, MessageText, []byte(value))
	}
	send(first, "C")
	send(old, "old queued")
	send(second, "D")
	var got []string
	connectPeer(t, room, recordText("x", &got), server)
	send(old, "old direct")
	send(first, "E")
	room.remove(old)
	send(second, "F")
	if !slices.Equal(got, []string{"C", "D", "E", "F"}) {
		t.Fatalf("eligible siblings delivered %v", got)
	}
}

type firstClosePeer struct {
	*deliveryPeer
	attempts []StatusCode
}

func (p *firstClosePeer) Close(code StatusCode, _ string) {
	p.attempts = append(p.attempts, code)
	if p.closed == 0 {
		p.closed = code
	}
}

func TestForcedOverflowAfterDataFailure(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	transport := &deliveryPeer{id: "x"}
	sender := &clientPeer{Peer: transport, room: room}
	write := func(context.Context, MessageType, []byte) error { return errors.New("transport failed") }
	failed := &firstClosePeer{deliveryPeer: &deliveryPeer{id: "x", write: write}}
	connectPeer(t, room, sender, client)
	connectPeer(t, room, failed, server)
	Router{}.Message(t.Context(), room, room.frames, sender, client, MessageBinary, make([]byte, 4<<20+1))
	transport.checkClose(t, 1013)
	if !slices.Equal(failed.attempts, []StatusCode{1011}) {
		t.Fatalf("failed destination close attempts %v", failed.attempts)
	}
}

func TestForcedOverflowRetiresOnlyClosingClient(t *testing.T) {
	for _, sibling := range []bool{false, true} {
		r, room := Router{}, newSessionRoom()
		client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
		old := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}}
		sender := &clientPeer{Peer: old, room: room}
		current := &deliveryPeer{id: "x"}
		connectPeer(t, room, sender, client)
		if sibling {
			connectPeer(t, room, current, client)
		}
		var got []string
		old.duringClose = func() {
			if !sibling {
				connectPeer(t, room, current, client)
			}
			connectPeer(t, room, recordText("x", &got), server)
		}
		for i := 0; i <= MaxBufferedFrames; i++ {
			r.Message(t.Context(), room, room.frames, sender, client, MessageText, []byte("A"))
		}
		old.checkClose(t, 1013)
		want := 0
		if sibling {
			want = MaxBufferedFrames
		}
		if len(got) != want {
			t.Fatalf("sibling %v, drained %d frames, expected %d", sibling, len(got), want)
		}
		room.remove(sender)
		r.Message(t.Context(), room, room.frames, current, client, MessageText, []byte("C"))
		if len(got) != want+1 || got[want] != "C" {
			t.Fatalf("sibling %v, delivery after late close %v", sibling, got)
		}
	}
}

func TestRouterDelayedRegistrationCannotDrainNewerBacklog(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	var attempts []string
	peer := func(name string) *deliveryPeer {
		return &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, data []byte) error {
			attempts = append(attempts, name+string(data))
			return errors.New("send failed")
		}}
	}
	old, current := peer("old"), peer("new")
	registerPeer(room, t.Context(), old, server)
	registerPeer(room, t.Context(), current, server)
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
	c.checkClose(t, 0)
	other.checkClose(t, 1013)
	failed.checkClose(t, 1011)
	if !slices.Equal(got, []int{4 << 20}) {
		t.Fatalf("replacement %v, close codes %d/%d/%d", got, c.closed, other.closed, failed.closed)
	}
}

func blockFirstWrite(t *testing.T, ctx context.Context, room *sessionRoom, server Connection, result error) (*deliveryPeer, func()) {
	t.Helper()
	start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p := &deliveryPeer{id: server.ConnectionID(), write: func(writeCtx context.Context, _ MessageType, d []byte) error {
		if string(d) != "A" {
			t.Errorf("unexpected attempt %q", d)
		}
		close(start)
		<-release
		if writeCtx.Err() != ctx.Err() {
			t.Errorf("old write context error %v, want %v", writeCtx.Err(), ctx.Err())
		}
		return result
	}}
	if !registerPeer(room, ctx, p, server) {
		t.Fatal("blocked writer refused")
	}
	go func() { defer close(done); Router{}.Connected(ctx, room, room.frames, p, server) }()
	finish := sync.OnceFunc(func() { close(release); <-done })
	t.Cleanup(finish)
	<-start
	return p, finish
}

func TestRouterTransfersBlockedWriteToLatestAttachment(t *testing.T) {
	t.Run("success", func(t *testing.T) { checkWriteTransfer(t, nil, []string{"B", "C", "D"}) })
	t.Run("unknown", func(t *testing.T) {
		checkWriteTransfer(t, errors.New("recorded before error"), []string{"A", "B", "C", "D"})
	})
}

func checkWriteTransfer(t *testing.T, result error, want []string) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	send := func(v string) { r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte(v)) }
	send("A")
	send("B")
	send("C")
	var second []string
	oldCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, finish := blockFirstWrite(t, oldCtx, room, server, result)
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
		connectPeer(t, room, p, server)
	}
	progress := false
	other := &deliveryPeer{id: "y", write: func(context.Context, MessageType, []byte) error { progress = true; return nil }}
	anotherServer := deliveryConn(t, "server", "y")
	anotherClient := deliveryConn(t, "client", "y")
	sender := &deliveryPeer{id: "y"}
	connectPeer(t, room, sender, anotherClient)
	connectPeer(t, room, other, anotherServer)
	r.Message(t.Context(), room, room.frames, sender, anotherClient, MessageText, []byte("independent"))
	finish()
	if !progress {
		t.Error("unrelated delivery blocked")
	}
	if !slices.Equal(second, want) {
		t.Fatalf("unrelated progress %v, replacement %v", progress, second)
	}
}

func TestRouterLateFailureCannotReviveRetiredClient(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("B"))
	old, finish := blockFirstWrite(t, t.Context(), room, server, errors.New("A may already have been written"))
	room.remove(c)
	registerPeer(room, t.Context(), fresh, client)
	r.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
	finish()
	room.remove(old)
	var got []string
	p := recordText("x", &got)
	connectPeer(t, room, p, server)
	fresh.checkClose(t, 0)
	old.checkClose(t, 1001)
	if !slices.Equal(got, []string{"C"}) {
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
	c.checkClose(t, 0)
	good.checkClose(t, 0)
	if !slices.Equal(sizes, []int{4<<20 + 1, 5}) {
		t.Fatalf("delivered lengths %v, client close %d, sibling close %d", sizes, c.closed, good.closed)
	}
}

func TestRemovedAttachmentCannotTakeOverFailedWrite(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	removed := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error {
		t.Error("handed a frame to a removed socket")
		return nil
	}}
	p := &deliveryPeer{id: "x", write: func(context.Context, MessageType, []byte) error {
		connectPeer(t, room, removed, server)
		room.remove(removed)
		return errors.New("write failed")
	}}
	connectPeer(t, room, p, server)
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	if c.closed != 1012 {
		t.Fatalf("client close %d", c.closed)
	}
}

func TestEarlierRemovalKeepsActiveReplacement(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	var replies []string
	c, old := recordText("x", &replies), &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	connectPeer(t, room, old, server)
	var got []string
	current := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, d []byte) error {
		got = append(got, string(d))
		if string(d) == "A" {
			r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("B"))
			room.remove(old)
		}
		return nil
	}}
	registerPeer(room, t.Context(), current, server)
	r.Message(t.Context(), room, room.frames, old, server, MessageText, []byte("stale"))
	r.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	r.Connected(t.Context(), room, room.frames, current, server)
	r.Message(t.Context(), room, room.frames, current, server, MessageText, []byte("reply"))
	old.checkClose(t, 1008)
	c.checkClose(t, 0)
	if !slices.Equal(replies, []string{"reply"}) {
		t.Fatalf("client received %v", replies)
	}
	if !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("close %d, replacement got %v", c.closed, got)
	}
	room.remove(current)
	c.checkClose(t, 1012)
}

func TestDataUpgradeRequiresPublishedReplacementToAvoidRestart(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	connectPeer(t, room, c, client)
	old := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}}
	connectPeer(t, room, old, server)
	old.duringClose = func() { room.remove(old) }
	replacement := &deliveryPeer{id: "x"}
	if registerPeer(room, t.Context(), replacement, server) {
		t.Error("published a data socket after its clients were forced to restart")
	}
	replacement.checkClose(t, 1001)
	c.checkClose(t, 1012)
}

func TestDataUpgradeCancellationCannotRetireCurrentPeer(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	connectPeer(t, room, c, client)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}, duringClose: cancel}
	connectPeer(t, room, old, server)
	replacement := &deliveryPeer{id: "x"}
	if registerPeer(room, ctx, replacement, server) {
		t.Error("published cancelled data socket")
	}
	replacement.checkClose(t, 1001)
	room.remove(old)
	c.checkClose(t, 1012)
}

func TestRetiredServerCannotSendToReusedID(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, data := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), old, client)
	connectPeer(t, room, data, server)
	room.remove(old)
	var got []string
	fresh := recordText("x", &got)
	registerPeer(room, t.Context(), fresh, client)
	r.Message(t.Context(), room, room.frames, data, server, MessageText, []byte("stale"))
	current := &deliveryPeer{id: "x"}
	connectPeer(t, room, current, server)
	r.Message(t.Context(), room, room.frames, current, server, MessageText, []byte("current"))
	if !slices.Equal(got, []string{"current"}) {
		t.Fatalf("reused ID received %v", got)
	}
}

func TestControlSkipsRetiredClientAfterUnboundClose(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	var events []string
	control := &deliveryPeer{write: func(_ context.Context, _ MessageType, data []byte) error {
		var event struct{ Type string }
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event.Type)
		return nil
	}}
	old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	unbound := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}}
	connectPeer(t, room, unbound, server)
	unbound.duringClose = func() {
		// A control sync can observe the published client before its own
		// connected notification. The corresponding data socket then dies.
		connectPeer(t, room, control, deliveryConn(t, "server", ""))
		data := &deliveryPeer{id: "x"}
		connectPeer(t, room, data, server)
		room.remove(data)
		connectPeer(t, room, fresh, client)
	}
	connectPeer(t, room, old, client)
	old.checkClose(t, 1012)
	if !slices.Equal(events, []string{"sync", "disconnected", "connected"}) {
		t.Fatalf("control events %v", events)
	}
}

func TestControlFinishesAnnouncementBeforeForcedRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := newSessionRoom()
		client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
		started, release := make(chan struct{}), make(chan struct{})
		var events []string
		control := &deliveryPeer{write: func(_ context.Context, _ MessageType, data []byte) error {
			var event struct{ Type string }
			if err := json.Unmarshal(data, &event); err != nil {
				t.Error(err)
			}
			if event.Type == "connected" {
				close(started)
				<-release
			}
			events = append(events, event.Type)
			return nil
		}}
		registerPeer(room, t.Context(), control, deliveryConn(t, "server", ""))
		old, data := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
		go connectPeer(t, room, old, client)
		<-started
		connectPeer(t, room, data, server)
		go room.remove(data)
		synctest.Wait()
		close(release)
		synctest.Wait()
		old.checkClose(t, 1012)
		if !slices.Equal(events, []string{"connected", "disconnected"}) {
			t.Fatalf("control events %v", events)
		}
	})
}

func TestControlSyncPrecedesForcedDeparture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := newSessionRoom()
		client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
		old, data := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
		connectPeer(t, room, old, client)
		connectPeer(t, room, data, server)
		started, release := make(chan struct{}), make(chan struct{})
		var events []string
		transport := &deliveryPeer{write: func(_ context.Context, _ MessageType, data []byte) error {
			var event struct{ Type string }
			if err := json.Unmarshal(data, &event); err != nil {
				t.Error(err)
			}
			if event.Type == "sync" {
				close(started)
				<-release
			}
			events = append(events, event.Type)
			return nil
		}}
		control := deliveryConn(t, "server", "")
		peer := &controlPeer{Peer: transport, synced: make(chan struct{})}
		go connectPeer(t, room, peer, control)
		<-started
		go room.remove(data)
		synctest.Wait()
		go connectPeer(t, room, &deliveryPeer{id: "x"}, client)
		synctest.Wait()
		close(release)
		synctest.Wait()
		old.checkClose(t, 1012)
		if !slices.Equal(events, []string{"sync", "disconnected", "connected"}) {
			t.Fatalf("control events %v", events)
		}
	})
}

func TestControlDisconnectPrecedesReusedID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		room := newSessionRoom()
		client := deliveryConn(t, "client", "x")
		old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
		registerPeer(room, t.Context(), old, client)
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
		registerPeer(room, t.Context(), ctrl, deliveryConn(t, "server", ""))
		go room.remove(old)
		<-start
		stale := &deliveryPeer{id: "x"}
		server := deliveryConn(t, "server", "x")
		if registerPeer(room, t.Context(), stale, server) {
			t.Error("registered a data socket for a departing client")
		}
		stale.checkClose(t, 1001)
		ctx, cancel := context.WithCancel(t.Context())
		cancelled := make(chan bool, 1)
		go func() { cancelled <- registerPeer(room, ctx, &deliveryPeer{id: "x"}, client) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case admitted := <-cancelled:
			if admitted {
				t.Error("cancelled registration admitted")
			}
		default:
			t.Error("cancelled registration is still waiting for teardown")
		}
		go func() {
			connectPeer(t, room, fresh, client)
		}()
		synctest.Wait()
		y := deliveryConn(t, "client", "y")
		sibling := &deliveryPeer{id: "y"}
		connectPeer(t, room, sibling, y)
		close(release)
		synctest.Wait()
		if !slices.Equal(got, []string{"connected y", "disconnected x", "connected x"}) {
			t.Fatalf("events %v", got)
		}
	})
}

func TestOverflowAfterUnknownWriteBlocksSameIDUntilAttach(t *testing.T) {
	r, b, room := Router{}, NewFrameBuffer(), testRoom{}
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c, sibling := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	var got []int
	failed := &deliveryPeer{id: "x", write: func(_ context.Context, _ MessageType, d []byte) error {
		got = append(got, len(d))
		return errors.New("unknown write")
	}}
	room["server:x"] = []Peer{failed}
	r.Message(t.Context(), room, b, c, client, MessageBinary, make([]byte, 4<<20+1))
	r.Message(t.Context(), room, b, sibling, client, MessageText, []byte("D"))
	if !slices.Equal(got, []int{4<<20 + 1}) {
		t.Fatalf("failed peer attempts %v", got)
	}
	c.checkClose(t, 1013)
	sibling.checkClose(t, 1013)
	failed.checkClose(t, 1011)
	var after []string
	p := recordText("x", &after)
	room["server:x"] = []Peer{p}
	r.Connected(t.Context(), room, b, p, server)
	r.Message(t.Context(), room, b, &deliveryPeer{id: "x"}, client, MessageText, []byte("new"))
	if !slices.Equal(after, []string{"new"}) {
		t.Fatalf("new peer got %v", after)
	}
}

func TestRegisteredDataPeerCanTakeLargeDirectFrameBeforeCallback(t *testing.T) {
	r, room := Router{}, newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	registerPeer(room, t.Context(), c, client)
	var sizes []int
	data := &deliveryPeer{id: "x", write: func(ctx context.Context, _ MessageType, d []byte) error {
		if ctx.Err() != nil {
			t.Errorf("used cancelled client context")
		}
		sizes = append(sizes, len(d))
		return nil
	}}
	registerPeer(room, t.Context(), data, server)
	old, cancel := context.WithCancel(t.Context())
	cancel()
	r.Message(old, room, room.frames, c, client, MessageBinary, make([]byte, 4<<20+1))
	r.Connected(t.Context(), room, room.frames, data, server)
	c.checkClose(t, 0)
	if !slices.Equal(sizes, []int{4<<20 + 1}) {
		t.Fatalf("delivered frame lengths %v", sizes)
	}
}

type replacedPeer struct {
	*deliveryPeer
	duringClose func()
}

func (p *replacedPeer) Close(code StatusCode, reason string) {
	p.deliveryPeer.Close(code, reason)
	if f := p.duringClose; f != nil {
		p.duringClose = nil
		f()
	}
}

func TestDataUpgradeCannotPublishOverConcurrentReplacement(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	c := &deliveryPeer{id: "x"}
	connectPeer(t, room, c, client)
	old := &replacedPeer{deliveryPeer: &deliveryPeer{id: "x"}}
	connectPeer(t, room, old, server)
	var got []string
	current, delayed := recordText("x", &got), recordText("x", &got)
	old.duringClose = func() {
		connectPeer(t, room, current, server)
		room.remove(old)
	}
	if registerPeer(room, t.Context(), delayed, server) {
		Router{}.Connected(t.Context(), room, room.frames, delayed, server)
	}
	Router{}.Message(t.Context(), room, room.frames, c, client, MessageText, []byte("A"))
	if !slices.Equal(got, []string{"A"}) {
		t.Fatalf("delivery through competing replacements %v", got)
	}
	delayed.checkClose(t, 1008)
	current.checkClose(t, 0)
}

func TestRouterClosesUnboundDataOnlyOnFirstClient(t *testing.T) {
	client := deliveryConn(t, "client", "x")
	data := &deliveryPeer{id: "x"}
	room := testRoom{"server:x": {data}, "client:x": {&deliveryPeer{id: "x"}}}
	Router{}.BeforeRegister(room, client)
	data.checkClose(t, 0)
	delete(room, "client:x")
	Router{}.BeforeRegister(room, client)
	data.checkClose(t, 1001)
}

func TestDataUpgradeWithoutClientCannotCarryNextLifetime(t *testing.T) {
	room := newSessionRoom()
	client, server := deliveryConn(t, "client", "x"), deliveryConn(t, "server", "x")
	old, fresh := &deliveryPeer{id: "x"}, &deliveryPeer{id: "x"}
	connectPeer(t, room, old, client)
	room.remove(old)
	var got []string
	stale := recordText("x", &got)
	connectPeer(t, room, stale, server)
	connectPeer(t, room, fresh, client)
	Router{}.Message(t.Context(), room, room.frames, fresh, client, MessageText, []byte("C"))
	room.remove(stale)
	if len(got) != 0 {
		t.Fatalf("unbound data socket received %v", got)
	}
	stale.checkClose(t, 1001)
	fresh.checkClose(t, 0)
	connectPeer(t, room, recordText("x", &got), server)
	if !slices.Equal(got, []string{"C"}) {
		t.Fatalf("replacement received %v", got)
	}
}

func TestDataUpgradeCannotCrossClientLifetimes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	srv := NewServer(Options{ObserveSocket: func(conn Connection, _ *websocket.Conn) {
		if conn.meta.ServerData() {
			select {
			case <-started:
			default:
				close(started)
				<-release
			}
		}
	}})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	dial := func(query string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws?v=2&serverId=s&"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		return ws
	}
	control := dial("role=server")
	expectControl := func(want string) {
		t.Helper()
		_, data, err := control.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var evt struct{ Type string }
		if err := json.Unmarshal(data, &evt); err != nil {
			t.Fatal(err)
		}
		if evt.Type != want {
			t.Fatalf("event %s, want %s", evt.Type, want)
		}
	}
	expectControl("sync")
	first := dial("role=client&connectionId=x")
	expectControl("connected")
	stale := dial("role=server&connectionId=x")
	<-started
	if err := stale.Write(ctx, websocket.MessageText, []byte("old")); err != nil {
		t.Fatal(err)
	}
	_ = first.CloseNow()
	expectControl("disconnected")
	fresh := dial("role=client&connectionId=x")
	expectControl("connected")
	if err := fresh.Write(ctx, websocket.MessageText, []byte("C")); err != nil {
		t.Fatal(err)
	}
	resume()
	_, data, err := stale.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("stale socket received %q, err %v", data, err)
	}
	current := dial("role=server&connectionId=x")
	_, data, err = current.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "C" {
		t.Fatalf("new server got %q", data)
	}
	if err := current.Write(ctx, websocket.MessageText, []byte("reply")); err != nil {
		t.Fatal(err)
	}
	_, data, err = fresh.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "reply" {
		t.Fatalf("new client got %q", data)
	}
}
