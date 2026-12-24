package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Each physical or virtual connection has a fixed number of async RPC slots.
// Ordinary RPCs and the global Skills FIFO share its pending count and byte budget.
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
	connection context.Context
	disconnect context.CancelFunc
	ctx        context.Context
	cancel     context.CancelFunc

	mu            sync.Mutex
	closed        bool
	running       int
	queue         []json.RawMessage
	pendingSkills int
	queuedBytes   int
	wg            sync.WaitGroup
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
		server: s, sink: sink, connection: connection, disconnect: disconnect, ctx: ctx, cancel: cancel,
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
		session.cancel()
	}
	s.skillsQueue.stop()
	s.inboundHandlers.Wait()
}

func (session *inboundSession) cancelSession() {
	session.mu.Lock()
	session.closed = true
	session.queue = nil
	hasSkills := session.pendingSkills > 0
	session.mu.Unlock()
	session.disconnect()
	if hasSkills {
		session.server.skillsQueue.discardCanceled()
	}
	session.server.inboundMu.Lock()
	delete(session.server.inboundSessions, session)
	session.server.inboundMu.Unlock()
}

func (session *inboundSession) wait() {
	session.wg.Wait()
}

func (session *inboundSession) dispatch(raw json.RawMessage) {
	// Registration must finish before the next frame (e.g. the first upload chunk).
	if sessionMessageNeedsOrder(raw) {
		if session.ctx.Err() == nil && session.server.beginInboundHandler() {
			defer session.server.inboundHandlers.Done()
			session.handle(session.ctx, raw)
		}
		return
	}
	serial := sessionMessageSerializes(raw)
	session.mu.Lock()
	if session.closed || session.ctx.Err() != nil {
		session.mu.Unlock()
		return
	}
	if !serial && session.running < inboundHandlerConcurrency {
		session.startHandlerLocked(raw)
		session.mu.Unlock()
		return
	}
	if len(session.queue)+session.pendingSkills >= inboundPendingLimit || session.queuedBytes+len(raw) > inboundPendingByteLimit {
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
	if !session.server.skillsQueue.enqueueFor(session.connection, func() { session.runSkills(raw) }) {
		session.mu.Lock()
		session.pendingSkills--
		session.queuedBytes -= len(raw)
		session.mu.Unlock()
		if session.connection.Err() == nil {
			_ = session.sink.Close(wsCloseServerShutdown, "Server shutting down")
		}
	}
}

func (session *inboundSession) runSkills(raw json.RawMessage) {
	session.mu.Lock()
	session.pendingSkills--
	session.queuedBytes -= len(raw)
	if session.closed || session.connection.Err() != nil {
		session.mu.Unlock()
		return
	}
	session.wg.Add(1)
	session.mu.Unlock()
	defer session.wg.Done()
	session.handle(session.connection, raw)
}

func (session *inboundSession) startHandlerLocked(raw json.RawMessage) {
	if !session.server.beginInboundHandler() {
		return
	}
	session.running++
	session.wg.Add(1)
	go func() {
		defer session.server.inboundHandlers.Done()
		defer session.wg.Done()
		defer session.handlerFinished()
		session.handle(session.ctx, raw)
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
	defer session.mu.Unlock()
	session.running--
	if session.closed || session.ctx.Err() != nil || len(session.queue) == 0 {
		return
	}
	raw := session.queue[0]
	session.queue[0] = nil
	session.queue = session.queue[1:]
	session.queuedBytes -= len(raw)
	session.startHandlerLocked(raw)
}

func (session *inboundSession) rejectOverflow(raw json.RawMessage) {
	var base struct {
		Type      string `json:"type"`
		RequestID string `json:"requestId"`
	}
	if json.Unmarshal(raw, &base) != nil || base.RequestID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(session.ctx, 2*time.Second)
	defer cancel()
	_ = session.server.sendSessionMsg(ctx, session.sink, "rpc_error", map[string]any{
		"requestId":   base.RequestID,
		"requestType": base.Type,
		"error":       "Too many in-flight requests on this connection",
		"code":        "resource_limit",
	})
}
