package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

func rewindView(r *store.RewindAttempt) any {
	if r == nil {
		return nil
	}
	return map[string]any{"attemptId": r.ID, "serverId": r.Host, "session": r.Owner, "conversation": r.Conversation, "files": r.Files, "saved": r.Saved}
}

func rewindDigest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func rewindOwner(rec store.AgentRecord) string {
	var handle any
	if rec.Persistence != nil {
		handle = rec.Persistence.NativeHandle
	}
	var segment *store.ProviderHistory
	if rec.ProviderHistory != nil {
		frozen := *rec.ProviderHistory
		frozen.Snapshot = nil
		segment = &frozen
	}
	return rewindDigest([]any{rec.ID, rec.CreatedAt, rec.WorkspaceID, rec.Cwd, rec.Provider, handoffPersistenceID(rec), handle, segment})
}

type rewindOperation struct {
	s       *Server
	mp      *managedAgent
	result  store.RewindAttempt
	allowed func() bool
	started bool
}

func (op *rewindOperation) begin(retained []sdk.TimelineEntry) error {
	if op == nil {
		return nil
	}
	if !op.allowed() {
		return errors.New("rewind access changed")
	}
	if len(retained) > 0 {
		op.result.Prefix = rewindPrefix(retained)
	}
	if err := op.save(); err != nil {
		return err
	}
	op.started = true
	if !op.allowed() {
		return sdk.RewindRefused{Err: errors.New("rewind access changed")}
	}
	return nil
}

func rewindPrefix(rows []sdk.TimelineEntry) string {
	// A single matching ID is not evidence that the rest of the retained
	// conversation, including its attachments, belongs to this rewind.
	items := make([]sdk.TimelineItem, 0, len(rows))
	identified := false
	for _, r := range rows {
		if r.Item.Type == "user_message" {
			if r.Item.MessageID == "" {
				return ""
			}
			identified = true
		}
		items = append(items, r.Item)
	}
	if !identified {
		return ""
	}
	return rewindDigest(items)
}

func (op *rewindOperation) save() error {
	owner := op.mp.recordSnapshot()
	op.result.Owner = rewindOwner(owner)
	if op.result.Owner == "" {
		return errRewindChanged
	}
	r := op.result
	at := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := op.s.projectSessionUpdate(op.mp, owner, func(rec *store.AgentRecord) {
		rec.Rewind = &r
		rec.UpdatedAt = laterRFC3339(rec.UpdatedAt, at)
	})
	return err
}

func (op *rewindOperation) applied(combined bool) {
	if op == nil {
		return
	}
	op.result.Conversation = "applied"
	if combined {
		op.result.Files = "applied"
	}
}

func (op *rewindOperation) beforeFiles() error {
	op.result.Saved = true
	if !op.allowed() {
		return errors.New("rewind access changed")
	}
	op.result.Files = "unknown"
	if err := op.save(); err != nil {
		return err
	}
	if !op.allowed() {
		return errors.New("rewind access changed")
	}
	return nil
}

func (s *Server) rewindAccess(ctx context.Context, sink frameSink, rec store.AgentRecord, kind string) bool {
	session := s.requestSessionContext(ctx, sink)
	if ctx.Err() != nil || !s.accessCurrent(session) || !session.Principal().Authorization().AllowsInbound(kind) {
		return false
	}
	checker := s.newScopeChecker(session.Principal().Scope())
	return checker == nil || checker.allowsAgentRecord(rec)
}

func (s *Server) runRewind(ctx context.Context, sink frameSink, mp *managedAgent, requestID, target, mode string) (any, error) {
	id := mp.recordSnapshot().ID
	defer s.beginLifecycleMutation(id)()
	s.mu.Lock()
	busy := s.closing || s.agents[id] != mp || mp.closing.Load() || mp.admittedPrompts != 0 || mp.settlingTurns != 0 || mp.transition.Load() != nil
	s.mu.Unlock()
	if busy || requestID == "" {
		return nil, errors.New("rewind requires an available session and request ID")
	}
	rec := mp.recordSnapshot()
	if rec.Rewind != nil {
		return rewindView(rec.Rewind), store.ErrRewindPending
	}
	token := rewindDigest(requestID)
	if slices.Contains(rec.RewindReceipts, token) {
		return nil, errors.New("rewind already reconciled")
	}
	op := &rewindOperation{s: s, mp: mp, allowed: func() bool { return s.rewindAccess(ctx, sink, mp.recordSnapshot(), "agent.rewind.request") },
		result: store.RewindAttempt{ID: newMessageID(), Host: s.serverID, Request: token, Runtime: mp.runtimeID, Conversation: "unchanged", Files: "unchanged"}}
	if mode != "files" {
		op.result.Conversation = "unknown"
	}
	if mode != "conversation" {
		op.result.Files = "unknown"
	}
	err := s.applyRewind(ctx, mp, target, mode, op)
	if !op.started {
		return nil, err
	}
	var refused sdk.RewindRefused
	if errors.As(err, &refused) && op.result.Conversation != "applied" {
		// A provider preflight refusal left both parts untouched. The
		// lifecycle gate is still held, so no other attempt can own this slot.
		_, clearErr := s.projectSessionUpdate(mp, rec, func(current *store.AgentRecord) {
			current.Rewind = nil
			current.UpdatedAt = laterRFC3339(current.UpdatedAt, time.Now().UTC().Format(time.RFC3339Nano))
		})
		final := mp.recordSnapshot()
		s.broadcastAgentUpdate(final)
		return rewindView(final.Rewind), errors.Join(err, clearErr)
	}
	if err == nil {
		op.result.Saved = true
		if mode != "conversation" {
			op.result.Files = "applied"
		}
	}
	if holdErr := s.pauseRewindQueue(id); holdErr != nil {
		err = errors.Join(err, holdErr)
	}
	if saveErr := op.save(); saveErr != nil {
		err = errors.Join(err, saveErr)
	}
	final := mp.recordSnapshot()
	s.broadcastAgentUpdate(final)
	return rewindView(final.Rewind), err
}

func (s *Server) pauseRewindQueue(id string) error {
	q, err := s.store.ReadAgentQueue(id)
	if err != nil || len(q.Items) == 0 || q.Hold != 0 {
		return err
	}
	return s.store.HoldAgentQueue(id)
}

func (s *Server) handleResolveRewind(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.AgentRewindResolveRequestMessage]("agent.rewind.resolve.request", raw)
	if err == nil {
		err = s.resolveRewind(ctx, sink, req)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.rewind.resolve.response", map[string]any{
		"requestId": req.RequestId,
		"agentId":   req.AgentId,
		"accepted":  err == nil,
		"error":     errorText(err),
		"notice":    nil,
	})
}

var errRewindChanged = errors.New("rewind or session changed; review the current Agent")
var errRewindUnknown = errors.New("the provider has not confirmed the rewind; prompts remain blocked")

func (s *Server) resolveRewind(ctx context.Context, sink frameSink, req protocoldto.AgentRewindResolveRequestMessage) error {
	id := req.AgentId
	if req.ServerId != s.serverID || req.AttemptId == "" || req.Session == "" {
		return errRewindChanged
	}
	defer s.beginLifecycleMutation(id)()
	s.mu.Lock()
	mp := s.agents[id]
	busy := s.closing || s.agentLoads[id] != nil || mp != nil && (mp.closing.Load() || mp.admittedPrompts != 0 || mp.transition.Load() != nil)
	s.mu.Unlock()
	if busy {
		return errRewindChanged
	}
	rec, err := s.store.GetAgent(id)
	if err != nil || rec == nil || rec.ArchivedAt != nil || rec.Rewind == nil {
		return errRewindChanged
	}
	r := *rec.Rewind
	if r.Host != s.serverID || r.ID != req.AttemptId || r.Owner != req.Session || rewindOwner(*rec) != r.Owner {
		return errRewindChanged
	}
	allowed := func() bool { return s.rewindAccess(ctx, sink, *rec, "agent.rewind.resolve.request") }
	if !allowed() {
		return errRewindChanged
	}
	if r.Files == "unknown" || (r.Saved && r.Conversation == "unknown") {
		return errRewindUnknown
	}
	// Only inspect existing state. Never call a rewind or submit a prompt to
	// discover whether the previous request reached the provider.
	if !r.Saved {
		if mp == nil {
			rows, readable := s.historyOnDisk(*rec)
			if !readable || r.Prefix == "" || rewindPrefix(rows) != r.Prefix {
				return errRewindUnknown
			}
		} else {
			if !sameSessionOwner(rec, mp.recordSnapshot()) {
				return errRewindChanged
			}
			live := r.Runtime != "" && mp.runtimeID == r.Runtime && r.Conversation == "applied"
			// A cached or optimistic timeline in the original runtime is not a
			// provider read. A new runtime must have resumed the owned session.
			if !live && (mp.runtimeID == r.Runtime || rec.Persistence == nil || r.Prefix == "" || rewindPrefix(mp.session.Timeline()) != r.Prefix) {
				return errRewindUnknown
			}
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			state, readErr := mp.session.GetState(readCtx)
			cancel()
			if readErr != nil || state == nil || (state.SessionID == "" && state.SessionFile == "") {
				return errRewindUnknown
			}
			if !allowed() {
				return errRewindChanged
			}
			if !live && state.SessionID != rec.Persistence.SessionID {
				return errRewindChanged
			}
			if err = s.persistSessionState(mp, state); err != nil {
				return errRewindUnknown
			}
		}
	}
	// A crash between writing the guard and pausing a queue must never
	// make clearing the guard an implicit instruction to replay its head.
	if err := s.pauseRewindQueue(id); err != nil {
		return err
	}
	if mp != nil {
		mp.projectionMu.Lock()
	}
	saved, err := s.clearRewind(mp, *rec, r, allowed)
	if mp != nil {
		mp.projectionMu.Unlock()
	}
	if err != nil {
		return err
	}
	// Emit the single destructive refresh after the outcome is acknowledged.
	// A disconnected client may still hold cached rows from before the rewind.
	s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{"agentId": id, "epoch": s.epoch})
	s.broadcastAgentUpdate(saved)
	return nil
}

func (s *Server) clearRewind(mp *managedAgent, rec store.AgentRecord, r store.RewindAttempt, allowed func() bool) (store.AgentRecord, error) {
	owner := rec
	if mp != nil {
		owner = mp.recordSnapshot()
	}
	if !allowed() || (!r.Saved && !sameActiveSegment(&rec, owner)) || (r.Saved && rewindOwner(owner) != r.Owner) {
		return rec, errRewindChanged
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	apply := func(current *store.AgentRecord) {
		// Invalidate any startup work queued before this rewind. A native
		// rewind can replace the conversation without changing its handle.
		current.RestartAttempt = ""
		current.Rewind = nil
		current.RewindReceipts = append(slices.Clone(current.RewindReceipts), r.Request)
		current.UpdatedAt = laterRFC3339(current.UpdatedAt, at)
	}
	saved, changed, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
		if current.Rewind == nil || *current.Rewind != r || !sameSessionOwner(current, owner) || current.CreatedAt != rec.CreatedAt || current.WorkspaceID != rec.WorkspaceID || current.Cwd != rec.Cwd {
			return false
		}
		apply(current)
		return true
	})
	if err != nil {
		return rec, err
	}
	if !changed {
		return rec, errRewindChanged
	}
	if mp != nil {
		return mp.mutateRecord(apply), nil
	}
	return *saved, nil
}
