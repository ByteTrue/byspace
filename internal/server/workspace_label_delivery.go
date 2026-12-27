package server

import (
	"context"
	"errors"
	"slices"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

// workspaceLabelQueueLimit bounds the frames waiting for one subscribed sink.
const workspaceLabelQueueLimit = 64

type workspaceLabelOutbound struct {
	frame workspaceLabelFrame
	done  chan struct{} // only correlated replies have a waiter
}

type workspaceLabelReply struct {
	direct     workspaceLabelFrame
	done       <-chan struct{}
	overflowed bool
}

type workspaceLabelSink struct {
	sink   frameSink
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	queue  []workspaceLabelOutbound
	closed bool
	// overflow records that this sink's bounded queue filled, so its writer closes the
	// connection instead of silently losing an update.
	overflow bool
}

func closeWorkspaceLabelOutbound(item workspaceLabelOutbound) {
	if item.done != nil {
		close(item.done)
	}
}

// ensureSinkLocked returns the live delivery state for sink, creating its single writer if the
// sink has no subscription yet. The writer is added to the service WaitGroup under mu so Close
// cannot race its start. Assumes mu is held.
func (l *workspaceLabelService) ensureSinkLocked(s *Server, sink frameSink, parent context.Context) *workspaceLabelSink {
	if l.sinks == nil {
		l.sinks = make(map[frameSink]*workspaceLabelSink)
	}
	if state := l.sinks[sink]; state != nil && !state.closed && state.ctx.Err() == nil {
		return state
	} else if state != nil {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	ctx, cancel := context.WithCancel(parent)
	state := &workspaceLabelSink{
		sink:   sink,
		ctx:    ctx,
		cancel: cancel,
		wake:   make(chan struct{}, 1),
	}
	l.sinks[sink] = state
	l.wg.Add(1)
	go s.runWorkspaceLabelWriter(state)
	return state
}

// queueLabelSubscriptionLocked registers the writer and its opening frame together.
// Cleanup drops the connection under s.mu before detaching its writer under mu.
// With mu held here, it either finds this writer or registration sees a dead sink.
func (s *Server) queueLabelSubscriptionLocked(ctx context.Context, sink frameSink, frame labelListFrame) workspaceLabelReply {
	labels := &s.workspaceLabels
	if labels.closed || ctx.Err() != nil || !s.addLabelSubscriber(sink) {
		return workspaceLabelReply{}
	}
	state := labels.ensureSinkLocked(s, sink, ctx)
	// A replacement snapshot supersedes queued live updates, never replies.
	state.queue = slices.DeleteFunc(state.queue, func(item workspaceLabelOutbound) bool { return item.done == nil })
	return labels.enqueueReplyLocked(sink, frame)
}

// enqueueLocked appends one frame for a sink or, when its bounded queue is full, cancels that
// subscription and marks it for connection close so the loss is observable and recoverable via a
// fresh list cursor. Assumes mu is held.
func (l *workspaceLabelService) enqueueLocked(state *workspaceLabelSink, item workspaceLabelOutbound) (overflowed bool) {
	if l.closed || state.closed || state.ctx.Err() != nil {
		closeWorkspaceLabelOutbound(item)
		return false
	}
	if len(state.queue) >= workspaceLabelQueueLimit {
		closeWorkspaceLabelOutbound(item)
		state.closed = true
		state.overflow = true
		state.cancel()
		if l.sinks[state.sink] == state {
			delete(l.sinks, state.sink)
		}
		return true
	}
	state.queue = append(state.queue, item)
	select {
	case state.wake <- struct{}{}:
	default:
	}
	return false
}

type workspaceLabelDelivery struct {
	sink     frameSink
	overflow bool
}

// activeLabelSubscribers snapshots the connected sinks that own a live label stream.
func (s *Server) activeLabelSubscribers() []frameSink {
	s.mu.Lock()
	defer s.mu.Unlock()
	sinks := make([]frameSink, 0, len(s.labelSubscribers))
	for sink := range s.labelSubscribers {
		if s.connections[sink] {
			sinks = append(sinks, sink)
		}
	}
	return sinks
}

// hasSink reports whether a sink has ever owned a delivery writer on this connection.
func (l *workspaceLabelService) hasSink(sink frameSink) bool {
	if sink == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sinks[sink] != nil
}

// detachSink cancels and removes a sink's label delivery state when its connection ends.
func (l *workspaceLabelService) detachSink(sink frameSink) {
	if sink == nil {
		return
	}
	l.mu.Lock()
	if state := l.sinks[sink]; state != nil {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	l.mu.Unlock()
}

// close rejects new label operations, stops all label delivery writers and waits for them to
// exit. It is safe to call once during server shutdown.
func (l *workspaceLabelService) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		l.wg.Wait()
		return
	}
	l.closed = true
	for sink, state := range l.sinks {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	l.mu.Unlock()
	l.wg.Wait()
}

// runWorkspaceLabelWriter drains one sink's queue in order. It is the only writer of label frames
// to that sink, so a list response queued by the label owner cannot be overtaken by updates that
// follow it.
func (s *Server) runWorkspaceLabelWriter(state *workspaceLabelSink) {
	labels := &s.workspaceLabels
	defer labels.wg.Done()
	defer func() {
		labels.mu.Lock()
		overflow := state.overflow
		labels.mu.Unlock()
		if overflow {
			_ = state.sink.Close(websocket.StatusTryAgainLater, "Label subscription fell behind")
		}
	}()
	for {
		labels.mu.Lock()
		if state.closed || labels.closed || state.ctx.Err() != nil {
			state.closed = true
			state.cancel()
			if labels.sinks[state.sink] == state {
				delete(labels.sinks, state.sink)
			}
			queued := state.queue
			state.queue = nil
			labels.mu.Unlock()
			for _, item := range queued {
				closeWorkspaceLabelOutbound(item)
			}
			return
		}
		if len(state.queue) == 0 {
			labels.mu.Unlock()
			select {
			case <-state.wake:
			case <-state.ctx.Done():
			}
			continue
		}
		item := state.queue[0]
		state.queue[0] = workspaceLabelOutbound{}
		state.queue = state.queue[1:]
		labels.mu.Unlock()

		err := item.frame.sendLabelFrame(state.ctx, s, state.sink)
		closeWorkspaceLabelOutbound(item)
		if err != nil {
			labels.mu.Lock()
			state.closed = true
			state.cancel()
			if labels.sinks[state.sink] == state {
				delete(labels.sinks, state.sink)
			}
			queued := state.queue
			state.queue = nil
			labels.mu.Unlock()
			for _, queuedItem := range queued {
				closeWorkspaceLabelOutbound(queuedItem)
			}
			return
		}
	}
}

func (s *Server) flushWorkspaceLabelDeliveries(deliveries []workspaceLabelDelivery) {
	for _, delivery := range deliveries {
		if delivery.overflow {
			s.removeLabelSubscriber(delivery.sink)
		}
	}
}

// pushLabelUpdate appends exactly the revision committed with the label to the journal and queues
// its live frame for subscribed sessions only. The caller is the label operation owner, not a
// state-lock holder; the returned deliveries must be settled after the state lock is released.
func (s *Server) pushLabelUpdate(revision store.LabelRevision, previousName string, label store.LabelDefinition, kind string) []workspaceLabelDelivery {
	change := workspaceLabelChange{kind: kind}
	if kind == "remove" {
		change.name = previousName
	} else {
		change.label = label
		if previousName != label.Name {
			change.previousName = previousName
		}
	}
	entry := workspaceLabelJournalEntry{generation: revision.Generation, seq: revision.Seq, change: change}
	active := s.activeLabelSubscribers()
	labels := &s.workspaceLabels
	labels.mu.Lock()
	labels.recordLocked(entry)
	deliveries := make([]workspaceLabelDelivery, 0, len(active))
	for _, sink := range active {
		state := labels.sinks[sink]
		if state == nil || state.closed {
			continue
		}
		overflowed := labels.enqueueLocked(state, workspaceLabelOutbound{frame: entry})
		if overflowed {
			deliveries = append(deliveries, workspaceLabelDelivery{sink: sink, overflow: true})
		}
	}
	labels.mu.Unlock()
	return deliveries
}

// broadcastWorkspaceRecords emits a workspace upsert for each record a label change rewrote, as
// Node's registry publishes every workspace a label mutation committed.
func (s *Server) broadcastWorkspaceRecords(records []store.WorkspaceRecord) {
	for _, workspace := range records {
		if prj, ok := s.projectForWorkspace(workspace.ProjectID); ok {
			s.broadcastWorkspaceUpsert(workspace, prj)
		}
	}
}

// enqueueReplyLocked appends a correlated reply to sink's live label writer or reports it
// unqueued so the caller can write directly. Assumes l.mu is held.
func (l *workspaceLabelService) enqueueReplyLocked(sink frameSink, frame workspaceLabelFrame) workspaceLabelReply {
	state := l.sinks[sink]
	if state == nil || state.closed || l.closed || state.ctx.Err() != nil {
		return workspaceLabelReply{direct: frame}
	}
	done := make(chan struct{})
	overflowed := l.enqueueLocked(state, workspaceLabelOutbound{frame: frame, done: done})
	return workspaceLabelReply{done: done, overflowed: overflowed}
}

// The caller is the label operation owner. A mutation's live update may already have overflowed
// the requesting sink. Never bypass the canceled writer with a direct reply.
func (l *workspaceLabelService) queueLabelReply(sink frameSink, frame workspaceLabelFrame, deliveries ...workspaceLabelDelivery) workspaceLabelReply {
	for _, delivery := range deliveries {
		if delivery.overflow && delivery.sink == sink {
			return workspaceLabelReply{overflowed: true}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.enqueueReplyLocked(sink, frame)
}

// Delivery happens outside the operation owner's execution and the state lock. Only an
// unsubscribed sink with no writer can send directly, using exactly the same frame as a queued reply.
func (s *Server) deliverLabelReply(ctx context.Context, sink frameSink, reply workspaceLabelReply) {
	if reply.overflowed {
		s.removeLabelSubscriber(sink)
		return
	}
	if reply.direct != nil {
		s.mu.Lock()
		connected := s.connections[sink]
		s.mu.Unlock()
		if connected && ctx.Err() == nil {
			_ = reply.direct.sendLabelFrame(ctx, s, sink)
		}
		return
	}
	if reply.done == nil {
		// Subscription lost the race to shutdown or disconnect.
		return
	}
	select {
	case <-reply.done:
	case <-ctx.Done():
	}
}

// queueLabelError builds the rpc_error a refused label request returns, queued at the operation's
// position. The caller is the label operation owner and holds no state lock.
func (s *Server) queueLabelError(sink frameSink, requestID, requestType string, err error) workspaceLabelReply {
	code := "workspace_label_failed"
	var labelErr *store.LabelError
	if errors.As(err, &labelErr) {
		code = labelErr.Code
	}
	return s.workspaceLabels.queueLabelReply(sink, labelErrorFrame{
		requestID: requestID, requestType: requestType, code: code, message: err.Error(),
	})
}

// addLabelSubscriber records that a sink owns a live label stream. Only subscribed sessions
// receive `workspace.label.update` frames, and the connection cleanup drops the entry.
func (s *Server) addLabelSubscriber(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connections[sink] {
		return false
	}
	if s.labelSubscribers == nil {
		s.labelSubscribers = make(map[frameSink]bool)
	}
	s.labelSubscribers[sink] = true
	return true
}

// hasLabelSubscriber reports whether sink currently owns a live label stream.
func (s *Server) hasLabelSubscriber(sink frameSink) bool {
	if sink == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.labelSubscribers[sink]
}

// removeLabelSubscriber drops a sink when its connection ends.
func (s *Server) removeLabelSubscriber(sink frameSink) {
	s.mu.Lock()
	delete(s.labelSubscribers, sink)
	s.mu.Unlock()
}

// labelSubscriberCount reports how many clients hold a current label cursor.
func (s *Server) labelSubscriberCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.labelSubscribers)
}
