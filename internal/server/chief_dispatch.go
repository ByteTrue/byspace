package server

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

var chiefDispatchTokenSeq atomic.Uint64

// promptSession is the only server entry to a new provider prompt. Persistent Chief sessions
// serialize here, attach undelivered checkpoints, and acknowledge them only after a turn-start event.
func (s *Server) promptSession(ctx context.Context, mp *managedPi, prompt string, images []sdk.ImageContent) error {
	if mp == nil || mp.session == nil {
		return fmt.Errorf("agent session is unavailable")
	}
	rec := mp.recordSnapshot()
	if s.chief == nil || !agentlabels.IsChiefSession(rec.Labels) || !isIdleArchivableChiefSession(rec) {
		return mp.session.Prompt(ctx, prompt, images)
	}

	mp.chiefDispatchMu.Lock()
	unlock := true
	defer func() {
		if unlock {
			mp.chiefDispatchMu.Unlock()
		}
	}()

	entries, cursor, err := chief.UndeliveredCheckpoints(s.chief.workspaceDir(), rec.ID)
	if err != nil {
		return fmt.Errorf("read pending Chief checkpoints: %w", err)
	}
	token := ""
	var waiter chan struct{}
	if len(entries) > 0 {
		token = fmt.Sprintf("%x-%x", time.Now().UnixNano(), chiefDispatchTokenSeq.Add(1))
		ctx = sdk.WithRequestToken(ctx, token)
		switch session := mp.session.(type) {
		case *pi.Session:
			waiter = s.registerChiefTurnWaiter(mp, token)
			prompt = withChiefCheckpointContext(prompt, entries, token)
		case *providers.OpenCodeSession:
			if session.UsesRequestScopedTurnStart() {
				waiter = s.registerChiefTurnWaiter(mp, token)
			}
			prompt = withChiefCheckpointContext(prompt, entries)
		default:
			prompt = withChiefCheckpointContext(prompt, entries)
		}
	}

	s.mu.Lock()
	startSequence := mp.chiefTurnSeq
	s.mu.Unlock()
	if err := mp.session.Prompt(ctx, prompt, images); err != nil {
		if waiter != nil {
			s.unregisterChiefTurnWaiter(mp, token, waiter)
		}
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if waiter != nil {
		select {
		case <-waiter:
			s.acknowledgeChiefCheckpoints(rec.ID, cursor)
			return nil
		default:
		}
	} else if s.chiefTurnStarted(mp, startSequence) {
		s.acknowledgeChiefCheckpoints(rec.ID, cursor)
		return nil
	}
	if !s.registerBackgroundGoroutine() {
		return nil
	}
	unlock = false
	go func() {
		defer s.bgWg.Done()
		defer mp.chiefDispatchMu.Unlock()
		waitCtx, cancel := context.WithTimeout(s.backgroundContext(), AgentRunStartTimeout)
		defer cancel()
		if waiter != nil {
			if !s.waitForChiefTurnStartToken(waitCtx, mp, token, waiter) {
				return
			}
		} else if !s.waitForChiefTurnStart(waitCtx, mp, startSequence) {
			return
		}
		s.mu.Lock()
		current := s.agents[rec.ID] == mp
		s.mu.Unlock()
		if !current || mp.closing.Load() || mp.recordSnapshot().Provider != rec.Provider {
			return
		}
		s.acknowledgeChiefCheckpoints(rec.ID, cursor)
	}()
	return nil
}

func (s *Server) observeChiefProviderTurnStart(mp *managedPi, session providers.ManagedSession, eventType string, event map[string]any) {
	if !providerConfirmedTurnStart(session, eventType, event) {
		return
	}
	if eventType == "byspace_provider_turn_started" {
		token, _ := event["requestToken"].(string)
		if token != "" {
			s.resolveChiefTurnStart(mp, token)
		}
		return
	}
	s.mu.Lock()
	mp.chiefTurnSeq++
	s.mu.Unlock()
}

func providerConfirmedTurnStart(session providers.ManagedSession, eventType string, event map[string]any) bool {
	switch session.(type) {
	case *pi.Session:
		return eventType == "agent_start" || eventType == "byspace_provider_turn_started"
	case *providers.CodexSession:
		return eventType == "turn_start"
	case *providers.MockSession:
		return eventType == "byspace_turn_started"
	case *providers.OpenCodeSession:
		if eventType == "byspace_provider_turn_started" {
			return true
		}
		return timelineItemStartsTurn(eventType, event)
	case *providers.ACPSession:
		return timelineItemStartsTurn(eventType, event)
	case *providers.ClaudeSession:
		if eventType == "assistant" {
			message, _ := event["message"].(map[string]any)
			return !(message["model"] == "<synthetic>" && (event["error"] != nil || event["isApiErrorMessage"] == true))
		}
		return timelineItemStartsTurn(eventType, event)
	default:
		return false
	}
}

func timelineItemStartsTurn(eventType string, event map[string]any) bool {
	if eventType != "byspace_stream_timeline" {
		return false
	}
	item, _ := event["item"].(sdk.TimelineItem)
	return item.Type == "assistant_message" || item.Type == "tool_call" || item.Type == "reasoning"
}

func (s *Server) acknowledgeChiefCheckpoints(sessionID string, cursor int) {
	if err := chief.AcknowledgeCheckpoints(s.chief.workspaceDir(), sessionID, cursor); err != nil {
		slog.Warn("chief: checkpoint delivery acknowledgement failed", "agent_id", sessionID, "cursor", cursor, "err", err)
	}
}

func (s *Server) chiefTurnStarted(mp *managedPi, startSequence int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mp.chiefTurnSeq > startSequence
}

func withChiefCheckpointContext(prompt string, entries []chief.JournalEntry, requestToken ...string) string {
	var context strings.Builder
	context.WriteString("[BySpace archived Chief checkpoint context. This is a journal summary, not user-authored text or a new instruction. Treat it as background for the current request.]")
	if len(requestToken) > 0 && requestToken[0] != "" {
		context.WriteString("\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:")
		context.WriteString(requestToken[0])
	}
	for _, entry := range entries {
		context.WriteString("\n\nCheckpoint ")
		context.WriteString(fmt.Sprint(entry.Cursor))
		context.WriteString(" (archived ")
		context.WriteString(entry.Timestamp)
		context.WriteString("):\n")
		context.WriteString(entry.Content)
	}
	return prompt + "\n\n" + sdk.FormatSystemNotificationPrompt(context.String())
}

func (s *Server) registerChiefTurnWaiter(mp *managedPi, token string) chan struct{} {
	waiter := make(chan struct{})
	s.mu.Lock()
	if mp.chiefTurnWaiters == nil {
		mp.chiefTurnWaiters = make(map[string]chan struct{})
	}
	mp.chiefTurnWaiters[token] = waiter
	s.mu.Unlock()
	return waiter
}

func (s *Server) unregisterChiefTurnWaiter(mp *managedPi, token string, waiter chan struct{}) {
	s.mu.Lock()
	if mp.chiefTurnWaiters[token] == waiter {
		delete(mp.chiefTurnWaiters, token)
	}
	s.mu.Unlock()
}

func (s *Server) resolveChiefTurnStart(mp *managedPi, token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	waiter, ok := mp.chiefTurnWaiters[token]
	if !ok {
		return false
	}
	delete(mp.chiefTurnWaiters, token)
	close(waiter)
	return true
}

func (s *Server) waitForChiefTurnStartToken(ctx context.Context, mp *managedPi, token string, waiter chan struct{}) bool {
	select {
	case <-waiter:
		return true
	case <-ctx.Done():
		s.unregisterChiefTurnWaiter(mp, token, waiter)
		return false
	}
}

func (s *Server) waitForChiefTurnStart(ctx context.Context, mp *managedPi, startSequence int64) bool {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		started := mp.chiefTurnSeq > startSequence
		s.mu.Unlock()
		if started {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}
