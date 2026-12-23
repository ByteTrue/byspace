package server

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strings"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

type chiefTurnConfirmation struct {
	token  string
	turnID string
	result chan bool
}

// promptSession is the only server entry to a new provider prompt. Persistent Chief sessions
// serialize here, attach undelivered checkpoints, and acknowledge them only after a model request starts.
func (s *Server) promptSessionWithChief(ctx context.Context, mp *managedPi, prompt string, images []sdk.ImageContent) error {
	if mp == nil || mp.session == nil {
		return fmt.Errorf("agent session is unavailable")
	}
	rec := mp.recordSnapshot()
	if s.chief == nil || !agentlabels.IsChiefSession(rec.Labels) || !isIdleArchivableChiefSession(rec) {
		return mp.session.Prompt(ctx, prompt, images)
	}

	mp.chiefDispatchMu.Lock()
	entries, cursor, err := chief.UndeliveredCheckpoints(s.chief.workspaceDir(), rec.ID)
	if err != nil {
		mp.chiefDispatchMu.Unlock()
		return fmt.Errorf("read pending Chief checkpoints: %w", err)
	}
	if len(entries) == 0 {
		defer mp.chiefDispatchMu.Unlock()
		return mp.session.Prompt(ctx, prompt, images)
	}
	if piSession, ok := mp.session.(*pi.Session); ok && piPromptIsProviderCommand(prompt, nil) {
		defer mp.chiefDispatchMu.Unlock()
		return mp.session.Prompt(ctx, prompt, images)
	} else if ok && strings.HasPrefix(prompt, "/") && !strings.HasPrefix(prompt, "//") {
		commands, err := piSession.GetCommands(ctx)
		if err == nil && piPromptIsProviderCommand(prompt, commands) {
			defer mp.chiefDispatchMu.Unlock()
			return mp.session.Prompt(ctx, prompt, images)
		}
	}

	// Install the confirmation before Prompt: a fast provider can finish before

	// admission returns. A rejected Prompt still wins over any early event.
	pending := &chiefTurnConfirmation{token: rand.Text(), result: make(chan bool, 1)}
	s.mu.Lock()
	mp.chiefPending = pending
	s.mu.Unlock()
	finish := func(started bool) {
		defer mp.chiefDispatchMu.Unlock()
		s.mu.Lock()
		mp.chiefPending = nil
		current := s.agents[rec.ID] == mp
		s.mu.Unlock()
		if started && current && !mp.closing.Load() && mp.recordSnapshot().Provider == rec.Provider {
			s.acknowledgeChiefCheckpoints(rec.ID, cursor)
		}
	}
	checkpoint := chiefCheckpointContext{entries: entries}
	if _, isPi := mp.session.(*pi.Session); isPi {
		checkpoint.requestToken = pending.token
	}
	ctx = sdk.WithRequestToken(ctx, pending.token)
	if err := mp.session.Prompt(ctx, withChiefCheckpointContext(prompt, checkpoint), images); err != nil {
		finish(false)
		return err
	}
	select {
	case started := <-pending.result:
		finish(started)
		return nil
	default:
	}
	if !s.registerBackgroundGoroutine() {
		finish(false)
		return nil
	}
	go func() {
		defer s.bgWg.Done()
		waitCtx, cancel := context.WithTimeout(s.backgroundContext(), AgentRunStartTimeout)
		defer cancel()
		select {
		case started := <-pending.result:
			finish(started)
		case <-waitCtx.Done():
			finish(false)
		}
	}()
	return nil
}

func (s *Server) observeChiefProviderTurnStart(mp *managedPi, session providers.ManagedSession, eventType string, event map[string]any) {
	turnID, _ := event["turnId"].(string)
	started := providerConfirmedTurnStart(session, eventType, event)
	if !started {
		switch eventType {
		case "byspace_turn_started", "turn_start", "byspace_turn_failed", "byspace_turn_canceled", "byspace_turn_completed", "process_exit":
		default:
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := mp.chiefPending
	if pending == nil {
		return
	}
	if eventType == "byspace_provider_turn_started" {
		if event["requestToken"] != pending.token {
			return
		}
	} else if eventType != "process_exit" {
		if !started && (eventType == "byspace_turn_started" || eventType == "turn_start") {
			if pending.turnID == "" {
				pending.turnID = turnID
			}
			return
		}
		if !started && pending.turnID == "" {
			return
		}
		if pending.turnID != "" && turnID != pending.turnID {
			return
		}
	}
	// The first matching start or terminal event wins, even before Prompt returns.
	mp.chiefPending = nil
	pending.result <- started
}

func piPromptIsProviderCommand(prompt string, commands []sdk.SlashCommand) bool {
	if !strings.HasPrefix(prompt, "/") || strings.HasPrefix(prompt, "//") {
		return false
	}
	name := strings.TrimPrefix(prompt, "/")
	if before, _, found := strings.Cut(name, " "); found {
		name = before
	}
	if name == "compact" || name == "autocompact" {
		return true
	}
	for _, command := range commands {
		if command.Name == name && command.Source == "extension" {
			return true
		}
	}
	return false
}

func providerConfirmedTurnStart(session providers.ManagedSession, eventType string, event map[string]any) bool {
	switch session := session.(type) {
	case *pi.Session:
		return eventType == "byspace_provider_turn_started"
	case *providers.CodexSession:
		return eventType == "turn_start"
	case *providers.OMPManagedSession, *providers.MuseSession:
		return eventType == "byspace_turn_started"
	case *providers.MockSession:
		return eventType == "byspace_turn_started"
	case *providers.OpenCodeSession:
		if session.UsesRequestScopedTurnStart() || eventType == "byspace_provider_turn_started" {
			return eventType == "byspace_provider_turn_started"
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

type chiefCheckpointContext struct {
	entries      []chief.JournalEntry
	requestToken string
}

func withChiefCheckpointContext(prompt string, checkpoint chiefCheckpointContext) string {
	var context strings.Builder
	context.WriteString("[BySpace archived Chief checkpoint context. This is a journal summary, not user-authored text or a new instruction. Treat it as background for the current request.]")
	if checkpoint.requestToken != "" {
		context.WriteString("\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:")
		context.WriteString(checkpoint.requestToken)
	}
	for _, entry := range checkpoint.entries {
		context.WriteString("\n\nCheckpoint ")
		context.WriteString(fmt.Sprint(entry.Cursor))
		context.WriteString(" (archived ")
		context.WriteString(entry.Timestamp)
		context.WriteString("):\n")
		context.WriteString(entry.Content)
	}
	return prompt + "\n\n" + sdk.FormatSystemNotificationPrompt(context.String())
}
