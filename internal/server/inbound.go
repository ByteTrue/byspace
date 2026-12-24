package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// Per-connection inbound admission.
//
// Session RPCs are dispatched asynchronously (see docs/architecture.md), but a connection still owns
// the work it admitted. The connection gets one inboundSession:
//   - at most inboundHandlerConcurrency handlers execute at once;
//   - up to inboundPendingLimit further messages wait in a bounded FIFO queue;
//   - overflow is rejected with rpc_error instead of spawning an unbounded goroutine or blocking
//     the socket's read loop;
//   - disconnect and Server.Close cancel the session context, discard queued work and wait for
//     executing handlers to stop.
//
// The session context is the handler context (without context.WithoutCancel): ownership follows
// the connection, so a stalled RPC cannot outlive the socket or shutdown that started it.
const (
	inboundHandlerConcurrency = 8
	inboundPendingLimit       = 32
	inboundPendingByteLimit   = 8 << 20
)

type inboundJob struct {
	raw  json.RawMessage
	size int
}

type inboundSession struct {
	server *Server
	sink   frameSink
	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	closed      bool
	running     int
	queue       []inboundJob
	queuedBytes int
	wg          sync.WaitGroup
}

// openInboundSession creates and registers the inbound owner for one physical or virtual
// connection. It returns nil once Server.Close has begun; callers close the sink with the existing
// shutdown code instead of admitting work.
func (s *Server) openInboundSession(parent context.Context, sink frameSink) *inboundSession {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	session := &inboundSession{server: s, sink: sink, ctx: ctx, cancel: cancel}

	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.inboundClosing {
		cancel()
		return nil
	}
	if s.inboundSessions == nil {
		s.inboundSessions = make(map[*inboundSession]struct{})
	}
	s.inboundSessions[session] = struct{}{}
	return session
}

// beginInboundHandler reserves one handler slot on the server's shutdown WaitGroup. The Add and the
// closing check happen under inboundMu, so it can never race the Wait in shutdownInboundHandlers.
func (s *Server) beginInboundHandler() bool {
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.inboundClosing {
		return false
	}
	s.inboundHandlers.Add(1)
	return true
}

func (s *Server) removeInboundSession(session *inboundSession) {
	s.inboundMu.Lock()
	delete(s.inboundSessions, session)
	s.inboundMu.Unlock()
}

// shutdownInboundHandlers rejects new inbound work, cancels every live connection's handlers and
// waits until all accepted handlers have returned. Queued messages are discarded by each session's
// cancel.
func (s *Server) shutdownInboundHandlers() {
	s.inboundMu.Lock()
	s.inboundClosing = true
	sessions := make([]*inboundSession, 0, len(s.inboundSessions))
	for session := range s.inboundSessions {
		sessions = append(sessions, session)
	}
	s.inboundMu.Unlock()

	for _, session := range sessions {
		session.cancelSession()
	}
	s.inboundHandlers.Wait()
}

// cancelSession stops accepting work, cancels the handler context, discards queued messages and
// unregisters the session. It is safe to call repeatedly or concurrently.
func (session *inboundSession) cancelSession() {
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		return
	}
	session.closed = true
	session.queue = nil
	session.queuedBytes = 0
	session.mu.Unlock()
	session.cancel()
	session.server.removeInboundSession(session)
}

func (session *inboundSession) wait() {
	session.wg.Wait()
}

// submit queues one ordinary async session message. It never blocks the caller: once both the
// concurrency limit and the pending queue are full the message is rejected explicitly.
func (session *inboundSession) submit(raw json.RawMessage) {
	session.mu.Lock()
	if session.closed || session.ctx.Err() != nil {
		session.mu.Unlock()
		return
	}
	if session.running < inboundHandlerConcurrency {
		session.startHandlerLocked(inboundJob{raw: raw, size: len(raw)})
		session.mu.Unlock()
		return
	}
	if len(session.queue) < inboundPendingLimit && session.queuedBytes+len(raw) <= inboundPendingByteLimit {
		session.queue = append(session.queue, inboundJob{raw: raw, size: len(raw)})
		session.queuedBytes += len(raw)
		session.mu.Unlock()
		return
	}
	session.mu.Unlock()
	session.rejectOverflow(raw)
}

// startHandlerLocked launches one handler. The caller holds session.mu.
func (session *inboundSession) startHandlerLocked(job inboundJob) bool {
	if session.closed || session.ctx.Err() != nil || !session.server.beginInboundHandler() {
		return false
	}
	session.running++
	session.wg.Add(1)
	go session.run(job)
	return true
}

func (session *inboundSession) run(job inboundJob) {
	defer session.server.inboundHandlers.Done()
	defer session.wg.Done()
	defer session.handlerFinished()
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Fprintf(os.Stderr, "session handler panicked: %v\n%s\n", recovered, debug.Stack())
		}
	}()
	session.server.handleSessionMessage(session.ctx, session.sink, job.raw)
}

func (session *inboundSession) handlerFinished() {
	session.mu.Lock()
	defer session.mu.Unlock()
	session.running--
	for !session.closed && session.ctx.Err() == nil && session.running < inboundHandlerConcurrency && len(session.queue) > 0 {
		job := session.queue[0]
		session.queue = session.queue[1:]
		session.queuedBytes -= job.size
		if session.startHandlerLocked(job) {
			continue
		}
		// Server shutdown began between queueing and starting the next job: leave the rest for
		// cancelSession to discard.
		break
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
	ctx, cancel := context.WithTimeout(session.ctx, 2*time.Second)
	defer cancel()
	_ = session.server.sendSessionMsg(ctx, session.sink, "rpc_error", map[string]any{
		"requestId":   base.RequestID,
		"requestType": base.Type,
		"error":       "Too many in-flight requests on this connection",
		"code":        "resource_limit",
	})
}
