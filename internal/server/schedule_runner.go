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

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	agenttitle "github.com/ByteTrue/byspace/internal/agent/title"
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
		AgentLive: func(agentID string) (bool, error) {
			record, err := s.store.GetAgent(agentID)
			return record != nil && record.ArchivedAt == nil, err
		},
		ArchiveWorkspace: func(claim schedule.InterruptedWorkspace) error {
			op := s.newWorkspaceOperation(archiveOperation, []string{claim.WorkspaceID}, false)
			op.interrupted = &claim
			result := s.queueWorkspaceOperation(context.Background(), op, "")()
			return errors.Join(result.err, result.shutdownErr)
		},
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	}
}

// Local runs can share a managed worktree. Only the persisted run binding
// authorizes a record-only archive, regardless of the checkout kind.
func matchesInterruptedWorkspace(claim schedule.InterruptedWorkspace, ws store.WorkspaceRecord, records []store.WorkspaceRecord) bool {
	if claim.Isolation == "worktree" {
		return ws.Kind == "worktree" && !ws.IsScheduledLocalRun()
	}
	if !ws.IsScheduledLocalRun() || ws.ScheduledRunID != claim.RunID {
		return false
	}
	for _, other := range records {
		if other.WorkspaceID != ws.WorkspaceID && other.ScheduledRunID == claim.RunID {
			return false
		}
	}
	return true
}

// The Agent can be durable just before its ID reaches the receipt. Leave the
// Workspace active if the archive plan would also affect another session.
func matchesInterruptedAgents(claim schedule.InterruptedWorkspace, agents []store.AgentRecord) bool {
	if len(agents) > 1 {
		return false
	}
	for _, agent := range agents {
		sameSchedule := agent.Labels["byspace.schedule-id"] == claim.ScheduleID
		sameRun := agent.Labels["byspace.schedule-run"] == claim.RunID
		sameAgent := claim.AgentID == nil || agent.ID == *claim.AgentID
		if !sameSchedule || !sameRun || !sameAgent {
			return false
		}
	}
	return true
}

// noteAgentArchived ends the heartbeats that target an agent once it is archived: they can never
// fire again. Node does this from the agent manager's archived callback.
func (s *Server) noteAgentArchived(agentID string) {
	if s.schedules == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	s.startBackgroundTask(func() {
		if _, err := s.schedules.CompleteForAgent(agentID); err != nil {
			fmt.Fprintf(os.Stderr, "failed to complete schedules for archived agent %s: %v\n", agentID, err)
		}
	})
}

func (s *Server) cleanupScheduledWorkspace(workspaceID string) *string {
	left, archiveErr := s.archiveWorkspaces(context.Background(), []string{workspaceID}, time.Now().UTC().Format(time.RFC3339Nano))
	// Teardown errors can include arbitrary command text and output.
	// Keep the receipt actionable without copying either into history.
	var message string
	switch {
	case archiveErr != nil:
		message = fmt.Sprintf("Workspace %s cleanup failed. Check the archive state and active sessions before retrying cleanup.", workspaceID)
	case left != nil && strings.HasPrefix(left.Reason, "teardown"):
		message = fmt.Sprintf("Workspace %s worktree retained. Check the teardown commands in byspace.json before retrying cleanup.", workspaceID)
	case left != nil:
		message = fmt.Sprintf("Workspace %s worktree retained. Check its ownership and local changes before retrying cleanup.", workspaceID)
	default:
		return nil
	}
	return &message
}

func (s *Server) executeScheduledRun(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (result schedule.ExecutionResult, err error) {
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

	ws, err := s.createScheduleRunWorkspace(ctx, *config, sched.Prompt, run.ID)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	var agentID *string
	defer func() {
		if schedule.ShouldArchiveRunWorkspace(agentID, config.ArchiveOnFinish) {
			result.CleanupError = s.cleanupScheduledWorkspace(ws.WorkspaceID)
		}
	}()

	if err := run.RecordWorkspace(ws.WorkspaceID, nil); err != nil {
		// Without a durable link, schedule history cannot check a Workspace grant.
		slog.Error("failed to bind schedule workspace", "run", run.ID, "error", err)
		return schedule.ExecutionResult{}, fmt.Errorf("could not record workspace for run %s", run.ID)
	}

	mp, err := s.startScheduledAgent(sched, run.ID, *config, ws)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	id := mp.recordSnapshot().ID
	if err := run.RecordWorkspace(ws.WorkspaceID, &id); err != nil {
		return schedule.ExecutionResult{}, fmt.Errorf("record agent %s for run %s: %w", id, run.ID, err)
	}

	// Only a durably associated Agent is eligible to be kept after the run.
	agentID = &id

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

func heartbeatTarget(rec *store.AgentRecord) bool {
	return rec != nil && !rec.Internal && rec.ArchivedAt == nil &&
		!isClientHiddenAgent(*rec) && !agentlabels.IsChiefSession(rec.Labels)
}

// executeHeartbeatRun prompts the schedule's agent with the fire notice and waits for the turn.
func (s *Server) executeHeartbeatRun(ctx context.Context, sched schedule.StoredSchedule, run schedule.RunHandle) (schedule.ExecutionResult, error) {
	agentID := sched.Target.AgentID
	record, err := s.store.GetAgent(agentID)
	if err != nil {
		return schedule.ExecutionResult{}, fmt.Errorf("read heartbeat target: %w", err)
	}
	if record == nil {
		return schedule.ExecutionResult{}, schedule.TargetGoneError{Reason: fmt.Sprintf("Agent %s no longer exists", agentID)}
	}
	if record.ArchivedAt != nil {
		return schedule.ExecutionResult{}, schedule.TargetGoneError{Reason: fmt.Sprintf("Agent %s is archived", agentID)}
	}
	if !heartbeatTarget(record) {
		return schedule.ExecutionResult{}, schedule.TargetGoneError{Reason: "Heartbeat requires an ordinary Agent"}
	}
	mp, err := s.admitPrompt(agentID)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}
	messageID := newMessageID()
	err = s.startHeartbeat(ctx, mp, sched, run, messageID)
	s.releasePromptAdmission(mp)
	if err != nil {
		return schedule.ExecutionResult{}, err
	}

	// A manual interrupt can start another turn before this waiter wakes.
	// Never attribute that turn's output or failure to the Heartbeat.
	outcome := mp.waitTurn(ctx, turnSelector{MessageID: messageID})
	if outcome.state != turnCompleted {
		if outcome.problem == "" {
			return schedule.ExecutionResult{}, fmt.Errorf("Heartbeat turn %s", outcome.state)
		}
		return schedule.ExecutionResult{}, fmt.Errorf("Heartbeat turn %s: %s", outcome.state, outcome.problem)
	}
	var output *string
	for _, entry := range mp.runtimeTimeline() {
		if entry.TurnID == outcome.id && entry.Item.Type == "assistant_message" {
			if last := strings.TrimSpace(entry.Item.Text); last != "" {
				output = &last
			}
		}
	}
	return schedule.ExecutionResult{AgentID: &agentID, Output: output}, nil
}

func (s *Server) startHeartbeat(ctx context.Context, mp *managedAgent, sched schedule.StoredSchedule, run schedule.RunHandle, messageID string) error {
	// A scheduled prompt must neither interrupt nor steer. Reserve the same
	// transition as a manual send before examining the provider's idle state.
	change := new(turnTransition)
	if !mp.transition.CompareAndSwap(nil, change) {
		return errors.New("agent turn change in progress")
	}
	defer mp.transition.CompareAndSwap(change, nil)
	if turnID, _ := mp.session.ActiveTurn(); turnID != "" || mp.session.Status() == "running" || len(mp.session.PendingPermissions()) > 0 {
		return fmt.Errorf("Agent %s already has an active run or pending approval", sched.Target.AgentID)
	}
	text := sdk.FormatSystemNotificationPrompt(scheduleFireBody(sched, run.ID))
	mp.session.SetNextOptimisticMessageID(messageID)
	rec, err := s.claimHeartbeat(ctx, mp, run, sched.Target.AgentID)
	if err != nil {
		mp.session.SetNextOptimisticMessageID("")
		return err
	}
	change.prompting.Store(true)
	if err := s.promptSession(ctx, mp, text, nil, messageID); err != nil {
		return err
	}
	s.appendSubmittedPromptRow(rec, mp.session, messageID, text)
	return nil
}

// Serialize the durable handoff with archive, but never hold the lifecycle
// gate while waiting for a provider or a turn to finish.
func (s *Server) claimHeartbeat(ctx context.Context, mp *managedAgent, run schedule.RunHandle, id string) (store.AgentRecord, error) {
	defer s.beginLifecycleMutation(id)()
	if err := ctx.Err(); err != nil {
		return store.AgentRecord{}, err
	}
	target, err := s.store.GetAgent(id)
	if err != nil {
		return store.AgentRecord{}, err
	}
	if !heartbeatTarget(target) {
		return store.AgentRecord{}, schedule.TargetGoneError{Reason: "Heartbeat target no longer available"}
	}
	snapshot, ok := s.snapshotAgentRuntime(id)
	if !ok || snapshot.runtime != mp || snapshot.runtimeClosing || snapshot.serverClosing ||
		snapshot.idleRestartCommitted || snapshot.admittedPrompts != 1 || snapshot.settlingTurns != 0 {
		return store.AgentRecord{}, errors.New("heartbeat target is busy or changed")
	}
	rec := snapshot.agentRecord
	if target.WorkspaceID != rec.WorkspaceID || target.Cwd != rec.Cwd {
		return store.AgentRecord{}, errors.New("heartbeat target workspace changed")
	}
	if turn, _ := mp.session.ActiveTurn(); turn != "" || mp.session.Status() != "idle" || len(mp.session.PendingPermissions()) > 0 {
		return store.AgentRecord{}, errors.New("heartbeat target is not idle")
	}
	// A held queue can look idle even though a user has reserved the next turn.
	queue, err := s.store.ReadAgentQueue(id)
	if err != nil {
		return store.AgentRecord{}, err
	}
	if len(queue.Items) != 0 {
		return store.AgentRecord{}, errors.New("heartbeat target has pending messages")
	}
	if err := run.RecordWorkspace(rec.WorkspaceID, &id); err != nil {
		return store.AgentRecord{}, err
	}
	return s.stampAgentPrompt(mp)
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

func (s *Server) createScheduleRunWorkspace(ctx context.Context, config schedule.TargetConfig, prompt, runID string) (store.WorkspaceRecord, error) {
	firstAgentContext := &workspaceFirstAgent{Prompt: prompt}
	if config.Isolation == "worktree" {
		ws, _, err := s.createWorktreeWorkspace(ctx, config.Cwd, workspace.WorktreeIntentInput{}, firstAgentContext)
		return ws, err
	}
	var project store.ProjectRecord
	var ws store.WorkspaceRecord
	err := s.withWorktreeLifecycle(config.Cwd, func() error {
		var err error
		project, ws, err = s.store.CreateScheduledLocalWorkspaceWithProject(config.Cwd, runID)
		return err
	})
	if err != nil {
		return store.WorkspaceRecord{}, err
	}
	if project.ProjectID != "" {
		s.announceProject(project)
	}
	s.broadcastWorkspaceUpsertStatus(ws, project, createdWorkspaceStatusOverride(firstAgentContext))
	return ws, nil
}

// startScheduledAgent creates the run's agent with the schedule's config.
//
// Ported from the createAgent call in executeSchedule: the run is unattended (so with no mode named
// it starts in the provider's unattended mode), titled from the schedule, and labelled with the
// schedule and run it belongs to.
func (s *Server) startScheduledAgent(sched schedule.StoredSchedule, runID string, config schedule.TargetConfig, ws store.WorkspaceRecord) (*managedAgent, error) {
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
	mp, err := s.registerRunAgent(rec, ws)
	if err != nil {
		return nil, err
	}
	record := mp.recordSnapshot()
	s.broadcastAgentUpdate(record)
	if !record.ManualTitleSet && strings.TrimSpace(sched.Prompt) != "" {
		s.scheduleAgentAutoName(record, sched.Prompt)
	}
	return mp, nil
}

// A Workspace can be archived while its provider is starting. An archive
// planned before the Agent write either commits first or sees changed targets.
// Later archives wait for registration through the Agent lifecycle gate.
func (s *Server) registerRunAgent(rec store.AgentRecord, ws store.WorkspaceRecord) (*managedAgent, error) {
	if !ws.IsScheduledLocalRun() {
		return s.startNewAgent(rec)
	}
	release := s.beginLifecycleMutation(rec.ID)
	mp, err := s.startNewAgent(rec)
	release()
	if err != nil {
		return nil, err
	}
	current, ok, err := s.queries().workspaceRecord(ws.WorkspaceID)
	active := ok && current.ArchivedAt == nil && current.ScheduledRunID == ws.ScheduledRunID
	if err == nil && active {
		return mp, nil
	}
	shutdownErr := s.archiveAgentByID(context.Background(), rec.ID, "")
	return nil, errors.Join(errors.New("scheduled workspace unavailable during Agent launch"), err, shutdownErr)
}

// runScheduledTurn submits a prompt the way a user message is submitted and waits for the turn to
// end. It reports whether the turn was canceled.
func (s *Server) runScheduledTurn(ctx context.Context, mp *managedAgent, text string) (bool, error) {
	var canceled atomic.Bool
	unsubscribe := mp.session.OnEvent(func(ev map[string]any) {
		if eventType, _ := ev["type"].(string); eventType == "byspace_turn_canceled" {
			canceled.Store(true)
		}
	})
	defer unsubscribe()

	record, persistErr := s.stampAgentPrompt(mp)
	if persistErr != nil {
		return false, persistErr
	}

	optimisticMessageID := newMessageID()
	mp.session.SetNextOptimisticMessageID(optimisticMessageID)
	// Admitted until the run has started: a sweep that lands between the load and the provider
	// taking the prompt must not collect a runtime that is about to run.
	if !s.holdPromptAdmission(mp) {
		return false, errIdleRestartCommitted
	}
	if err := s.promptSession(ctx, mp, text, nil, ""); err != nil {
		s.releasePromptAdmission(mp)
		return false, err
	}
	s.appendSubmittedPromptRow(record, mp.session, optimisticMessageID, text)
	runStartErr := s.waitForRunStart(ctx, record.ID, record.Provider)
	s.releasePromptAdmission(mp)
	if runStartErr != nil {
		return false, runStartErr
	}
	owner := mp.recordSnapshot()
	status := resolveAgentStatus(owner.LastStatus, mp.session.Status())
	scheduledNow := time.Now().UTC().Format(time.RFC3339Nano)
	_, statusErr := s.projectSessionUpdate(mp, owner, func(rec *store.AgentRecord) {
		if rec.LastStatus == owner.LastStatus {
			rec.LastStatus = status
			rec.UpdatedAt = laterRFC3339(rec.UpdatedAt, scheduledNow)
		}
	})
	if statusErr != nil {
		slog.Warn("could not save scheduled agent status", "agentId", record.ID, "error", statusErr)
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
func (s *Server) scheduledTurnError(mp *managedAgent) error {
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
