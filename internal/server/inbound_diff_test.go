package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
	"github.com/coder/websocket"
)

func diffSubscribeMessage(id, requestID, cwd string) map[string]any {
	return map[string]any{
		"type": "checkout.diff.subscribe.request", "requestId": requestID,
		"subscriptionId": id, "cwd": cwd, "compare": map[string]any{"mode": "uncommitted"},
	}
}

func diffUnsubscribeMessage(id string) map[string]any {
	return map[string]any{"type": "checkout.diff.unsubscribe.request", "requestId": "unsubscribe_" + id, "subscriptionId": id}
}

func dialDiffSession(t *testing.T, ctx context.Context, srv *Server) *websocket.Conn {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "slow-diff")
}

// Hold the initial Git read before the listener exists. The real socket has to
// keep reading both new requests and disconnects during that interval.
func blockInitialDiff(t *testing.T, srv *Server) (started, canceled <-chan struct{}) {
	t.Helper()
	entered, stopped, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(unblock) })
	var first sync.Once
	srv.initialDiff = func(ctx context.Context, _ string, _ map[string]any) []workspace.ParsedDiffFile {
		startedHere := false
		first.Do(func() {
			startedHere = true
			close(entered)
		})
		if !startedHere {
			t.Error("another initial diff started while the first occupied this pane")
			return nil
		}
		select {
		case <-ctx.Done():
			close(stopped)
		case <-unblock:
		}
		return nil
	}
	return entered, stopped
}

func TestSlowDiffReadAllowsPingAndPeerDisconnect(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	started, canceled := blockInitialDiff(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "slow", t.TempDir()))
	awaitSignal(t, started, "Git read to start")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "ping", "requestId": "fast", "connectionSentAt": 1})
	if got := readSessionPayloadUntil(t, ctx, ws, "pong", nil); got["requestId"] != "fast" {
		t.Fatalf("unexpected ping reply: %v", got)
	}
	if err := ws.CloseNow(); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, canceled, "the peer disconnect to cancel the initial Git read")
}

func TestDiffChangesAreOrderedPerPaneWithoutBlockingAnotherPane(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	first, other, next := t.TempDir(), t.TempDir(), t.TempDir()
	started, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	beforeReplacement := make(chan map[string]any, 1)
	srv.initialDiff = func(ctx context.Context, cwd string, _ map[string]any) []workspace.ParsedDiffFile {
		switch cwd {
		case first:
			close(started)
			select {
			case <-ctx.Done():
			case <-unblock:
			}
		case next:
			counts, _ := srv.runtimeCounts()
			beforeReplacement <- counts
		}
		return []workspace.ParsedDiffFile{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "first", first))
	awaitSignal(t, started, "the first pane's initial Git read")
	sendSessionFrame(t, ctx, ws, diffUnsubscribeMessage("pane"))
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "replacement", next))
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("independent", "other", other))
	for _, want := range []string{"other", "first", "replacement"} {
		got := readSessionPayloadUntil(t, ctx, ws, "checkout.diff.subscribe.response", nil)
		if got["requestId"] != want {
			t.Fatalf("next subscription response = %v, want %s", got, want)
		}
		if want == "other" {
			release()
		}
	}
	// Only the independent pane may still own a listener when the replacement
	// starts reading Git. An unsubscribe that overtook the first read leaks it.
	var counts map[string]any
	select {
	case counts = <-beforeReplacement:
	default:
		t.Fatal("replacement replied without reading its initial diff")
	}
	if counts["diffListeners"] != 1 || counts["diffSubscriptions"] != 1 {
		t.Fatalf("ownership before replacement: %v", counts)
	}
}

func TestPendingDiffAndSkillsShareByteBudget(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	defer blockSkillsQueue(t, srv)()
	started, canceled := blockInitialDiff(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	cwd := t.TempDir()
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "active", cwd))
	awaitSignal(t, started, "the active pane's Git read")
	// Each message fits alone; together the JSON envelopes exceed the budget.
	padding := strings.Repeat("x", inboundPendingByteLimit/2)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.get_status.request", "requestId": "skills", "padding": padding,
	})
	queued := diffSubscribeMessage("pane", "over-bytes", cwd)
	queued["padding"] = padding
	sendSessionFrame(t, ctx, ws, queued)
	if got := readSessionPayloadUntil(t, ctx, ws, "rpc_error", nil); got["requestId"] != "over-bytes" || got["code"] != "resource_limit" {
		t.Fatalf("unexpected byte-budget rejection: %v", got)
	}
	if err := ws.CloseNow(); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, canceled, "disconnect to discard pending work and stop the active pane")
}

func TestPendingDiffSharesSkillsBudgetAndRejectsLostUnsubscribe(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	defer blockSkillsQueue(t, srv)()
	started, canceled := blockInitialDiff(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	cwd := t.TempDir()
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "slow", cwd))
	awaitSignal(t, started, "the active pane's Git read")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.get_status.request", "requestId": "skills"})
	for i := range inboundPendingLimit - 1 {
		sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", fmt.Sprintf("queued-%d", i), cwd))
	}
	sendSessionFrame(t, ctx, ws, diffSubscribeMessage("pane", "overflow", cwd))
	if got := readSessionPayloadUntil(t, ctx, ws, "rpc_error", nil); got["requestId"] != "overflow" || got["code"] != "resource_limit" {
		t.Fatalf("wrong request rejected: %v", got)
	}
	// A full queue cannot acknowledge this unsubscribe. Disconnect so reconnect
	// restores only the subscriptions the client still owns, rather than
	// silently retaining one the client believes it released.
	sendSessionFrame(t, ctx, ws, diffUnsubscribeMessage("pane"))
	_, _, err := ws.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("unacknowledged unsubscribe overflow: %v", err)
	}
	awaitSignal(t, canceled, "overloaded pane to stop reading Git")
}
