package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Ordinary RPCs, ordered registrations and Skills share each connection's
// active slots. Queued RPCs and Skills also share a count and byte budget.
const (
	inboundHandlerConcurrency = 8
	inboundPendingLimit       = 32
	inboundPendingByteLimit   = 8 << 20
)

type inboundSession struct {
	server *Server
	sink   frameSink

	// Shutdown cancels RPCs but drains Skills commands from still-connected clients.
	// Disconnect cancels both, including commands waiting behind another client.
	connectionCtx context.Context
	disconnect    context.CancelFunc
	rpcCtx        context.Context
	cancelRPCs    context.CancelFunc

	mu            sync.Mutex
	closed        bool
	slots         chan struct{}
	queue         []json.RawMessage
	pendingSkills int
	queuedBytes   int
	active        int // Includes ordered calls and the current Skills job.
	onDrained     func()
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

func (s *Server) shutdownInboundHandlers() {
	s.inboundMu.Lock()
	s.inboundClosing = true
	sessions := s.inboundSessions
	s.inboundSessions = nil
	s.inboundMu.Unlock()

	for session := range sessions {
		session.cancelRPCs()
	}
	s.skillsQueue.stop()
	s.inboundHandlers.Wait()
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
	ordered := sessionMessageNeedsOrder(raw)
	serial := sessionMessageSerializes(raw)
	session.mu.Lock()
	if session.closed || session.rpcCtx.Err() != nil {
		session.mu.Unlock()
		return
	}
	// Never queue a registration behind its own first binary chunk. Admit
	// it inline or reject it explicitly before reading the next frame.
	if !serial && session.trySlotLocked() {
		if !ordered {
			session.startHandlerLocked(raw)
			session.mu.Unlock()
			return
		}
		session.mu.Unlock()
		defer session.server.inboundHandlers.Done()
		defer session.handlerFinished()
		session.handle(session.rpcCtx, raw)
		return
	}
	if ordered || len(session.queue)+session.pendingSkills >= inboundPendingLimit || session.queuedBytes+len(raw) > inboundPendingByteLimit {
		session.mu.Unlock()
		session.rejectOverflow(raw)
		return
	}
	session.queuedBytes += len(raw)
	if !serial {
		session.queue = append(session.queue, raw)
		session.mu.Unlock()
		return
	}
	session.pendingSkills++
	session.mu.Unlock()

	// Enqueue on the read loop to preserve arrival order across Skills mutations.
	if !session.server.skillsQueue.enqueueFor(session.connectionCtx, func() { session.runSkills(raw) }) {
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

func (session *inboundSession) runSkills(raw json.RawMessage) {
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
	session.queuedBytes -= len(raw)
	session.active++
	session.mu.Unlock()
	defer session.handlerFinished()
	session.handle(session.connectionCtx, raw)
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

func (session *inboundSession) startHandlerLocked(raw json.RawMessage) {
	go func() {
		defer session.server.inboundHandlers.Done()
		defer session.handlerFinished()
		session.handle(session.rpcCtx, raw)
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

func (session *inboundSession) handlerFinished() {
	session.mu.Lock()
	session.active--
	<-session.slots
	if !session.closed && session.rpcCtx.Err() == nil && len(session.queue) > 0 && session.trySlotLocked() {
		raw := session.queue[0]
		session.queue[0] = nil
		session.queue = session.queue[1:]
		session.queuedBytes -= len(raw)
		session.startHandlerLocked(raw)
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
	if json.Unmarshal(raw, &base) != nil || base.RequestID == "" {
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
