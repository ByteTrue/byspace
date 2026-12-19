package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

const idleHandoffRecentCharLimit = 24000

type idleHandoffPlan struct {
	AgentID             string
	SessionKey          string
	Provider            string
	PreviousSessionID   string
	PreviousSessionFile string
	Prompt              string
}

type chiefIdleHandoffLogEntry struct {
	Time                string `json:"time"`
	AgentID             string `json:"agentId"`
	SessionKey          string `json:"sessionKey,omitempty"`
	Trigger             string `json:"trigger"`
	PreviousProvider    string `json:"previousProvider,omitempty"`
	PreviousSessionID   string `json:"previousSessionId,omitempty"`
	PreviousSessionFile string `json:"previousSessionFile,omitempty"`
	HandoffFile         string `json:"handoffFile,omitempty"`
	PromptBytes         int    `json:"promptBytes,omitempty"`
}

func (b *chiefBridge) handoffContextDir() string {
	return filepath.Join(b.workspaceDir(), "memory", "handoffs")
}

func (b *chiefBridge) handoffContextPath(agentID string) string {
	return filepath.Join(b.handoffContextDir(), agentID+".md")
}

// handoffContextForRecord returns the stored idle handoff context for a Chief session. It is kept
// until the next idle handoff replaces it, so changing provider while the runtime is closed seeds
// the same context into the fresh provider session.
func (b *chiefBridge) handoffContextForRecord(rec store.AgentRecord) string {
	if b == nil || !b.isChiefSession(rec) {
		return ""
	}
	raw, err := os.ReadFile(b.handoffContextPath(rec.ID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// planIdleHandoff builds the provider-neutral handoff context from the idle archive result and
// the recent conversation. It returns nil when the session has no new conversation, the current
// provider cannot seed hidden context, or there is nothing worth carrying into a fresh session.
func (b *chiefBridge) planIdleHandoff(mp *managedPi, rec *store.AgentRecord, result chief.ArchiveResult, timeline []sdk.TimelineEntry) *idleHandoffPlan {
	if !result.HadPending || !providers.HandoffCapabilitiesFor(mp.session).SeedContext {
		return nil
	}
	if rec == nil {
		return nil
	}
	recent := recentHandoffMessages(timeline, idleHandoffRecentCharLimit)
	checkpoint := strings.TrimSpace(result.Summary)
	if checkpoint == "" && len(recent) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	state, _ := mp.session.GetState(ctx)
	cancel()
	previousID, previousFile := "", ""
	if state != nil {
		previousID = strings.TrimSpace(state.SessionID)
		previousFile = strings.TrimSpace(state.SessionFile)
	}
	if rec.Persistence != nil {
		if previousID == "" {
			previousID = strings.TrimSpace(rec.Persistence.SessionID)
		}
		if previousFile == "" {
			previousFile = strings.TrimSpace(stringifyHandle(rec.Persistence.NativeHandle))
		}
	}
	provider := strings.TrimSpace(rec.Provider)
	if provider == "" {
		provider = "pi"
	}
	sessionKey := strings.TrimSpace(rec.Labels[agentlabels.ChiefSessionKeyLabel])
	if sessionKey == "" {
		sessionKey = chief.MainSessionKey
	}
	return &idleHandoffPlan{
		AgentID:             rec.ID,
		SessionKey:          sessionKey,
		Provider:            provider,
		PreviousSessionID:   previousID,
		PreviousSessionFile: previousFile,
		Prompt:              buildIdleHandoffPrompt(checkpoint, recent),
	}
}

// commitIdleHandoff writes the handoff context and its audit record. A write failure leaves the
// previous context file and the old provider handle intact.
func (b *chiefBridge) commitIdleHandoff(plan idleHandoffPlan) error {
	if b == nil {
		return fmt.Errorf("Chief handoff target unavailable")
	}
	workspace := b.workspaceDir()
	if workspace == "" {
		return fmt.Errorf("Chief workspace is unavailable for the handoff context")
	}
	contextPath := b.handoffContextPath(plan.AgentID)
	previousContext, previousErr := os.ReadFile(contextPath)
	hadPrevious := previousErr == nil
	if err := os.MkdirAll(filepath.Dir(contextPath), 0o755); err != nil {
		return err
	}
	if err := chief.AtomicWriteFile(contextPath, []byte(plan.Prompt), 0o644); err != nil {
		return err
	}
	restorePrevious := func() {
		if hadPrevious {
			_ = chief.AtomicWriteFile(contextPath, previousContext, 0o644)
			return
		}
		_ = os.Remove(contextPath)
	}
	entry := chiefIdleHandoffLogEntry{
		Time:                time.Now().UTC().Format(time.RFC3339Nano),
		AgentID:             plan.AgentID,
		SessionKey:          plan.SessionKey,
		Trigger:             "idle",
		PreviousProvider:    plan.Provider,
		PreviousSessionID:   plan.PreviousSessionID,
		PreviousSessionFile: plan.PreviousSessionFile,
		HandoffFile:         contextPath,
		PromptBytes:         len(plan.Prompt),
	}
	if err := b.appendHandoffLog(filepath.Join(workspace, "memory", "handoffs.jsonl"), entry); err != nil {
		restorePrevious()
		return err
	}
	return nil
}

// rotateIdleSession retires the old runtime after its idle checkpoint and commits the stored
// handoff context under the same agent record. The persisted provider handle is cleared so the next
// runtime is a fresh session for whichever provider is configured then.
func (b *chiefBridge) rotateIdleSession(mp *managedPi, rec store.AgentRecord, plan idleHandoffPlan) error {
	s := b.srv
	if s == nil || mp == nil || mp.session == nil {
		return fmt.Errorf("Chief session unavailable")
	}
	release := s.beginLifecycleMutation(rec.ID)
	defer release()
	s.mu.Lock()
	current := s.agents[rec.ID]
	admitted := mp.admittedPrompts
	s.mu.Unlock()
	if current != mp {
		return fmt.Errorf("Chief session runtime changed")
	}
	if admitted > 0 || b.chiefSessionBusy(mp, &rec) {
		return fmt.Errorf("Chief session became busy before handoff")
	}
	if _, err := chief.SyncWorkspaceContext(b.workspaceDir()); err != nil {
		slog.Warn("chief: context sync before idle handoff failed", "agent", rec.ID, "err", err)
	}
	for _, sub := range mp.session.ListSubagents(rec.ID) {
		s.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
			"kind":          "remove",
			"parentAgentId": rec.ID,
			"subagentId":    sub.ID,
		})
	}
	mp.stopUsagePolling()
	if err := s.detachAndCloseRuntime(rec.ID, mp); err != nil {
		return err
	}
	stored, err := s.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		return fmt.Errorf("Chief agent record unavailable after closing the runtime")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	handoffErr := b.commitIdleHandoff(plan)
	stored.LastStatus = "closed"
	stored.LastError = nil
	stored.UpdatedAt = now
	if handoffErr == nil {
		stored.Persistence = nil
		stored.RuntimeInfo = nil
	}
	if err := s.store.UpsertAgent(*stored); err != nil {
		if handoffErr != nil {
			return errors.Join(handoffErr, err)
		}
		return err
	}
	b.noteRuntimeCollected(rec.ID)
	s.broadcastAgentUpdate(*stored)
	return handoffErr
}

func (b *chiefBridge) appendHandoffLog(path string, entry chiefIdleHandoffLogEntry) error {
	b.handoffLogMu.Lock()
	defer b.handoffLogMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func buildIdleHandoffPrompt(checkpoint string, recent []chief.TranscriptMessage) string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(chief.MustReadEmbeddedTemplate("agent/handoff.md")))
	if checkpoint = strings.TrimSpace(checkpoint); checkpoint != "" && checkpoint != chief.NothingCheckpoint {
		sb.WriteString("\n\n## Idle checkpoint\n\n")
		sb.WriteString(checkpoint)
	}
	if len(recent) > 0 {
		sb.WriteString("\n\n## Recent conversation kept verbatim\n\n")
		for _, msg := range recent {
			label := "User"
			if strings.EqualFold(msg.Role, "assistant") {
				label = "Assistant"
			}
			sb.WriteString(label)
			sb.WriteString(": ")
			sb.WriteString(msg.Text)
			sb.WriteString("\n\n")
		}
	}
	prompt := strings.TrimSpace(sb.String())
	if prompt == "" {
		return ""
	}
	return prompt + "\n"
}

func recentHandoffMessages(timeline []sdk.TimelineEntry, budget int) []chief.TranscriptMessage {
	if budget <= 0 {
		return nil
	}
	var messages []chief.TranscriptMessage
	for _, entry := range timeline {
		role := ""
		switch entry.Item.Type {
		case "user_message":
			role = "user"
		case "assistant_message":
			role = "assistant"
		default:
			continue
		}
		text := strings.TrimSpace(entry.Item.Text)
		if text == "" {
			continue
		}
		if role == "user" && sdk.IsSystemInjectedEnvelope(text) {
			continue
		}
		messages = append(messages, chief.TranscriptMessage{Role: role, Text: text, Timestamp: entry.Timestamp})
	}
	if len(messages) == 0 {
		return nil
	}
	total := 0
	start := len(messages)
	for i := len(messages) - 1; i >= 0; i-- {
		size := utf8.RuneCountInString(messages[i].Text)
		if start < len(messages) && total+size > budget {
			break
		}
		total += size
		start = i
		if total >= budget {
			break
		}
	}
	picked := append([]chief.TranscriptMessage(nil), messages[start:]...)
	if len(picked) > 0 && total > budget {
		overflow := total - budget
		runes := []rune(picked[0].Text)
		if overflow < len(runes) {
			picked[0].Text = "... (truncated) ...\n" + string(runes[overflow:])
		}
	}
	return picked
}
