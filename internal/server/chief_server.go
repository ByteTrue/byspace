package server

// This file holds the Server-facing glue for Chief: WebSocket handlers, provider dispatch
// hookpoints, settlement hooks and the server-owned idle sweep. The Chief bridge itself reaches
// daemon state only through chiefHost in chief_host.go.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

// Hold the user's prompt admission until the review owner has consumed its
// terminal event. Provider idle alone can still leave a reply in flight.
func (s *Server) yieldChiefReview(ctx context.Context, mp *managedAgent) error {
	s.mu.Lock()
	review := mp.review
	if review == nil {
		s.mu.Unlock()
		return nil
	}
	select {
	case <-review.preempt:
	default:
		close(review.preempt)
	}
	s.mu.Unlock()
	select {
	case <-review.settled:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) handleChiefGetStatus(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ChiefGetStatusRequest]("chief.get_status.request", raw)
	if err != nil {
		return
	}
	var status any
	var errStr any
	if s.chief == nil {
		errStr = "chief service unavailable"
	} else {
		status = s.chief.StatusPayload(false)
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.get_status.response", map[string]any{
		"requestId": req.RequestId,
		"status":    status,
		"error":     errStr,
	})
}

// reloadChiefSessions re-syncs the workspace context and restarts every loaded Chief session.
func (s *Server) reloadChiefSessions(ctx context.Context) ([]string, error) {
	return s.chief.reloadChiefSessions(ctx)
}

func (s *Server) handleChiefTrigger(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ChiefTriggerRequest]("chief.trigger.request", raw)
	if err != nil {
		return
	}
	action := string(req.Action)
	wait := derefBool(req.Wait)
	if s.chief == nil {
		_ = s.sendSessionMsg(ctx, sink, "chief.trigger.response", map[string]any{
			"requestId": req.RequestId,
			"accepted":  false,
			"status":    nil,
			"message":   nil,
			"error":     "chief service unavailable",
		})
		return
	}
	var msg any
	var runErr error
	switch action {
	case "heartbeat", "heartbeat_run":
		if s.chief.triggerHeartbeat() {
			msg = "Heartbeat check triggered."
		}
	case "heartbeat_pause":
		if s.chief.pauseHeartbeat() {
			msg = "Heartbeat paused."
		}
	case "heartbeat_resume":
		if s.chief.resumeHeartbeat() {
			msg = "Heartbeat resumed."
		}
	case "dream", "dream_run":
		if summary, ran, dreamErr := s.chief.runDream(wait); ran {
			if wait {
				if dreamErr == nil {
					msg = summary
				}
				runErr = dreamErr
			} else {
				msg = "Dream consolidation started."
			}
		}
	case "reload":
		var pending []string
		pending, runErr = s.chief.reloadChiefSessions(ctx)
		if runErr == nil {
			msg = "Chief providers reloaded; MCP and skills will apply on the next turn."
			if len(pending) > 0 {
				// The reload did not finish: say which sessions still hold the old memory.
				runErr = errors.New(chief.DreamReloadPendingText(pending))
			}
		}
	case "sync_context", "reload_context":
		var contextChanged bool
		contextChanged, runErr = s.chief.syncWorkspaceContext()
		if runErr == nil {
			if contextChanged {
				msg = "Workspace context synced into AGENTS.md."
			} else {
				msg = "Workspace context is already up to date."
			}
		}
	case "regenerate_pair_link", "telegram_regenerate_pairing":
		if token, ok := s.chief.regeneratePairingToken(); ok {
			msg = "Generated new pairing token: " + token
		}
	default:
		runErr = fmt.Errorf("unsupported action %q", action)
	}
	status := s.chief.StatusPayload(true)
	s.chief.broadcastStatusUpdate()
	var errVal any
	if runErr != nil {
		errVal = runErr.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.trigger.response", map[string]any{
		"requestId": req.RequestId,
		"accepted":  runErr == nil,
		"status":    status,
		"message":   msg,
		"error":     errVal,
	})
}

// promptSession is the only server entry to a new provider prompt. Persistent Chief sessions
// serialize here, attach undelivered checkpoints, and acknowledge them only after a model request starts.
func (s *Server) promptSessionWithChief(ctx context.Context, mp *managedAgent, prompt string, images []sdk.ImageContent) error {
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

func (s *Server) observeChiefProviderTurnStart(mp *managedAgent, session providers.ManagedSession, eventType string, event map[string]any) {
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

func (s *Server) acknowledgeChiefCheckpoints(sessionID string, cursor int) {
	if err := chief.AcknowledgeCheckpoints(s.chief.workspaceDir(), sessionID, cursor); err != nil {
		slog.Warn("chief: checkpoint delivery acknowledgement failed", "agent_id", sessionID, "cursor", cursor, "err", err)
	}
}

// startChiefIdleSweep starts the server-owned goroutine that archives idle Chief sessions. It stops
// with the server: Close closes pollStop and waits on bgWg, so an archive that is already running
// finishes instead of being cut off mid-journal.
func (s *Server) startChiefIdleSweep() {
	if s.chief == nil {
		return
	}
	interval := s.chief.idleSweepInterval
	if interval <= 0 {
		return
	}
	s.startBackgroundLoop(interval, func(time.Time) {
		s.chief.sweepIdleSessions(time.Now())
	})
}

func (s *Server) inboxTurnID(mp *managedAgent, id string) string {
	if id != "" {
		return id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%s:seq:%d", mp.runtimeID, mp.turnSeq)
}

func (s *Server) handleChiefInboxAck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ChiefInboxAckRequest]("chief.inbox.ack.request", raw)
	if err != nil {
		var fallback struct {
			RequestID string `json:"requestId"`
			BatchID   string `json:"batchId"`
		}
		_ = json.Unmarshal(raw, &fallback)
		_ = s.sendSessionMsg(ctx, sink, "chief.inbox.ack.response", map[string]any{
			"requestId": fallback.RequestID, "batchId": fallback.BatchID, "error": err.Error(),
		})
		return
	}
	if err := s.chief.ackInbox(req.BatchId); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "chief.inbox.ack.response", map[string]any{
			"requestId": req.RequestId, "batchId": req.BatchId, "error": err.Error(),
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inbox.ack.response", map[string]any{
		"requestId": req.RequestId, "batchId": req.BatchId, "error": nil,
	})
}

func (s *Server) handleChiefInboxList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ChiefInboxListRequest]("chief.inbox.list.request", raw)
	if err != nil {
		return
	}
	items, err := s.chief.listInbox()
	payload := map[string]any{"requestId": req.RequestId, "items": []inboxEvent{}, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else if len(items) > 0 {
		payload["items"] = items
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inbox.list.response", payload)
}

// An inbox wake while a provider callback or its usage broadcast still owns
// the runtime would be rejected as busy. The last reservation delivers it.
func (s *Server) releaseAgentSettlement(mp *managedAgent) {
	s.mu.Lock()
	mp.settlingTurns--
	if mp.settlingTurns != 0 || !mp.inboxWakePending {
		s.mu.Unlock()
		return
	}
	mp.inboxWakePending = false
	rec := mp.recordSnapshot()
	current := s.agents[rec.ID] == mp && !mp.closing.Load() && !s.closing
	s.mu.Unlock()
	if current && s.chief != nil && agentlabels.IsChiefSession(rec.Labels) && !agentlabels.IsEphemeralSession(rec.Labels) {
		s.chief.wakeInbox(rec.ID)
	}
}

func (s *Server) handleChiefInventoryList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.ChiefInventoryListRequest]("chief.inventory.list.request", raw)
	if err != nil {
		return
	}
	commands, err := s.chief.nativeCommandsForTelegram(s.chief.rpcSessionKey(derefString(req.SessionKey)))
	payload := map[string]any{"requestId": req.RequestId, "commands": []any{}, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else {
		items := make([]map[string]any, 0, len(commands))
		for _, command := range commands {
			kind := command.Kind
			if kind == "" && command.Source == "skill" {
				kind = "skill"
			}
			if kind == "" {
				kind = "command"
			}
			items = append(items, map[string]any{
				"name": command.Name, "description": command.Description, "argumentHint": command.ArgumentHint,
				"kind": kind, "source": command.Source, "scope": command.Scope, "path": command.Path,
			})
		}
		payload["commands"] = items
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inventory.list.response", payload)
}

func (s *Server) handleChiefSessionList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.ChiefSessionListRequest]("chief.session.list.request", raw)
	if decodeErr != nil {
		return
	}
	sessionKey := s.chief.rpcSessionKey(derefString(req.SessionKey))
	sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
	payload := map[string]any{
		"requestId": req.RequestId, "provider": s.chief.loadConfig().Provider,
		"sessions": []any{}, "archivedCount": 0, "error": nil,
	}
	if err != nil {
		payload["error"] = err.Error()
	} else {
		visible := make([]map[string]any, 0, len(sessions))
		archivedCount := 0
		for _, session := range sessions {
			active, main, archived := chiefNativeTags(session, sessionKey)
			if archived && !active && !main {
				archivedCount++
				if !derefBool(req.All) {
					continue
				}
			}
			title := strings.TrimSpace(session.Title)
			if title == "" && session.FirstPromptPreview != nil {
				title = *session.FirstPromptPreview
			}
			var agentID any
			if session.Record != nil {
				agentID = session.Record.ID
			}
			visible = append(visible, map[string]any{
				"id": chiefNativeID(session), "providerHandleId": session.ProviderHandleID,
				"agentId": agentID, "title": title, "messageCount": session.MessageCount,
				"modifiedAt": chiefNativeModified(session), "active": active, "main": main, "archived": archived,
			})
		}
		payload["sessions"] = visible
		payload["archivedCount"] = archivedCount
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.session.list.response", payload)
}

func (s *Server) handleChiefSessionManage(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.ChiefSessionManageRequest]("chief.session.manage.request", raw)
	if decodeErr != nil {
		return
	}
	sessionKey := s.chief.rpcSessionKey(derefString(req.SessionKey))
	action := strings.ToLower(strings.TrimSpace(string(req.Action)))
	target := strings.TrimSpace(derefString(req.Target))
	response := map[string]any{
		"requestId": req.RequestId, "action": action, "sessionKey": sessionKey,
		"sessionId": nil, "count": 0, "error": nil,
	}
	var actionErr error
	switch action {
	case "main", "switch":
		var selected *chiefNativeSession
		if action == "main" {
			for _, rec := range s.chief.listAllChiefAgents() {
				if agentlabels.IsChiefMainSession(rec.Labels) {
					sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
					if err != nil {
						actionErr = err
						break
					}
					for i := range sessions {
						if sessions[i].Record != nil && sessions[i].Record.ID == rec.ID {
							selected = &sessions[i]
							break
						}
					}
					break
				}
			}
			if selected == nil && actionErr == nil {
				actionErr = fmt.Errorf("no main session recorded yet")
			}
		} else {
			if target == "" {
				actionErr = fmt.Errorf("session switch requires a target")
				break
			}
			sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
			if err != nil {
				actionErr = err
				break
			}
			for i := range sessions {
				session := &sessions[i]
				agentID := ""
				if session.Record != nil {
					agentID = session.Record.ID
				}
				id := chiefNativeID(*session)
				if target == id || target == session.ProviderHandleID || target == agentID || strings.HasPrefix(id, target) || strings.HasPrefix(agentID, target) {
					selected = session
					break
				}
			}
			if selected == nil {
				actionErr = fmt.Errorf("session not found: %s", target)
			}
		}
		if actionErr == nil && selected != nil {
			rec, err := s.chief.ensureChiefNativeRecord(*selected, sessionKey)
			if err == nil && rec.ArchivedAt != nil {
				_, err = s.unarchiveAgent(ctx, rec.ID)
			}
			if err == nil {
				_, err = s.chief.switchSessionKeyToAgent(sessionKey, rec.ID)
			}
			if err != nil {
				actionErr = err
			} else {
				response["sessionId"] = chiefNativeID(*selected)
			}
		}
	case "archive", "unarchive":
		sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
		if err != nil {
			actionErr = err
			break
		}
		count := 0
		cutoff := time.Now().Add(-7 * 24 * time.Hour)
		for i := range sessions {
			session := &sessions[i]
			active, main, archived := chiefNativeTags(*session, sessionKey)
			if action == "unarchive" {
				if !archived {
					continue
				}
			} else {
				if active || main || archived {
					continue
				}
				mode := strings.ToLower(target)
				if mode == "" {
					mode = "others"
				}
				selected := mode == "others" || mode == "all" || mode == "side"
				if mode == "7d" {
					modified, parseErr := time.Parse(time.RFC3339Nano, chiefNativeModified(*session))
					selected = parseErr == nil && modified.Before(cutoff)
				} else if !selected {
					id := chiefNativeID(*session)
					agentID := ""
					if session.Record != nil {
						agentID = session.Record.ID
					}
					selected = target == id || target == agentID || strings.HasPrefix(id, target) || strings.HasPrefix(agentID, target)
				}
				if !selected {
					continue
				}
			}
			rec, ensureErr := s.chief.ensureChiefNativeRecord(*session, sessionKey)
			if ensureErr != nil {
				actionErr = ensureErr
				break
			}
			if action == "unarchive" {
				_, err = s.unarchiveAgent(ctx, rec.ID)
			} else {
				err = s.archiveAgentByID(ctx, rec.ID, "chief-cli")
			}
			if err != nil {
				actionErr = err
				break
			}
			count++
		}
		response["count"] = count
	default:
		actionErr = fmt.Errorf("unsupported Chief session action %q", string(req.Action))
	}
	if actionErr != nil {
		response["error"] = actionErr.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.session.manage.response", response)
}
