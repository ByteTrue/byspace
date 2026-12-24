package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	agenttitle "github.com/ByteTrue/byspace/internal/agent/title"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// The schedule runner: what one fire of a schedule does. Ported from executeSchedule in the archived
// Node daemon's schedule/service.ts and the workspace hooks bootstrap.ts gives it.
//
//   - A heartbeat (agent target) sends the prompt to that agent as a system notification and waits
//     for the turn.
//   - A new-agent schedule creates a fresh workspace for every run — a new workspace on the directory
//     (local isolation) or a new BySpace worktree — starts an agent there with the schedule's
//     provider, model, mode and thinking, runs the prompt, and archives that run's workspace when it
//     is done (unless the schedule keeps it). The project's own workspaces are never touched.

// scheduleHooks connects the schedule service to this daemon.
func (s *Server) scheduleHooks() schedule.Hooks {
	return schedule.Hooks{
		Execute: s.executeScheduledRun,
		AgentLive: func(agentID string) bool {
			record, err := s.store.GetAgent(agentID)
			return err == nil && record != nil && record.ArchivedAt == nil
		},
		ArchiveWorkspace: func(workspaceID string) error {
			// Interrupted runs on startup: only archive isolated worktree run workspaces automatically;
			// local workspaces may be owned/reused by the user and must never be archived by restart cleanup.
			if ws, ok := s.workspaceRecord(workspaceID); !ok || ws.Kind != "worktree" {
				return nil
			}
			_, _ = s.archiveWorkspaces(context.Background(), []string{workspaceID}, time.Now().UTC().Format(time.RFC3339Nano))
			return nil
		},
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	}
}

// noteAgentArchived ends the heartbeats that target an agent once it is archived: they can never
// fire again. Node does this from the agent manager's archived callback.
func (s *Server) noteAgentArchived(agentID string) {
	if s.schedules == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	go func() {
		if _, err := s.schedules.CompleteForAgent(agentID); err != nil {
			fmt.Fprintf(os.Stderr, "failed to complete schedules for archived agent %s: %v\n", agentID, err)
		}
	}()
}

func (s *Server) executeScheduledRun(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
	if sched.Target.Type == "agent" {
		return s.executeHeartbeatRun(ctx, sched, run)
	}
	config := sched.Target.Config
	if sched.Target.Type != "new-agent" || config == nil {
		return schedule.ExecutionResult{}, fmt.Errorf("Schedule %s target changed during execution", sched.ID)
	}
	if err := assertScheduleCwdDirectory(config.Cwd); err != nil {
		return schedule.ExecutionResult{}, err
	}

	var ws *store.WorkspaceRecord
	var createdWorkspace bool
	var agentID *string
	defer func() {
		if ws == nil || !schedule.ShouldArchiveRunWorkspace(agentID, config.ArchiveOnFinish) {
			return
		}
		if createdWorkspace {
			// The run's own workspace, never the project's: the run created it, and it goes once the run
			// is over unless the schedule asked to keep it for inspection.
			_, _ = s.archiveWorkspaces(context.Background(), []string{ws.WorkspaceID}, time.Now().UTC().Format(time.RFC3339Nano))
			return
		}
		if agentID != nil {
			_ = s.archiveAgentByID(context.Background(), *agentID, "")
		}
	}()

	created, ownedByRun, err := s.createScheduleRunWorkspace(ctx, *config, sched.Prompt)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	ws = &created
	createdWorkspace = ownedByRun
	run.RecordWorkspace(ws.WorkspaceID, nil)

	mp, err := s.startScheduledAgent(sched, run.ID, *config, *ws)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	id := mp.recordSnapshot().ID
	agentID = &id
	run.RecordWorkspace(ws.WorkspaceID, agentID)

	canceled, err := s.runScheduledTurn(ctx, mp, sched.Prompt)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	if canceled {
		return schedule.ExecutionResult{}, fmt.Errorf("Scheduled agent %s was canceled", id)
	}
	if err := s.scheduledTurnError(mp); err != nil {
		return schedule.ExecutionResult{}, err
	}
	items := make([]sdk.TimelineItem, 0, len(mp.session.Timeline()))
	for _, entry := range visibleTimelineEntries(mp.session.Timeline()) {
		items = append(items, entry.Item)
	}
	return schedule.ExecutionResult{
		AgentID: agentID,
		Output:  scheduledRunOutput(mp.session.LastAssistantText(), items),
	}, nil
}

// executeHeartbeatRun prompts the schedule's agent with the fire notice and waits for the turn.
func (s *Server) executeHeartbeatRun(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
	agentID := sched.Target.AgentID
	record, err := s.store.GetAgent(agentID)
	if err != nil || record == nil {
		return schedule.ExecutionResult{}, schedule.TargetGoneError{Reason: fmt.Sprintf("Agent %s no longer exists", agentID)}
	}
	if record.ArchivedAt != nil {
		return schedule.ExecutionResult{}, schedule.TargetGoneError{Reason: fmt.Sprintf("Agent %s is archived", agentID)}
	}
	mp, err := s.ensureAgentLoaded(agentID)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	if turnID, _ := mp.session.ActiveTurn(); turnID != "" || mp.session.Status() == "running" {
		return schedule.ExecutionResult{}, fmt.Errorf("Agent %s already has an active run", agentID)
	}
	prompt := sdk.FormatSystemNotificationPrompt(scheduleFireBody(sched, run.ID))
	if _, err := s.runScheduledTurn(ctx, mp, prompt); err != nil {
		return schedule.ExecutionResult{}, err
	}
	if err := s.scheduledTurnError(mp); err != nil {
		return schedule.ExecutionResult{}, err
	}
	var output *string
	if last := strings.TrimSpace(mp.session.LastAssistantText()); last != "" {
		output = &last
	}
	return schedule.ExecutionResult{AgentID: &agentID, Output: output}, nil
}

// scheduleFireBody is what a heartbeat's agent reads: which schedule fired, then its prompt.
func scheduleFireBody(sched schedule.StoredSchedule, runID string) string {
	heading := fmt.Sprintf("Schedule fired (id=%s, run=%s).", sched.ID, runID)
	if sched.Name != nil && strings.TrimSpace(*sched.Name) != "" {
		heading = fmt.Sprintf("Schedule %q fired (id=%s, run=%s).", *sched.Name, sched.ID, runID)
	}
	return heading + "\n" + sched.Prompt
}

// assertScheduleCwdDirectory refuses a run whose directory is gone: permanent, so the schedule ends.
func assertScheduleCwdDirectory(cwd string) error {
	info, err := os.Stat(cwd)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return schedule.TargetGoneError{Reason: fmt.Sprintf("Working directory %s no longer exists", cwd)}
		}
		return err
	}
	if !info.IsDir() {
		return schedule.TargetGoneError{Reason: fmt.Sprintf("Working directory %s is not a directory", cwd)}
	}
	return nil
}

// createScheduleRunWorkspace resolves or creates the workspace one run works in, reporting
// whether this run created a fresh workspace (true) or reused an existing active one (false).
func (s *Server) createScheduleRunWorkspace(ctx context.Context, config schedule.TargetConfig, prompt string) (store.WorkspaceRecord, bool, error) {
	firstAgentContext := map[string]any{"prompt": prompt}
	if config.Isolation == "worktree" {
		ws, _, err := s.createWorktreeWorkspace(ctx, config.Cwd, workspace.WorktreeIntentInput{}, firstAgentContext)
		if err != nil {
			return store.WorkspaceRecord{}, false, err
		}
		return ws, true, nil
	}
	if existing, ok := s.findActiveWorkspaceByDirectory(config.Cwd); ok {
		return existing, false, nil
	}
	prj, ws, err := s.createWorkspaceForDirectory(config.Cwd, "")
	if err != nil {
		var conflict *store.WorkspaceConflictError
		if errors.As(err, &conflict) && conflict.ExistingWorkspaceID != "" {
			if existing, ok := s.workspaceRecord(conflict.ExistingWorkspaceID); ok && existing.ArchivedAt == nil {
				return existing, false, nil
			}
		}
		return store.WorkspaceRecord{}, false, err
	}
	s.adoptWorktreePlacement(ctx, &ws)
	s.announceProject(prj)
	s.broadcastWorkspaceUpsertStatus(ws, prj, createdWorkspaceStatusOverride(firstAgentContext))
	return ws, true, nil
}

func (s *Server) findActiveWorkspaceByDirectory(cwd string) (store.WorkspaceRecord, bool) {
	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		return store.WorkspaceRecord{}, false
	}
	for _, ws := range workspaces {
		if ws.ArchivedAt == nil && pathutil.AreEquivalent(ws.Cwd, cwd) {
			return ws, true
		}
	}
	return store.WorkspaceRecord{}, false
}

// startScheduledAgent creates the run's agent with the schedule's config.
//
// Ported from the createAgent call in executeSchedule: the run is unattended (so with no mode named
// it starts in the provider's unattended mode), titled from the schedule, and labelled with the
// schedule and run it belongs to.
func (s *Server) startScheduledAgent(sched schedule.StoredSchedule, runID string, config schedule.TargetConfig, ws store.WorkspaceRecord) (*managedPi, error) {
	provider := strings.TrimSpace(config.Provider)
	var requestedMode *string
	if mode := strings.TrimSpace(config.ModeID); mode != "" {
		requestedMode = &mode
	}
	resolvedMode, err := s.resolveAgentMode(s.backgroundContext(), provider, ws.Cwd, requestedMode, nil, true)
	if err != nil {
		return nil, err
	}

	var title *string
	titles := agenttitle.Resolve(derefOr(config.Title, ""), sched.Prompt)
	if titles.Explicit != "" {
		explicit := titles.Explicit
		title = &explicit
	} else if titles.Provisional != "" {
		provisional := titles.Provisional
		title = &provisional
	}
	optional := func(value string) *string {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return &trimmed
		}
		return nil
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{
		ID:             newAgentID(),
		Provider:       provider,
		Cwd:            ws.Cwd,
		WorkspaceID:    ws.WorkspaceID,
		CreatedAt:      now,
		UpdatedAt:      now,
		Title:          title,
		ManualTitleSet: titles.Explicit != "",
		Labels: map[string]string{
			"byspace.schedule-id":  sched.ID,
			"byspace.schedule-run": runID,
		},
		LastStatus: "idle",
		LastModeID: resolvedMode,
		Config: &store.AgentConfig{
			Model:            optional(config.Model),
			ThinkingOptionID: optional(config.ThinkingOptionID),
			ModeID:           resolvedMode,
			SystemPrompt:     config.SystemPrompt,
			ProviderOptions:  config.ProviderOptions,
			FeatureValues:    config.FeatureValues,
		},
	}
	mp, err := s.startOrGetPiAgent(rec)
	if err != nil {
		return nil, err
	}
	record := mp.recordSnapshot()
	if err := s.store.UpsertAgent(record); err != nil {
		return nil, err
	}
	s.broadcastAgentUpdate(record)
	if !record.ManualTitleSet && strings.TrimSpace(sched.Prompt) != "" {
		s.scheduleAgentAutoName(record, sched.Prompt)
	}
	return mp, nil
}

// runScheduledTurn submits a prompt the way a user message is submitted and waits for the turn to
// end. It reports whether the turn was canceled.
func (s *Server) runScheduledTurn(ctx context.Context, mp *managedPi, text string) (bool, error) {
	var canceled atomic.Bool
	unsubscribe := mp.session.OnEvent(func(ev map[string]any) {
		if eventType, _ := ev["type"].(string); eventType == "byspace_turn_canceled" {
			canceled.Store(true)
		}
	})
	defer unsubscribe()

	stampedAt := time.Now().UTC().Format(time.RFC3339Nano)
	record := mp.recordSnapshot()
	_, updated, persistErr := s.store.UpdateAgent(record.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != record.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.UpdatedAt = stampedAt
		rec.LastUserMessageAt = &stampedAt
		return true
	})
	if persistErr != nil || !updated {
		if persistErr == nil {
			persistErr = errors.New("scheduled agent record changed before send")
		}
		return false, persistErr
	}
	s.mu.Lock()
	record = mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.UpdatedAt = stampedAt
		rec.LastUserMessageAt = &stampedAt
	})
	s.mu.Unlock()

	optimisticMessageID := newMessageID()
	mp.session.SetNextOptimisticMessageID(optimisticMessageID)
	// Admitted until the run has started: a sweep that lands between the load and the provider
	// taking the prompt must not collect a runtime that is about to run.
	if !s.holdPromptAdmission(mp) {
		return false, errIdleRestartCommitted
	}
	if err := s.promptSession(ctx, mp, text, nil); err != nil {
		s.releasePromptAdmission(mp)
		return false, err
	}
	s.appendSubmittedPromptRow(record, mp.session, optimisticMessageID, text)
	runStartErr := s.waitForRunStart(ctx, record.ID, record.Provider)
	s.releasePromptAdmission(mp)
	if runStartErr != nil {
		return false, runStartErr
	}
	status := mp.session.Status()
	scheduledNow := time.Now().UTC().Format(time.RFC3339Nano)
	scheduledStatus := resolveAgentStatus(mp.recordSnapshot().LastStatus, status)
	_, updatedStatus, statusErr := s.store.UpdateAgent(record.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != record.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.LastStatus = scheduledStatus
		rec.UpdatedAt = scheduledNow
		return true
	})
	if statusErr != nil {
		slog.Warn("could not save scheduled agent status", "agentId", record.ID, "error", statusErr)
	} else if updatedStatus {
		s.mu.Lock()
		record = mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.LastStatus = scheduledStatus
			rec.UpdatedAt = scheduledNow
		})
		s.mu.Unlock()
	}

	if err := mp.session.WaitForFinish(ctx); err != nil {
		if errors.Is(err, providers.ErrACPTurnCanceled) {
			return true, nil
		}
		return false, err
	}
	return canceled.Load(), nil
}

// scheduledTurnError is the failure a finished scheduled turn reports: parked on a permission, or
// ended in error.
func (s *Server) scheduledTurnError(mp *managedPi) error {
	sessionStatus := mp.session.Status()
	s.mu.Lock()
	record := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.LastStatus = resolveAgentStatus(rec.LastStatus, sessionStatus)
	})
	s.mu.Unlock()
	status := record.LastStatus
	agentID := record.ID
	if len(mp.session.PendingPermissions()) > 0 {
		return fmt.Errorf("Scheduled agent %s is waiting for permission", agentID)
	}
	if status == "error" {
		if last := strings.TrimSpace(mp.session.LastAssistantText()); last != "" {
			return errors.New(last)
		}
		return fmt.Errorf("Scheduled agent %s failed", agentID)
	}
	return nil
}
