package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Child-agent finish notifications, ported from setupFinishNotification in agent-prompt.ts.
//
// A parent agent that creates a child and waits for it has no way to learn the child finished:
// the child is a separate agent with its own turn. Without a notification the parent either
// polls (which costs turns) or gives up and reports an answer derived from nothing. The node
// daemon solves this by prompting the parent with a system envelope describing the outcome.
//
// The notification carries the child's last message so the parent can report a result without
// reading the child's transcript.

// FinishNotificationMessageLimit bounds the child's last message in the notification.
//
// The body rides in the parent's prompt; a child whose last message is a 200 KB file dump must
// not turn into a 200 KB parent prompt.
const FinishNotificationMessageLimit = 4000

// finishReasons are the reasons a parent is notified about, matching the node daemon.
const (
	finishReasonFinished  = "finished"
	finishReasonErrored   = "errored"
	finishReasonNeedsPerm = "needs permission"
	finishReasonWasClosed = "was closed"
)

// Close cancels pending notifications and drains them before closing the sessions.
func (s *Server) startFinishNotification(child store.AgentRecord, turnKey, reason string) {
	if managedParentID(child) == "" || !s.registerBackgroundGoroutine() {
		return
	}
	go func() {
		defer s.bgWg.Done()
		s.notifyParentChildFinished(s.backgroundContext(), child.ID, turnKey, reason)
	}()
}

func (s *Server) notifyParentChildFinished(ctx context.Context, childID, turnKey, reason string) {
	if ctx.Err() != nil {
		return
	}
	child, err := s.store.GetAgent(childID)
	if err != nil {
		slog.Warn("could not read finished subagent", "child", childID, "err", err)
		return
	}
	if child == nil || child.ArchivedAt != nil {
		return
	}
	parentID := managedParentID(*child)
	if parentID == "" || parentID == childID {
		return
	}
	// Only notify the live ordinary parent. Never resume a collected runtime.
	s.mu.Lock()
	mp := s.agents[parentID]
	s.mu.Unlock()
	if mp == nil || mp.session == nil || agentlabels.IsChiefSession(mp.recordSnapshot().Labels) {
		return
	}

	s.notifiedChildrenMu.Lock()
	if s.notifiedChildren == nil {
		s.notifiedChildren = make(map[string]bool)
	}
	key := childID + "\x00" + turnKey + "\x00" + reason
	if s.notifiedChildren[key] {
		s.notifiedChildrenMu.Unlock()
		return
	}
	s.notifiedChildren[key] = true
	s.notifiedChildrenMu.Unlock()

	prompt := sdk.FormatSystemNotificationPrompt(s.formatFinishNotificationBody(*child, reason))
	change := s.waitForNotificationTurn(ctx, parentID, mp)
	if change == nil {
		return
	}
	defer mp.transition.CompareAndSwap(change, nil)
	defer s.releasePromptAdmission(mp)
	if !s.notificationStillAttached(childID, parentID, mp) || ctx.Err() != nil {
		return
	}
	// Only the provider call is timed. The parent's existing turn can take longer.
	notifyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	change.prompting.Store(true)
	if err := s.promptSession(notifyCtx, mp, prompt, nil, ""); err != nil && ctx.Err() == nil {
		slog.Warn("could not notify parent of subagent result", "parent", parentID, "child", childID, "turn", turnKey, "err", err)
		message := fmt.Sprintf("Could not deliver the result from subagent %s: %v", childID, err)
		s.appendSystemErrorRow(mp.recordSnapshot(), mp.session, map[string]any{"error": message})
	}
}

// Claim the same transition as a user send, without interrupting or steering.
// Admission protects the runtime from collection only during the hand-off. Provider session
// state is read from a runtime snapshot outside Server.mu; the transition reservation keeps a
// concurrent send or collection from racing the probe.
func (s *Server) waitForNotificationTurn(ctx context.Context, parentID string, mp *managedAgent) *turnTransition {
	for ctx.Err() == nil {
		latest, changed := mp.turns.lookup("")
		change := new(turnTransition)
		s.mu.Lock()
		terminated := s.closing || s.idleRestartCommitted || s.agents[parentID] != mp || mp.closing.Load() ||
			s.lifecycleMutations[parentID] != 0
		if terminated {
			s.mu.Unlock()
			return nil
		}
		claimed := latest.state != turnRunning && mp.admittedPrompts == 0 && mp.transition.CompareAndSwap(nil, change)
		s.mu.Unlock()

		if claimed {
			snapshot, ok := s.snapshotAgentRuntimeFor(mp)
			if !ok || snapshot.agentRecord.ID != parentID {
				s.mu.Lock()
				mp.transition.CompareAndSwap(change, nil)
				s.mu.Unlock()
				return nil
			}
			status := snapshot.status()
			if status == "closed" {
				s.mu.Lock()
				mp.transition.CompareAndSwap(change, nil)
				s.mu.Unlock()
				return nil
			}
			if snapshot.notificationParentIdle() {
				s.mu.Lock()
				replaced := s.closing || s.idleRestartCommitted || s.agents[parentID] != mp || mp.closing.Load() ||
					s.lifecycleMutations[parentID] != 0
				stillEligible := !replaced && mp.admittedPrompts == 0 && mp.transition.Load() == change
				if stillEligible {
					mp.admittedPrompts++
					s.mu.Unlock()
					return change
				}
				mp.transition.CompareAndSwap(change, nil)
				s.mu.Unlock()
				if replaced {
					return nil
				}
			} else {
				s.mu.Lock()
				mp.transition.CompareAndSwap(change, nil)
				s.mu.Unlock()
			}
		}

		// Some providers clear permissions without emitting a turn event.
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-time.After(time.Second):
		}
	}
	return nil
}

// Check both ends in one store snapshot after waiting for the parent.
func (s *Server) notificationStillAttached(childID, parentID string, mp *managedAgent) bool {
	agents, err := s.store.ListAgents()
	if err != nil {
		slog.Warn("could not verify subagent relationship", "child", childID, "parent", parentID, "err", err)
		return false
	}
	var attached, available bool
	for _, rec := range agents {
		switch rec.ID {
		case childID:
			attached = rec.ArchivedAt == nil && managedParentID(rec) == parentID
		case parentID:
			available = rec.ArchivedAt == nil && !agentlabels.IsChiefSession(rec.Labels)
		}
	}
	if !attached || !available {
		return false
	}
	snapshot, ok := s.snapshotAgentRuntimeFor(mp)
	if !ok || snapshot.agentRecord.ID != parentID || snapshot.serverClosing || snapshot.runtimeClosing ||
		snapshot.lifecycleMutating || snapshot.agentRecord.ArchivedAt != nil || !snapshot.notificationParentIdle() {
		return false
	}
	after, ok := s.snapshotAgentRuntimeFor(mp)
	return ok && sameAgentRuntimeState(snapshot, after) && snapshot.notificationParentIdle()
}

// formatFinishNotificationBody builds the text the parent reads.
func (s *Server) formatFinishNotificationBody(child store.AgentRecord, reason string) string {
	title := child.Cwd
	if child.Title != nil && strings.TrimSpace(*child.Title) != "" {
		title = strings.TrimSpace(*child.Title)
	}

	sections := []string{
		fmt.Sprintf("Agent %s (%s) %s.", child.ID, title, reason),
	}

	if child.LastError != nil && strings.TrimSpace(*child.LastError) != "" &&
		(reason == finishReasonErrored || reason == finishReasonWasClosed) {
		sections = append(sections, "Error:\n"+truncateForNotification(*child.LastError))
	}

	// The child's last message is what makes this notification useful: the parent can relay a
	// result without fetching the child's transcript.
	if reason == finishReasonFinished {
		if last := s.lastAssistantTextFor(child.ID); last != "" {
			sections = append(sections, "Last message:\n"+truncateForNotification(last))
		}
	}

	sections = append(sections,
		"The child agent is not waiting for input. Do not call wait_for_finish on it again.")

	return strings.Join(sections, "\n\n")
}

// lastAssistantTextFor returns the most recent assistant text of an agent, live or persisted.
func (s *Server) lastAssistantTextFor(agentID string) string {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		if text := strings.TrimSpace(mp.session.LastAssistantText()); text != "" {
			return text
		}
		return ""
	}

	// The child is usually already gone by the time this runs (its runtime is released at the
	// end of the turn), so the transcript is the only source.
	record, err := s.store.GetAgent(agentID)
	if err != nil || record == nil || record.Persistence == nil {
		return ""
	}
	path, isString := record.Persistence.NativeHandle.(string)
	if !isString || !strings.HasSuffix(path, ".jsonl") {
		return ""
	}
	entries, loadErr := pi.LoadTimelineFromJSONL(path)
	if loadErr != nil {
		return ""
	}
	for index := len(entries) - 1; index >= 0; index-- {
		if entries[index].Item.Type == "assistant_message" {
			if text := strings.TrimSpace(entries[index].Item.Text); text != "" {
				return text
			}
		}
	}
	return ""
}

// truncateForNotification bounds a notification section.
func truncateForNotification(text string) string {
	if len(text) <= FinishNotificationMessageLimit {
		return text
	}
	cut := FinishNotificationMessageLimit
	for cut > 0 && (text[cut]&0xC0) == 0x80 {
		cut--
	}
	return text[:cut] + "\n… (truncated)"
}

// finishNotificationPayload is the JSON a permission notification carries.
//
// Exported shape on purpose: the parent is told to reply with `respond_to_permission` using
// these ids, so they must appear verbatim.
func finishNotificationPermissionPayload(childID string, permission map[string]any) string {
	body := map[string]any{
		"agentId":   childID,
		"requestId": permission["id"],
		"request":   permission,
	}
	encoded, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return ""
	}
	return string(encoded)
}
