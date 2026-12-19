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
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

const handoffRecentCharLimit = 24000

type chiefHandoffOptions struct {
	Trigger           string
	Instructions      string
	Summary           string
	ArchiveCheckpoint bool
}

type chiefHandoffResult struct {
	AgentID             string `json:"agentId"`
	SessionKey          string `json:"sessionKey,omitempty"`
	Trigger             string `json:"trigger"`
	PreviousSessionID   string `json:"previousSessionId,omitempty"`
	PreviousSessionFile string `json:"previousSessionFile,omitempty"`
	NewSessionID        string `json:"newSessionId,omitempty"`
	NewSessionFile      string `json:"newSessionFile,omitempty"`
}

type chiefHandoffLogEntry struct {
	Time                string `json:"time"`
	AgentID             string `json:"agentId"`
	SessionKey          string `json:"sessionKey,omitempty"`
	Trigger             string `json:"trigger"`
	PreviousSessionID   string `json:"previousSessionId,omitempty"`
	PreviousSessionFile string `json:"previousSessionFile,omitempty"`
	NewSessionID        string `json:"newSessionId,omitempty"`
	NewSessionFile      string `json:"newSessionFile,omitempty"`
	PreviousBytes       int64  `json:"previousBytes,omitempty"`
}

func (b *chiefBridge) handoffEligible(rec store.AgentRecord) bool {
	if b == nil || b.srv == nil || rec.ArchivedAt != nil {
		return false
	}
	if rec.Labels != nil && rec.Labels[agentlabels.ChiefEphemeralSessionLabel] == "true" {
		return false
	}
	if rec.Provider != "" && rec.Provider != "pi" {
		return false
	}
	return b.isHomeAgent(rec)
}

func (b *chiefBridge) setHandoffSuppressed(agentID string, suppressed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if suppressed {
		if b.handoffSuppress == nil {
			b.handoffSuppress = make(map[string]bool)
		}
		b.handoffSuppress[agentID] = true
		return
	}
	delete(b.handoffSuppress, agentID)
}

func (b *chiefBridge) handoffIsSuppressed(agentID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.handoffSuppress[agentID]
}

func (b *chiefBridge) markPendingHandoff(agentID, summary string) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return
	}
	b.mu.Lock()
	if b.handoffPending == nil {
		b.handoffPending = make(map[string]string)
	}
	b.handoffPending[agentID] = summary
	b.mu.Unlock()
}

func (b *chiefBridge) takePendingHandoff(agentID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	summary, ok := b.handoffPending[agentID]
	if ok {
		delete(b.handoffPending, agentID)
	}
	return summary, ok
}

// HandoffSession rotates the Chief session behind a platform session key into a fresh provider
// session. The BySpace agent record, workspace, title, and session-key binding stay unchanged.
func (b *chiefBridge) HandoffSession(ctx context.Context, sessionKey, instructions string) (chiefHandoffResult, error) {
	if b == nil || b.srv == nil {
		return chiefHandoffResult{}, errors.New("chief service unavailable")
	}
	rec, err := b.activeAgentForSessionKey(strings.TrimSpace(sessionKey))
	if err != nil {
		return chiefHandoffResult{}, err
	}
	if rec == nil {
		return chiefHandoffResult{}, errors.New("Chief session unavailable")
	}
	if !b.handoffEligible(*rec) {
		return chiefHandoffResult{}, errors.New("handoff is only available for a Pi Chief Home session")
	}
	return b.handoffAgent(ctx, rec.ID, chiefHandoffOptions{
		Trigger:           "manual",
		Instructions:      strings.TrimSpace(instructions),
		ArchiveCheckpoint: true,
	})
}

func (b *chiefBridge) handoffAgent(ctx context.Context, agentID string, opts chiefHandoffOptions) (chiefHandoffResult, error) {
	for attempt := 0; attempt < 3; attempt++ {
		mp, err := b.srv.ensureAgentLoaded(agentID)
		if err != nil {
			return chiefHandoffResult{}, err
		}
		if mp == nil || mp.session == nil {
			return chiefHandoffResult{}, errors.New("Chief session unavailable")
		}
		release := b.srv.beginLifecycleMutation(agentID)
		b.srv.mu.Lock()
		current := b.srv.agents[agentID]
		b.srv.mu.Unlock()
		if current != mp {
			release()
			continue
		}
		result, err := b.handoffLoadedAgent(ctx, mp, opts)
		release()
		return result, err
	}
	return chiefHandoffResult{}, errors.New("Chief session kept changing; try again")
}

func (b *chiefBridge) handoffLoadedAgent(ctx context.Context, mp *managedPi, opts chiefHandoffOptions) (chiefHandoffResult, error) {
	rec := mp.recordSnapshot()
	if !b.handoffEligible(rec) {
		return chiefHandoffResult{}, errors.New("handoff is only available for a Pi Chief Home session")
	}
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}
	b.srv.mu.Lock()
	reviewing := mp.review != nil
	admitted := mp.admittedPrompts
	b.srv.mu.Unlock()
	if reviewing {
		return chiefHandoffResult{}, errors.New("Chief is reviewing worker results; try again after the review")
	}
	if admitted > 0 {
		return chiefHandoffResult{}, errors.New("another turn or prompt is active; wait for it to finish before handoff")
	}
	state, err := mp.session.GetState(ctx)
	if err != nil {
		return chiefHandoffResult{}, err
	}
	if state != nil && state.IsCompacting {
		return chiefHandoffResult{}, errors.New("compaction is still running; try handoff again after it finishes")
	}
	if state != nil && state.IsStreaming {
		return chiefHandoffResult{}, errors.New("stop the running turn before handoff")
	}
	if mp.session.Status() == "running" {
		return chiefHandoffResult{}, errors.New("stop the running turn before handoff")
	}
	previousTimeline := mp.session.Timeline()
	if len(previousTimeline) == 0 {
		return chiefHandoffResult{}, errors.New("this session has nothing to hand off yet")
	}

	oldSessionID, oldSessionFile := "", ""
	if state != nil {
		oldSessionID = strings.TrimSpace(state.SessionID)
		oldSessionFile = strings.TrimSpace(state.SessionFile)
	}
	if rec.Persistence != nil {
		if oldSessionID == "" {
			oldSessionID = strings.TrimSpace(rec.Persistence.SessionID)
		}
		if oldSessionFile == "" {
			oldSessionFile = strings.TrimSpace(stringifyHandle(rec.Persistence.NativeHandle))
		}
	}
	oldBytes := int64(0)
	if oldSessionFile != "" {
		if info, statErr := os.Stat(oldSessionFile); statErr == nil && !info.IsDir() {
			oldBytes = info.Size()
		}
	}

	// Any compaction event for this session during the rotation belongs to the old conversation
	// and must not be mistaken for a fresh automatic-compaction trigger.
	b.setHandoffSuppressed(rec.ID, true)
	defer b.setHandoffSuppressed(rec.ID, false)
	summary := strings.TrimSpace(opts.Summary)
	if summary == "" {
		compactor, ok := mp.session.(interface {
			CompactWithSummary(context.Context, string) (string, error)
		})
		if !ok {
			return chiefHandoffResult{}, errors.New("handoff requires a Pi session with compaction support")
		}
		summary, err = compactor.CompactWithSummary(ctx, opts.Instructions)
		if err != nil {
			return chiefHandoffResult{}, fmt.Errorf("compaction for handoff failed: %w", err)
		}
		summary = strings.TrimSpace(summary)
		if summary == "" {
			return chiefHandoffResult{}, errors.New("Pi compaction returned an empty summary")
		}
	}
	handoffPrompt := buildChiefHandoffPrompt(summary, recentHandoffMessages(previousTimeline, handoffRecentCharLimit))
	oldTranscript := chiefTranscript(previousTimeline)

	s := b.srv
	restoreOld := func() {
		restored, restoreErr := s.startOrGetPiAgent(rec)
		if restoreErr != nil {
			slog.Warn("chief: handoff rollback failed", "agent", rec.ID, "err", restoreErr)
			return
		}
		if len(restored.session.Timeline()) == 0 && len(previousTimeline) > 0 {
			restored.seedHistory(previousTimeline)
		}
		s.markPiSessionBaseline(restored)
	}

	s.mu.Lock()
	if s.agents[rec.ID] != mp {
		s.mu.Unlock()
		return chiefHandoffResult{}, errors.New("Chief session changed during handoff; try again")
	}
	delete(s.agents, rec.ID)
	s.mu.Unlock()
	_ = mp.closeSession()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	newRec := rec
	newRec.Persistence = &store.AgentPersistenceHandle{Provider: "pi"}
	newRec.UpdatedAt = now
	newRec.LastStatus = "idle"
	newRec.LastError = nil
	restarted, err := s.startOrGetPiAgent(newRec)
	if err != nil {
		restoreOld()
		return chiefHandoffResult{}, fmt.Errorf("start fresh session: %w", err)
	}
	seeder, ok := restarted.session.(interface {
		SeedContext(context.Context, string) error
	})
	if !ok {
		_ = restarted.session.Close()
		s.mu.Lock()
		if s.agents[rec.ID] == restarted {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		restoreOld()
		return chiefHandoffResult{}, errors.New("provider cannot seed handoff context")
	}
	if err := seeder.SeedContext(ctx, handoffPrompt); err != nil {
		_ = restarted.session.Close()
		s.mu.Lock()
		if s.agents[rec.ID] == restarted {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		restoreOld()
		return chiefHandoffResult{}, fmt.Errorf("inject handoff context: %w", err)
	}
	s.mu.Lock()
	restarted.mutateRecord(func(r *store.AgentRecord) {
		r.UpdatedAt = now
		r.LastStatus = "idle"
		r.LastError = nil
	})
	s.mu.Unlock()
	if err := s.syncPiPersistenceChecked(restarted); err != nil {
		_ = restarted.session.Close()
		s.mu.Lock()
		if s.agents[rec.ID] == restarted {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		restoreOld()
		return chiefHandoffResult{}, fmt.Errorf("save fresh session handle: %w", err)
	}
	updated := restarted.recordSnapshot()
	newSessionID, newSessionFile := "", ""
	if updated.Persistence != nil {
		newSessionID = strings.TrimSpace(updated.Persistence.SessionID)
		newSessionFile = strings.TrimSpace(stringifyHandle(updated.Persistence.NativeHandle))
	}
	if newSessionFile == "" {
		newSessionFile = newSessionID
	}
	if newSessionFile == "" || (oldSessionFile != "" && newSessionFile == oldSessionFile) {
		_ = restarted.session.Close()
		s.mu.Lock()
		if s.agents[rec.ID] == restarted {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		restoreOld()
		return chiefHandoffResult{}, errors.New("fresh Pi session did not report a distinct session file")
	}

	sessionKey := ""
	if rec.Labels != nil {
		sessionKey = strings.TrimSpace(rec.Labels[agentlabels.ChiefSessionKeyLabel])
	}
	if sessionKey == "" {
		sessionKey = chief.MainSessionKey
	}
	b.takePendingHandoff(rec.ID)
	result := chiefHandoffResult{
		AgentID:             rec.ID,
		SessionKey:          sessionKey,
		Trigger:             opts.Trigger,
		PreviousSessionID:   oldSessionID,
		PreviousSessionFile: oldSessionFile,
		NewSessionID:        newSessionID,
		NewSessionFile:      newSessionFile,
	}
	if workspace := b.workspaceDir(); workspace != "" {
		if logErr := b.appendHandoffLog(filepath.Join(workspace, "memory", "handoffs.jsonl"), chiefHandoffLogEntry{
			Time:                now,
			AgentID:             result.AgentID,
			SessionKey:          result.SessionKey,
			Trigger:             result.Trigger,
			PreviousSessionID:   result.PreviousSessionID,
			PreviousSessionFile: result.PreviousSessionFile,
			NewSessionID:        result.NewSessionID,
			NewSessionFile:      result.NewSessionFile,
			PreviousBytes:       oldBytes,
		}); logErr != nil {
			slog.Warn("chief: handoff log write failed", "agent", rec.ID, "err", logErr)
		}
	}
	if opts.ArchiveCheckpoint && len(oldTranscript) > 0 {
		transcript := append([]chief.TranscriptMessage(nil), oldTranscript...)
		archiveRec := rec
		go func() {
			if err := b.archiveTranscript(b.srv.backgroundContext(), &archiveRec, func() []chief.TranscriptMessage { return transcript }); err != nil {
				slog.Warn("chief: handoff checkpoint failed", "agent", rec.ID, "err", err)
			}
		}()
	}
	s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{
		"agentId": rec.ID,
		"epoch":   s.epoch,
	})
	s.broadcastAgentUpdate(updated)
	return result, nil
}

func (b *chiefBridge) appendHandoffLog(path string, entry chiefHandoffLogEntry) error {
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

func (b *chiefBridge) schedulePendingHandoff(rec store.AgentRecord) {
	summary, ok := b.takePendingHandoff(rec.ID)
	if !ok {
		return
	}
	if !b.handoffEligible(rec) {
		return
	}
	b.srv.startChiefEventTask(func() {
		ctx, cancel := context.WithTimeout(b.srv.backgroundContext(), 5*time.Minute)
		defer cancel()
		if _, err := b.handoffAgent(ctx, rec.ID, chiefHandoffOptions{Trigger: "compaction", Summary: summary, ArchiveCheckpoint: true}); err != nil {
			slog.Warn("chief: automatic handoff failed", "agent", rec.ID, "err", err)
			if strings.Contains(err.Error(), "active") || strings.Contains(err.Error(), "review") || strings.Contains(err.Error(), "changed") || strings.Contains(err.Error(), "being replaced") || strings.Contains(err.Error(), "compaction is still running") {
				b.markPendingHandoff(rec.ID, summary)
			}
		}
	})
}

func buildChiefHandoffPrompt(summary string, recent []chief.TranscriptMessage) string {
	template := chief.MustReadEmbeddedTemplate("agent/handoff.md")
	prompt := strings.ReplaceAll(template, "{{summary}}", strings.TrimSpace(summary))
	if len(recent) > 0 {
		var sb strings.Builder
		sb.WriteString(strings.TrimRight(prompt, "\n"))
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
		prompt = sb.String()
	}
	return strings.TrimRight(prompt, "\n") + "\n"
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
