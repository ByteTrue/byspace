package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/coder/websocket"
)

type blockingUsageTransport struct {
	started   chan struct{}
	canceled  chan struct{}
	afterHold <-chan struct{}

	calls         atomic.Int64
	canceledCalls atomic.Int64
	active        atomic.Int64
	maxActive     atomic.Int64
}

func newBlockingUsageTransport(afterHold <-chan struct{}) *blockingUsageTransport {
	return &blockingUsageTransport{
		started:   make(chan struct{}, 256),
		canceled:  make(chan struct{}, 256),
		afterHold: afterHold,
	}
}

func (b *blockingUsageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	b.calls.Add(1)
	active := b.active.Add(1)
	defer b.active.Add(-1)
	for {
		previous := b.maxActive.Load()
		if active <= previous || b.maxActive.CompareAndSwap(previous, active) {
			break
		}
	}
	b.started <- struct{}{}
	<-r.Context().Done()
	b.canceledCalls.Add(1)
	b.canceled <- struct{}{}
	if b.afterHold != nil {
		<-b.afterHold
	}
	return nil, r.Context().Err()
}

func awaitTransportSignal(t *testing.T, signal <-chan struct{}, count int, what string) {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for index := 0; index < count; index++ {
		select {
		case <-signal:
		case <-timeout.C:
			t.Fatalf("timed out waiting for %d %s, got %d", count, what, index)
		}
	}
}

func newInboundTestServer(t *testing.T, transport http.RoundTripper) (*Server, string) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:                   t.TempDir(),
		Version:                   "test",
		SkipProviderCatalogWarmup: true,
		UsageTransport:            transport,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	config := map[string]any{"usageIntegrations": map[string]any{"work-key": externalUsageEntry(t, "key")}}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func slowUsageRequest(requestID string) map[string]any {
	return map[string]any{
		"type":      "provider.usage.list.request",
		"requestId": requestID,
		"sourceId":  "usage:work-key",
		"refresh":   true,
	}
}

func readSessionPayloadUntil(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s: %v", wantType, err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" || envelope.Message.Type != wantType {
			continue
		}
		if match == nil || match(envelope.Message.Payload) {
			return envelope.Message.Payload
		}
	}
}

// A slow session RPC occupies one handler without blocking the socket's read loop: a fast RPC
// queued behind it still answers. Dropping the socket cancels the slow handler's context so the
// connection owns its work instead of detaching it with WithoutCancel.
func TestSlowSessionRPCDoesNotBlockReadLoopAndDisconnectCancelsHandler(t *testing.T) {
	transport := newBlockingUsageTransport(nil)
	_, wsURL := newInboundTestServer(t, transport)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, wsURL, "slow-connection")

	sendSessionFrame(t, ctx, ws, slowUsageRequest("slow"))
	awaitTransportSignal(t, transport.started, 1, "slow handler starts")

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "ping", "requestId": "fast", "connectionSentAt": 1})
	pong := readSessionPayloadUntil(t, ctx, ws, "pong", func(payload map[string]any) bool {
		return payload["requestId"] == "fast"
	})
	if pong["requestId"] != "fast" {
		t.Fatalf("pong = %+v", pong)
	}
	if transport.canceledCalls.Load() != 0 {
		t.Fatal("the slow handler was canceled before the socket closed")
	}

	if err := ws.CloseNow(); err != nil {
		t.Fatal(err)
	}
	awaitTransportSignal(t, transport.canceled, 1, "disconnect cancels the slow handler")
}

// One connection never runs more than the configured number of async handlers at once. Accepted
// messages wait in a bounded queue; overflow is rejected explicitly so the read loop stays
// responsive. Disconnecting cancels executing handlers and discards queued work.
func TestConnectionInboundConcurrencyQueueAndDisconnectCancellation(t *testing.T) {
	transport := newBlockingUsageTransport(nil)
	srv, wsURL := newInboundTestServer(t, transport)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, wsURL, "bounded-connection")

	for index := 0; index < inboundHandlerConcurrency; index++ {
		sendSessionFrame(t, ctx, ws, slowUsageRequest(fmt.Sprintf("running-%d", index)))
	}
	awaitTransportSignal(t, transport.started, inboundHandlerConcurrency, "running handlers start")
	if got := transport.maxActive.Load(); got != inboundHandlerConcurrency {
		t.Fatalf("max concurrent handlers = %d, want %d", got, inboundHandlerConcurrency)
	}

	for index := 0; index < inboundPendingLimit; index++ {
		sendSessionFrame(t, ctx, ws, slowUsageRequest(fmt.Sprintf("queued-%d", index)))
	}
	sendSessionFrame(t, ctx, ws, slowUsageRequest("overflow"))
	rejected := readSessionPayloadUntil(t, ctx, ws, "rpc_error", func(payload map[string]any) bool {
		requestID, _ := payload["requestId"].(string)
		return strings.HasPrefix(requestID, "queued-") || requestID == "overflow"
	})
	if rejected["requestId"] != "overflow" {
		t.Fatalf("first rejected request = %+v, want overflow: queued work must be accepted before the hard bound", rejected)
	}
	if rejected["code"] != "resource_limit" {
		t.Fatalf("overflow error = %+v", rejected)
	}
	if got := transport.calls.Load(); got != inboundHandlerConcurrency {
		t.Fatalf("started %d handlers, want %d", got, inboundHandlerConcurrency)
	}

	if err := ws.CloseNow(); err != nil {
		t.Fatal(err)
	}
	awaitTransportSignal(t, transport.canceled, inboundHandlerConcurrency, "disconnect cancels running handlers")
	if err := srv.Close(); err != nil {
		t.Fatalf("Close after disconnect: %v", err)
	}
	if got := transport.calls.Load(); got != inboundHandlerConcurrency {
		t.Fatalf("queued handlers started after disconnect: calls = %d, want %d", got, inboundHandlerConcurrency)
	}
	if got := transport.maxActive.Load(); got != inboundHandlerConcurrency {
		t.Fatalf("max concurrent handlers = %d, want %d", got, inboundHandlerConcurrency)
	}
}

// Disconnect cancels the request immediately. Its resources must survive until
// the in-flight transport has returned, including cancellation cleanup.
func TestDirectInboundDrainsBeforeReleasingSubscriptions(t *testing.T) {
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	transport := newBlockingUsageTransport(hold)
	srv, wsURL := newInboundTestServer(t, transport)
	t.Cleanup(release)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, wsURL, "inbound-drain")
	sendSessionFrame(t, ctx, ws, slowUsageRequest("drain"))
	awaitTransportSignal(t, transport.started, 1, "usage handler started")
	sinks := activeConnectionSinks(srv)
	unsubscribed := make(chan int64, 1)
	if len(sinks) != 1 || !srv.registerTerminalSubscription(sinks[0], "probe", func() { unsubscribed <- transport.active.Load() }) {
		t.Fatal("direct subscription missing")
	}
	if err := ws.CloseNow(); err != nil {
		t.Fatal(err)
	}
	awaitTransportSignal(t, transport.canceled, 1, "disconnect cancels the RPC")
	release()
	select {
	case running := <-unsubscribed:
		if running != 0 {
			t.Fatalf("direct sink released subscriptions with %d active RPCs", running)
		}
	case <-ctx.Done():
		t.Fatal("direct handler failed to release its subscriptions")
	}
	waitForSinkReleased(t, srv, sinks[0])
}

// The RPC itself may close the routed sink (e.g. a failed host-link write).
// Closing must cancel the RPC without freeing its state underneath it or
// waiting synchronously for the current goroutine to return.
type selfClosingUsageTransport struct {
	started   chan struct{}
	closeSink chan frameSink
	returned  atomic.Bool
}

func (p *selfClosingUsageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	close(p.started)
	defer p.returned.Store(true)
	select {
	case sink := <-p.closeSink:
		_ = sink.Close(websocket.StatusGoingAway, "route failed")
	case <-r.Context().Done():
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestVirtualInboundSelfCloseDrainsBeforeReleasingSubscriptions(t *testing.T) {
	transport := &selfClosingUsageTransport{started: make(chan struct{}), closeSink: make(chan frameSink, 1)}
	srv, wsURL := newInboundTestServer(t, transport)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := dialOpenSession(t, ctx, wsURL, "inbound-owner")
	opened := hostRPCRequest(t, ctx, owner, map[string]any{
		"type": "hosts.link.open.request", "requestId": "open", "channelId": "channel",
	}, "hosts.link.open.response")
	routeID := opened["routeId"].(string)
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"hello","clientId":"routed-usage","clientType":"browser","protocolVersion":1}`,
	})
	readHostRouteDataUntil(t, ctx, owner, routeID, isHostRouteServerInfo)
	sendRouteSessionFrame(t, ctx, owner, routeID, slowUsageRequest("self-close"))
	awaitTransportSignal(t, transport.started, 1, "routed usage handler started")
	srv.mu.Lock()
	sink := srv.hostLinkChannels[routeID].virtualSink
	srv.mu.Unlock()
	unsubscribed := make(chan bool, 1)
	if !srv.registerTerminalSubscription(sink, "probe", func() { unsubscribed <- transport.returned.Load() }) {
		t.Fatal("routed subscription missing")
	}
	transport.closeSink <- sink
	closed := readUntilSessionType(t, ctx, owner, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID {
		t.Fatalf("wrong route closed: %v", closed)
	}
	select {
	case drained := <-unsubscribed:
		if !drained {
			t.Fatal("routed sink released its subscriptions inside the RPC that closed it")
		}
	case <-ctx.Done():
		t.Fatal("routed handler failed to release its subscriptions")
	}
	waitForSinkReleased(t, srv, sink)
	pong := sendSessionAwait(t, ctx, owner, map[string]any{"type": "ping", "requestId": "parent-alive", "connectionSentAt": 1}, "pong")
	if pong["requestId"] != "parent-alive" {
		t.Fatalf("routed failure broke parent transport: %v", pong)
	}
}

// Server.Close owns every accepted inbound handler: it cancels the handler's context and does not
// return until the handler has stopped using server resources.
func TestServerCloseCancelsAndWaitsForInboundHandlers(t *testing.T) {
	hold := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(hold) }) }
	transport := newBlockingUsageTransport(hold)
	srv, wsURL := newInboundTestServer(t, transport)
	t.Cleanup(release)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, wsURL, "close-waits")

	sendSessionFrame(t, ctx, ws, slowUsageRequest("slow-close"))
	awaitTransportSignal(t, transport.started, 1, "slow handler starts")

	closeDone := make(chan error, 1)
	go func() {
		err := srv.Close()
		if active := transport.active.Load(); active != 0 {
			t.Errorf("Close returned with %d canceled transports still unwinding", active)
		}
		closeDone <- err
	}()
	awaitTransportSignal(t, transport.canceled, 1, "server Close cancels the handler")
	release()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the inbound handler stopped")
	}
}

func TestConnectionRejectedDuringShutdownReleasesTransportMetadata(t *testing.T) {
	srv, wsURL := newInboundTestServer(t, nil)
	// The HTTP listener can still finish an upgrade after the admission gate closes.
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != wsCloseServerShutdown {
		t.Fatalf("expected the shutdown close frame, got %v", err)
	}
	waitForNoConnectionResources(t, srv)
}

func TestCanceledSessionRPCDoesNotWriteToTheSharedTransport(t *testing.T) {
	transport := newBlockingUsageTransport(nil)
	srv, _ := newInboundTestServer(t, transport)
	sink := &recordingSink{}
	hello := helloFrame(t)
	frame := request(t, map[string]any{"type": "session", "message": slowUsageRequest("canceled")})
	stage := 0
	srv.serveSessionOnSinkGreeted(t.Context(), sink, func(context.Context) (e2ee.Frame, error) {
		switch stage {
		case 0:
			stage++
			return e2ee.Frame{Data: hello}, nil
		case 1:
			stage++
			sink.reset()
			return e2ee.Frame{Data: frame}, nil
		default:
			awaitTransportSignal(t, transport.started, 1, "request started")
			return e2ee.Frame{}, context.Canceled
		}
	}, true)
	if got := sessionTypes(sink); len(got) != 0 {
		t.Fatalf("canceled RPC wrote to the transport: %v", got)
	}
}

func blockSkillsQueue(t *testing.T, srv *Server) func() {
	t.Helper()
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	if !srv.skillsQueue.enqueue(func() { <-hold }) {
		t.Fatal("queue rejected the first job")
	}
	return release
}

func TestSkillsShareConnectionPendingLimitAndDoNotReplyAfterDisconnect(t *testing.T) {
	sandboxUserHome(t)
	// Count every frame, including any late write after disconnect. Skip the
	// unrelated catalog warmup, which broadcasts providers_snapshot_update to all sinks.
	srv := newFactoryTestServer(t, t.TempDir())
	release := blockSkillsQueue(t, srv)
	sink := &recordingSink{}
	index := 0
	srv.serveSessionOnSinkGreeted(t.Context(), sink, func(context.Context) (e2ee.Frame, error) {
		if index > inboundPendingLimit {
			return e2ee.Frame{}, context.Canceled
		}
		frame := fmt.Sprintf(`{"type":"session","message":{"type":"agent.skills.get_status.request","requestId":"skills-%d"}}`, index)
		index++
		return e2ee.Frame{Data: []byte(frame)}, nil
	}, true)
	if got := sink.count(); got != 1 {
		t.Fatalf("received %d replies behind a blocked skills queue, want exactly one overflow error: %v", got, sessionTypes(sink))
	}
	rejected := lastSessionPayload[map[string]any](t, sink, "rpc_error")
	if rejected["code"] != "resource_limit" || rejected["requestId"] != fmt.Sprintf("skills-%d", inboundPendingLimit) {
		t.Fatalf("unexpected rejection: %+v", rejected)
	}
	release()
	srv.skillsQueue.stop()
	if got := sink.count(); got != 1 {
		t.Fatalf("queued requests were dispatched to a disconnected client: %d replies: %v", got, sessionTypes(sink))
	}
}

// Hold one Skills response inside the sink. With the other slots occupied,
// another ordinary RPC must queue and an inline registration must not overtake
// its own admission by running as an extra handler.
func TestSkillsAndOrderedMessagesShareActiveInboundSlots(t *testing.T) {
	sandboxUserHome(t)
	transport := newBlockingUsageTransport(nil)
	srv, _ := newInboundTestServer(t, transport)
	started, hold := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sink := &recordingSink{onText: func(text string) {
		if strings.Contains(text, `"agent.skills.get_status.response"`) {
			close(started)
			select {
			case <-hold:
			case <-ctx.Done():
			}
		}
	}}
	index := -1
	srv.serveSessionOnSinkGreeted(ctx, sink, func(context.Context) (e2ee.Frame, error) {
		var msg map[string]any
		switch index {
		case -1:
			index++
			return e2ee.Frame{Data: helloFrame(t)}, nil
		case 0:
			msg = map[string]any{"type": "agent.skills.get_status.request", "requestId": "skills"}
		case inboundHandlerConcurrency:
			awaitTransportSignal(t, transport.started, inboundHandlerConcurrency-1, "remaining active slots filled")
			msg = slowUsageRequest("queued")
		case inboundHandlerConcurrency + 1:
			msg = map[string]any{"type": "file.upload.request", "requestId": "ordered"}
		case inboundHandlerConcurrency + 2:
			release()
			awaitTransportSignal(t, transport.started, 1, "queued RPC starts after Skills finishes")
			return e2ee.Frame{}, context.Canceled
		default:
			if index == 1 {
				awaitTransportSignal(t, started, 1, "Skills response reached sink")
			}
			msg = slowUsageRequest(fmt.Sprintf("active-%d", index))
		}
		index++
		return e2ee.Frame{Data: request(t, map[string]any{"type": "session", "message": msg})}, nil
	}, false)
	rejected := lastSessionPayload[map[string]any](t, sink, "rpc_error")
	if rejected["requestId"] != "ordered" || rejected["code"] != "resource_limit" {
		t.Fatalf("expected explicit rejection of the extra registration: %v", rejected)
	}
}

// The initial sync on reload can arrive behind eight active RPCs. It must
// wait for a slot, then drain in order even when two slots become available.
func TestTimelineSubscriptionQueuesBehindActiveInboundSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newTimelineTestServer()
		pongs, firstView := make(chan struct{}), make(chan struct{})
		sink := &recordingSink{onText: func(text string) {
			switch {
			case strings.Contains(text, `"type":"pong"`):
				<-pongs
			case strings.Contains(text, `"agent.timeline.set_subscription.response"`) && strings.Contains(text, `"requestId":"first"`):
				<-firstView
			}
		}}
		conn := srv.openInboundSession(t.Context(), sink)
		defer conn.wait()
		defer conn.cancelSession()
		defer close(pongs)
		release := sync.OnceFunc(func() { close(firstView) })
		defer release()
		conn.handleTextFrame(helloFrame(t))
		sink.reset()
		for range inboundHandlerConcurrency {
			conn.handleTextFrame([]byte(`{"type":"session","message":{"type":"ping","requestId":"loading"}}`))
		}
		synctest.Wait()
		if got := sessionTypes(sink); len(got) != inboundHandlerConcurrency {
			t.Fatalf("initial replies = %v, want all slots held", got)
		}
		sink.reset()
		conn.handleTextFrame(subscribeFrame(t, "first", []string{"a"}))
		conn.handleTextFrame(subscribeFrame(t, "second", []string{"b"}))
		synctest.Wait()
		if got := sessionTypes(sink); len(got) != 0 {
			t.Fatalf("subscription rejected or exceeded active limit: %v", got)
		}
		pongs <- struct{}{}
		pongs <- struct{}{}
		synctest.Wait()
		if got := sessionTypes(sink); len(got) != 1 || got[0] != "agent.timeline.set_subscription.response" {
			t.Fatalf("subscription overtook first response: %v", got)
		}
		srv.broadcastSessionMsg("agent_stream", map[string]any{"agentId": "a"})
		if got := sessionTypes(sink); len(got) != 2 || got[1] != "agent_stream" {
			t.Fatalf("first subscription not active: %v", got)
		}
		release()
		synctest.Wait()
		if got := sessionTypes(sink); len(got) != 3 || got[2] != "agent.timeline.set_subscription.response" {
			t.Fatalf("second subscription not acknowledged: %v", got)
		}
		sink.reset()
		srv.broadcastSessionMsg("agent_stream", map[string]any{"agentId": "a"})
		srv.broadcastSessionMsg("agent_stream", map[string]any{"agentId": "b"})
		if got := sessionTypes(sink); len(got) != 1 || decodeLastSessionPayload(t, sink, "agent_stream")["agentId"] != "b" {
			t.Fatalf("expected only the latest view: %v", got)
		}
	})
}

// Unlike a disconnect, server shutdown must drain the Skills commands of a
// connected client, even when that client's ordinary RPCs are being canceled.
func TestServerCloseDrainsSkillsInOrderWithFullConnectionQueue(t *testing.T) {
	sandboxUserHome(t)
	transport := newBlockingUsageTransport(nil)
	srv, wsURL := newInboundTestServer(t, transport)
	release := blockSkillsQueue(t, srv)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, wsURL, "mixed-queue")
	for i := range inboundHandlerConcurrency {
		sendSessionFrame(t, ctx, ws, slowUsageRequest(fmt.Sprintf("active-%d", i)))
	}
	awaitTransportSignal(t, transport.started, inboundHandlerConcurrency, "ordinary RPCs started")
	for i := range inboundPendingLimit - 2 {
		sendSessionFrame(t, ctx, ws, slowUsageRequest(fmt.Sprintf("pending-%d", i)))
	}
	ids := []string{"first", "second"}
	for _, id := range ids {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.get_status.request", "requestId": id})
	}
	sendSessionFrame(t, ctx, ws, slowUsageRequest("overflow"))
	rejected := readSessionPayloadUntil(t, ctx, ws, "rpc_error", nil)
	if rejected["requestId"] != "overflow" || rejected["code"] != "resource_limit" {
		t.Fatalf("Skills and ordinary RPCs did not share the pending limit: %+v", rejected)
	}
	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	defer func() {
		release()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("Close: %v", err)
			}
		case <-ctx.Done():
			t.Error("server did not drain the Skills queue")
		}
	}()
	awaitTransportSignal(t, transport.canceled, inboundHandlerConcurrency, "shutdown canceled ordinary RPCs")
	release()
	for _, id := range ids {
		payload := readSessionPayloadUntil(t, ctx, ws, "agent.skills.get_status.response", nil)
		if payload["requestId"] != id || payload["error"] != nil {
			t.Fatalf("expected successful Skills response %q, got %+v", id, payload)
		}
	}
	if got := transport.calls.Load(); got != inboundHandlerConcurrency {
		t.Fatalf("queued ordinary RPCs ran during shutdown: %d calls", got)
	}
}

// When the serial skills queue is closing, a skills request is rejected with the daemon's existing
// shutdown close frame instead of being silently dropped (which left the client waiting for an RPC
// response until its timeout).
func TestSkillsSubmissionDuringShutdownNotifiesClient(t *testing.T) {
	srv, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "skills-shutdown")
	srv.skillsQueue.stop()

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.get_status.request", "requestId": "skills-1"})
	var closeErr websocket.CloseError
	for {
		_, _, err := ws.Read(ctx)
		if err == nil {
			continue
		}
		if !errors.As(err, &closeErr) {
			t.Fatalf("read error = %v, want a WebSocket close error", err)
		}
		break
	}
	if closeErr.Code != wsCloseServerShutdown || closeErr.Reason != "Server shutting down" {
		t.Fatalf("close = %d %q, want %d %q", closeErr.Code, closeErr.Reason, wsCloseServerShutdown, "Server shutting down")
	}
}
