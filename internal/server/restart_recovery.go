package server

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

const unknownRestart = "Restart continuation delivery is unknown. Check the conversation before sending another message."

func (s *Server) restartPrompt() string {
	cfg, err := s.store.LoadDaemonConfigChecked()
	if err != nil || cfg["resumeOnStartup"] != true {
		return ""
	}
	prompt, _ := cfg["resumePrompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return ""
	}
	return prompt
}

func (s *Server) restartTarget(rec *store.AgentRecord) bool {
	if !queueTarget(rec) || managedParentID(*rec) != "" || rec.ChiefAdoptionID != "" ||
		rec.ChiefReviewKey != nil || agentlabels.IsChiefSession(rec.Labels) || rec.Labels[agentlabels.ChiefFollowAgentIDLabel] != "" {
		return false
	}
	ws := s.findWorkspaceRecord(rec.WorkspaceID)
	return ws != nil && ws.IsActiveOrdinary() && ws.Cwd == rec.Cwd
}

func restartError(rec *store.AgentRecord, reason string) {
	rec.LastStatus = "error"
	rec.LastError = &reason
	if derefOr(rec.AttentionReason, "") == AttentionReasonPermission {
		return
	}
	rec.RequiresAttention = true
	at := time.Now().UTC().Format(time.RFC3339Nano)
	kind := AttentionReasonError
	rec.AttentionTimestamp = &at
	rec.AttentionReason = &kind
}

// Freeze the startup set before accepting manual work. A queued ID survives a
// shutdown. Once reserved, its delivery receipt forbids a second dispatch.
func (s *Server) startRestartRecovery() {
	records, err := s.store.ListAgents()
	if err != nil {
		slog.Warn("cannot read interrupted agents", "error", err)
		return
	}
	enabled := s.restartPrompt() != ""
	jobs := make(chan store.AgentRecord, len(records))
	for _, rec := range records {
		if rec.LastStatus != "running" && rec.RestartAttempt == "" {
			continue
		}
		eligible := s.restartTarget(&rec)
		var delivery string
		var readErr error
		if rec.RestartAttempt != "" {
			delivery, readErr = s.store.MessageDelivery(rec.ID, rec.RestartAttempt)
		}
		saved, changed, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
			if current.LastStatus != rec.LastStatus || current.RestartAttempt != rec.RestartAttempt || current.UpdatedAt != rec.UpdatedAt {
				return false
			}
			if current.LastStatus == "running" {
				current.LastStatus = "closed"
			}
			current.RestartAttempt = ""
			if !eligible {
				return true
			}
			switch {
			case readErr != nil || delivery == "pending":
				restartError(current, unknownRestart)
			case enabled && delivery != "accepted" && derefOr(current.AttentionReason, "") == AttentionReasonPermission:
				restartError(current, "Restart continuation skipped. Review the pending permission before continuing.")
			case enabled && delivery != "accepted":
				current.RestartAttempt = newMessageID()
			}
			return true
		})
		if err != nil {
			slog.Warn("cannot prepare restart continuation", "agentId", rec.ID, "error", err)
			continue
		}
		if changed && saved.RestartAttempt != "" {
			jobs <- *saved
		}
	}
	close(jobs)
	for range min(4, len(jobs)) {
		s.startBackgroundTask(func() {
			for rec := range jobs {
				if s.bgCtx.Err() != nil {
					return
				}
				s.resumeInterrupted(rec)
			}
		})
	}
}

func (s *Server) resumeInterrupted(rec store.AgentRecord) {
	prompt := s.restartPrompt()
	current, err := s.store.GetAgent(rec.ID)
	if err != nil {
		slog.Warn("cannot read restart target", "agentId", rec.ID, "error", err)
		return
	}
	if current == nil || current.RestartAttempt != rec.RestartAttempt {
		return
	}
	reason := ""
	q, qErr := s.store.ReadAgentQueue(rec.ID)
	switch {
	case prompt == "" || !s.restartTarget(current) || !sameSessionOwner(current, rec):
		reason = "Restart continuation cancelled. Continue manually."
	case qErr != nil || len(q.Items) > 0:
		reason = "Restart continuation skipped. Review the Agent queue before continuing."
	case nativeSessionHandle(rec) == "" || rec.Persistence.Provider != rec.Provider || rec.ProviderHistory != nil && rec.ProviderHistory.ContextPending:
		reason = "Restart continuation skipped. Check the provider and session before continuing."
	default:
		_, err = s.commands().sendAgentMessage(s.bgCtx, sendAgentMessageRequest{AgentID: rec.ID, Text: prompt, MessageID: rec.RestartAttempt, recovery: true}, "")
		delivery, readErr := s.store.MessageDelivery(rec.ID, rec.RestartAttempt)
		switch {
		case readErr != nil || delivery == "pending" || err == nil && delivery != "accepted":
			reason = unknownRestart
		case errors.Is(err, errQueueBusy):
			reason = "Restart continuation skipped. Review the active turn or permission request."
		case err != nil && delivery != "accepted":
			reason = "Restart continuation failed. Check the provider and continue manually."
		}
	}
	if err := s.finishRestart(rec.ID, rec.RestartAttempt, reason); err != nil {
		slog.Warn("cannot record restart result", "agentId", rec.ID, "error", err)
	}
}

// Check again under the idle-only transition. A Stop, manual prompt or
// settings change may have superseded recovery during provider launch.
func (s *Server) claimRestart(mp *managedAgent, req sendAgentMessageRequest) error {
	rec, err := s.store.GetAgent(req.AgentID)
	q, qErr := s.store.ReadAgentQueue(req.AgentID)
	if s.bgCtx.Err() != nil || err != nil || qErr != nil || len(q.Items) > 0 ||
		!s.restartTarget(rec) || rec.RestartAttempt != req.MessageID || !sameSessionOwner(rec, mp.recordSnapshot()) ||
		s.restartPrompt() != req.Text || len(mp.session.PendingPermissions()) != 0 {
		return errors.New("restart continuation vetoed")
	}
	return nil
}

// An empty attempt is an explicit Stop. A late worker result must never
// replace a manual turn that has already removed its attempt.
func (s *Server) finishRestart(id, attempt, reason string) error {
	s.mu.Lock()
	mp := s.agents[id]
	s.mu.Unlock()
	if mp != nil {
		mp.projectionMu.Lock()
	}
	apply := func(r *store.AgentRecord) bool {
		if r.RestartAttempt == "" || attempt != "" && r.RestartAttempt != attempt {
			return false
		}
		// A late provider event may move the record back to running. Keep
		// its pending receipt attached until the next startup or manual send.
		if reason != unknownRestart {
			r.RestartAttempt = ""
		}
		if reason != "" && r.ArchivedAt == nil {
			restartError(r, reason)
		}
		return true
	}
	rec, changed, err := s.store.UpdateAgent(id, apply)
	if mp != nil {
		if changed {
			mp.mutateRecord(func(r *store.AgentRecord) { apply(r) })
		}
		mp.projectionMu.Unlock()
	}
	if changed && reason != "" {
		s.broadcastAgentUpdate(*rec)
	}
	return err
}
