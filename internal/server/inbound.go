package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Ordinary RPCs, ordered registrations and Skills share each connection's
// active slots. Queued RPCs and Skills also share a count and byte budget.
const (
	inboundHandlerConcurrency = 8
	inboundPendingLimit       = 32
	inboundPendingByteLimit   = 8 << 20
)

type inboundKind uint8

const (
	inboundConcurrent inboundKind = iota
	inboundInline
	inboundSkills
	inboundDiff
	inboundTimeline
)

type inboundRequest struct {
	raw    json.RawMessage
	kind   inboundKind
	diffID string
}

func classifyInbound(raw json.RawMessage) inboundRequest {
	var head struct {
		Type           string `json:"type"`
		SubscriptionID string `json:"subscriptionId"`
	}
	_ = json.Unmarshal(raw, &head)
	req := inboundRequest{raw: raw}
	switch head.Type {
	case "agent.timeline.set_subscription.request":
		// Each update replaces the socket's entire view. Serialize them even
		// when a burst makes the first one wait for a handler slot.
		req.kind = inboundTimeline
	case "checkout.diff.subscribe.request", "checkout.diff.unsubscribe.request":
		// Only a later change to the same pane depends on the initial Git read.
		req.kind, req.diffID = inboundDiff, head.SubscriptionID
	case "terminal.input.request":
		// Like binary keystrokes, apply JSON input before reading the next frame.
		// Concurrent handlers can race at the PTY and overflow the pending queue.
		req.kind = inboundInline
	case "push.register.request", "push.unregister.request",
		"workspace.archive.request", "workspace.archive.commit.request", "workspace.worktree.archive.request", "workspace.archive.undo.request", "workspace.recovery.restore.request",
		"file.upload.request", "terminal.create.request", "terminal.subscribe.request", "terminal.list.subscribe.request",
		"terminal.unsubscribe.request", "terminal.list.unsubscribe.request",
		"fs.file.subscribe.request", "fs.file.unsubscribe.request":
		// The following frame can depend on the registration (e.g. upload bytes).
		req.kind = inboundInline
	default:
		if strings.HasPrefix(head.Type, "agent.skills.") {
			req.kind = inboundSkills
		}
	}
	return req
}

type inboundSession struct {
	server *Server
	sink   frameSink

	// Shutdown cancels RPCs but drains Skills commands from still-connected clients.
	// Disconnect cancels both, including commands waiting behind another client.
	connectionCtx context.Context
	disconnect    context.CancelFunc
	rpcCtx        context.Context
	cancelRPCs    context.CancelFunc

	mu             sync.Mutex
	closed         bool
	slots          chan struct{}
	queue          []inboundRequest
	activeTimeline bool
	activeDiff     map[string]bool // only active handlers, never one worker per pane
	pendingSkills  int
	queuedBytes    int
	active         int // Includes ordered calls and the current Skills job.
	onDrained      func()
}

func (s *Server) openInboundSession(parent context.Context, sink frameSink) *inboundSession {
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.inboundClosing {
		return nil
	}
	connection, disconnect := context.WithCancel(parent)
	ctx, cancel := context.WithCancel(connection)
	session := &inboundSession{
		server: s, sink: sink, slots: make(chan struct{}, inboundHandlerConcurrency),
		connectionCtx: connection, disconnect: disconnect, rpcCtx: ctx, cancelRPCs: cancel,
	}
	if s.inboundSessions == nil {
		s.inboundSessions = make(map[*inboundSession]struct{})
	}
	s.inboundSessions[session] = struct{}{}
	// Both physical sockets and virtual channels register before opening.
	// Disconnect must still cancel Skills after shutdown has drained the RPC index.
	s.connectionRegistry.track(sink, session.cancelSession)
	return session
}

// Serialize Add with the closing gate, not with Wait or the handlers themselves.
func (s *Server) beginInboundHandler() bool {
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.inboundClosing {
		return false
	}
	s.inboundHandlers.Add(1)
	return true
}

func (s *Server) cancelInboundHandlers() {
	s.inboundMu.Lock()
	s.inboundClosing = true
	sessions := s.inboundSessions
	s.inboundSessions = nil
	s.inboundMu.Unlock()

	for session := range sessions {
		session.cancelRPCs()
	}
}

func (session *inboundSession) cancelSession() {
	session.mu.Lock()
	session.closed = true
	session.queue = nil
	hasSkills := session.pendingSkills > 0
	session.pendingSkills = 0
	session.queuedBytes = 0
	session.mu.Unlock()
	session.disconnect()
	if hasSkills {
		session.server.skillsQueue.discardCanceled()
	}
	session.server.inboundMu.Lock()
	delete(session.server.inboundSessions, session)
	session.server.inboundMu.Unlock()
}

// Called once after cancellation. A virtual handler can close its own sink,
// so it must hand off cleanup to the last handler instead of waiting for itself.
func (session *inboundSession) afterDrain(cleanup func()) {
	session.mu.Lock()
	if session.active != 0 {
		session.onDrained = cleanup
		session.mu.Unlock()
		return
	}
	session.mu.Unlock()
	cleanup()
}

func (session *inboundSession) wait() {
	done := make(chan struct{})
	session.afterDrain(func() { close(done) })
	<-done
}

func (session *inboundSession) dispatch(raw json.RawMessage) {
	req := classifyInbound(raw)
	session.mu.Lock()
	if session.closed || session.rpcCtx.Err() != nil {
		session.mu.Unlock()
		return
	}
	if req.kind != inboundSkills && session.canStartLocked(req) && session.trySlotLocked() {
		// Preserve immediate registration when a slot is free. Only timeline
		// views can queue: no subsequent binary frame depends on them.
		if req.kind != inboundInline && req.kind != inboundTimeline {
			session.startHandlerLocked(req)
			session.mu.Unlock()
			return
		}
		if req.kind == inboundTimeline {
			session.activeTimeline = true
		}
		session.mu.Unlock()
		defer session.server.inboundHandlers.Done()
		defer session.handlerFinished(req)
		session.handle(session.rpcCtx, raw)
		return
	}
	if req.kind == inboundInline || len(session.queue)+session.pendingSkills >= inboundPendingLimit || session.queuedBytes+len(raw) > inboundPendingByteLimit {
		session.mu.Unlock()
		session.rejectOverflow(raw)
		return
	}
	session.queuedBytes += len(raw)
	if req.kind != inboundSkills {
		session.queue = append(session.queue, req)
		session.mu.Unlock()
		return
	}
	session.pendingSkills++
	session.mu.Unlock()

	// Enqueue on the read loop to preserve arrival order across Skills mutations.
	if !session.server.skillsQueue.enqueueFor(session.connectionCtx, func() { session.runSkills(req) }) {
		session.mu.Lock()
		if !session.closed {
			session.pendingSkills--
			session.queuedBytes -= len(raw)
		}
		session.mu.Unlock()
		if session.connectionCtx.Err() == nil {
			_ = session.sink.Close(wsCloseServerShutdown, "Server shutting down")
		}
	}
}

func (session *inboundSession) runSkills(req inboundRequest) {
	// Wait only on the FIFO worker, never the read loop. On shutdown, the
	// ordinary RPCs are canceled first so accepted Skills can take their slots.
	select {
	case session.slots <- struct{}{}:
	case <-session.connectionCtx.Done():
		return
	}
	session.mu.Lock()
	if session.closed || session.connectionCtx.Err() != nil {
		<-session.slots
		session.mu.Unlock()
		return
	}
	session.pendingSkills--
	session.queuedBytes -= len(req.raw)
	session.active++
	session.mu.Unlock()
	defer session.handlerFinished(req)
	session.handle(session.connectionCtx, req.raw)
}

func (session *inboundSession) trySlotLocked() bool {
	select {
	case session.slots <- struct{}{}:
	default:
		return false
	}
	if !session.server.beginInboundHandler() {
		<-session.slots
		return false
	}
	session.active++
	return true
}

func (session *inboundSession) canStartLocked(req inboundRequest) bool {
	if req.kind == inboundTimeline {
		return !session.activeTimeline
	}
	return req.kind != inboundDiff || !session.activeDiff[req.diffID]
}

func (session *inboundSession) startHandlerLocked(req inboundRequest) {
	if req.kind == inboundTimeline {
		session.activeTimeline = true
	}
	if req.kind == inboundDiff {
		if session.activeDiff == nil {
			session.activeDiff = make(map[string]bool)
		}
		session.activeDiff[req.diffID] = true
	}
	go func() {
		defer session.server.inboundHandlers.Done()
		defer session.handlerFinished(req)
		session.handle(session.rpcCtx, req.raw)
	}()
}

func (session *inboundSession) handle(ctx context.Context, raw json.RawMessage) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("session handler panicked", "error", recovered, "stack", string(debug.Stack()))
		}
	}()
	if ctx.Err() == nil {
		session.server.handleSessionMessage(ctx, session.sink, raw)
	}
}

func (session *inboundSession) handlerFinished(finished inboundRequest) {
	session.mu.Lock()
	if finished.kind == inboundTimeline {
		session.activeTimeline = false
	}
	if finished.kind == inboundDiff {
		delete(session.activeDiff, finished.diffID)
	}
	session.active--
	<-session.slots
	if !session.closed && session.rpcCtx.Err() == nil {
		// Changes queued behind a busy pane must not hold a second slot.
		// The first runnable item preserves FIFO within each pane.
		i := slices.IndexFunc(session.queue, session.canStartLocked)
		if i >= 0 && session.trySlotLocked() {
			req := session.queue[i]
			session.queue = slices.Delete(session.queue, i, i+1)
			session.queuedBytes -= len(req.raw)
			session.startHandlerLocked(req)
		}
	}
	var cleanup func()
	if session.active == 0 {
		cleanup, session.onDrained = session.onDrained, nil
	}
	session.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}

func (session *inboundSession) rejectOverflow(raw json.RawMessage) {
	var base struct {
		Type      string `json:"type"`
		RequestID string `json:"requestId"`
	}
	if json.Unmarshal(raw, &base) != nil {
		return
	}
	if base.Type == "checkout.diff.unsubscribe.request" {
		// An overflowed unsubscribe has no safe synchronous recovery: either the
		// subscription must be released on disconnect or the client silently keeps
		// receiving a stream it believes it closed. Disconnect and let reconnect
		// restore only the subscriptions the client still owns.
		_ = session.sink.Close(websocket.StatusTryAgainLater, "Too many pending subscription changes")
		return
	}
	if base.RequestID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(session.rpcCtx, 2*time.Second)
	defer cancel()
	_ = session.server.sendSessionMsg(ctx, session.sink, "rpc_error", map[string]any{
		"requestId":   base.RequestID,
		"requestType": base.Type,
		"error":       "Too many in-flight requests on this connection",
		"code":        "resource_limit",
	})
}
