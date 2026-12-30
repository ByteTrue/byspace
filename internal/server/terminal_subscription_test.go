package server

import (
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

type countingSink struct {
	mu    sync.Mutex
	count int
}

func (c *countingSink) SendText(_ context.Context, _ string) error { return nil }
func (c *countingSink) SendBinary(_ context.Context, _ []byte) error {
	c.mu.Lock()
	c.count++
	c.mu.Unlock()
	return nil
}
func (c *countingSink) Close(_ websocket.StatusCode, _ string) error { return nil }

// Subscribe returns an unsubscribe func. Dropping it meant every subscribe leaked a permanent
// callback: reopening a terminal doubled its output, and a closed socket kept receiving frames.
func TestReleaseTerminalSubscriptionsStopsDelivery(t *testing.T) {
	sink := &countingSink{}
	srv := &Server{
		connections:           map[frameSink]bool{sink: true},
		terminalUnsubscribers: make(map[frameSink]map[string][]func()),
	}

	var delivered int
	unsub := func() { delivered++ }
	srv.registerTerminalSubscription(sink, "term_1", unsub)

	srv.releaseTerminalSubscriptions(sink, "term_1")
	if delivered != 1 {
		t.Fatalf("unsubscribe not called: %d", delivered)
	}
	// Releasing again is a no-op, not a double-unsubscribe.
	srv.releaseTerminalSubscriptions(sink, "term_1")
	if delivered != 1 {
		t.Fatalf("double release: %d", delivered)
	}
}

// A socket may hold subscriptions to several terminals; teardown clears all of them.
func TestReleaseAllTerminalSubscriptionsOnSocketClose(t *testing.T) {
	sink := &countingSink{}
	srv := &Server{
		connections:           map[frameSink]bool{sink: true},
		terminalUnsubscribers: make(map[frameSink]map[string][]func()),
	}

	var mu sync.Mutex
	freed := 0
	for _, id := range []string{"term_1", "term_2"} {
		id := id
		srv.registerTerminalSubscription(sink, id, func() {
			mu.Lock()
			freed++
			mu.Unlock()
			_ = id
		})
	}
	// Subscribing twice to one terminal (a reconnect before teardown) must free both.
	srv.registerTerminalSubscription(sink, "term_1", func() {
		mu.Lock()
		freed++
		mu.Unlock()
	})

	srv.releaseTerminalSubscriptions(sink, "")
	if freed != 3 {
		t.Fatalf("expected 3 unsubscribes, got %d", freed)
	}
}

type terminalGate struct {
	countingSink
	send func([]byte) error
}

func (g *terminalGate) SendBinary(_ context.Context, frame []byte) error { return g.send(frame) }
func (g *terminalGate) Buffered() int64                                  { return 0 }

func newTerminalGate(srv *Server) *terminalGate {
	sink := &terminalGate{}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.connections[sink] = true
	srv.connectionRegistry.register(sink, newAdmittedSessionContext(newPrincipal("viewer", "", "", "", "", []string{"workspace.read"}, nil)))
	return sink
}

func TestTerminalRetriesFailedDeliveryDuringRestore(t *testing.T) {
	srv, ctx, url := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, url, "gate-owner")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	id := createTerminalInScope(t, ctx, owner, "create-gate", t.TempDir(), "", node, []string{"-e", `process.stdin.setRawMode(true);process.stdin.on("data",b=>process.stdout.write(b));process.stdout.write("ready")`})
	waitForTerminalOutput(t, ctx, owner, id, "ready")
	sink := newTerminalGate(srv)
	defer srv.releaseTerminalSubscriptions(sink, id)
	subscribe := func(resume bool) {
		raw, _ := json.Marshal(map[string]any{"terminalId": id, "requestId": "gate", "restore": map[string]any{"mode": "visible-snapshot", "resume": resume}})
		srv.handleSubscribeTerminal(ctx, sink, raw)
	}
	frames := make(chan []byte, 8)
	sink.send = func(frame []byte) error {
		if frame[0] == byte(terminal.OpcodeSnapshot) {
			sendTerminalInput(t, ctx, owner, id, "X")
			waitForTerminalOutput(t, ctx, owner, id, "readyX")
			return nil
		}
		frames <- frame[2:]
		return io.ErrClosedPipe
	}
	subscribe(false)
	select {
	case got := <-frames:
		if string(got) != "X" {
			t.Fatalf("restore overlap %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("output lost while snapshot was in flight")
	}
	srv.releaseTerminalSubscriptions(sink, id)
	sink.send = func(frame []byte) error { frames <- frame[2:]; return nil }
	subscribe(true)
	select {
	case got := <-frames:
		if string(got) != "X" {
			t.Fatalf("retry %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("failed write advanced cursor")
	}
}

func TestTerminalSlowViewerCatchesUpWithoutBlockingDrainingViewer(t *testing.T) {
	srv, ctx, url := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, url, "burst-owner")
	fast := dialOpenSession(t, ctx, url, "draining")
	fast.SetReadLimit(4 << 20)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := `process.stdin.setRawMode(true)
 process.stdin.on("data", b=>process.stdout.write(b[0]===98?"x".repeat(48000)+"END":b))
 process.stdout.write("ready")`
	id := createTerminalInScope(t, ctx, owner, "burst", t.TempDir(), "", node, []string{"-e", script})
	waitForTerminalOutput(t, ctx, owner, id, "ready")
	subscribeTerminalStream(t, ctx, fast, id)
	// ConPTY may prepend startup control sequences to the initial replay.
	if got := readTerminalOutputUntil(t, ctx, fast, "ready"); terminal.StripANSI(got) != "ready" {
		t.Fatal(got)
	}
	slow := newTerminalGate(srv)
	defer srv.releaseTerminalSubscriptions(slow, id)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	received := make(chan []byte, 8)
	slow.send = func(frame []byte) error {
		select {
		case received <- frame:
		case <-ctx.Done():
			return ctx.Err()
		}
		if string(frame[2:]) == "a" {
			<-unblock
		}
		return nil
	}
	next := func() terminal.StreamFrame {
		t.Helper()
		select {
		case data := <-received:
			frame, err := terminal.DecodeFrame(data)
			if err != nil {
				t.Fatal(err)
			}
			return frame
		case <-ctx.Done():
			t.Fatal("slow viewer failed to catch up")
			return terminal.StreamFrame{}
		}
	}
	raw, _ := json.Marshal(map[string]any{"terminalId": id, "requestId": "slow", "restore": map[string]any{"mode": "visible-snapshot", "scrollbackLines": 3}})
	srv.handleSubscribeTerminal(ctx, slow, raw)
	if next().Opcode != terminal.OpcodeSnapshot {
		t.Fatal("missing first snapshot")
	}
	sendTerminalInput(t, ctx, owner, id, "a")
	if string(next().Payload) != "a" || readTerminalOutputUntil(t, ctx, fast, "a") != "a" {
		t.Fatal("first echo")
	}
	for i := 0; i < 7; i++ {
		sendTerminalInput(t, ctx, owner, id, "b")
		if got := readTerminalOutputUntil(t, ctx, fast, "END"); got != strings.Repeat("x", 48000)+"END" {
			t.Fatalf("draining viewer got %d bytes", len(got))
		}
	}
	release()
	catchup := next()
	var state terminal.StateSnapshot
	if catchup.Opcode != terminal.OpcodeSnapshot || json.Unmarshal(catchup.Payload, &state) != nil || len(state.Scrollback) != 3 {
		t.Fatalf("catch-up opcode %d scrollback %d", catchup.Opcode, len(state.Scrollback))
	}
	sendTerminalInput(t, ctx, owner, id, "!")
	if got := next(); got.Opcode != terminal.OpcodeOutput || string(got.Payload) != "!" {
		t.Fatalf("unexpected frame after catch-up %d (%d bytes)", got.Opcode, len(got.Payload))
	}
}
