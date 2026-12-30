package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	agenttitle "github.com/ByteTrue/byspace/internal/agent/title"
	"github.com/ByteTrue/byspace/internal/store"
)

type createAgentImage struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type createAgentRequest struct {
	mcpSubscribe    *bool
	BadToolPolicy   json.RawMessage       `json:"toolPolicy,omitempty"`
	LaunchSelection *launchSelection      `json:"launchSelection"`
	AgentProfile    string                `json:"agentProfile"`
	RequestID       string                `json:"requestId"`
	WorkspaceID     string                `json:"workspaceId"`
	InitialPrompt   *string               `json:"initialPrompt"`
	MessageID       string                `json:"messageId"`
	IdempotencyKey  string                `json:"idempotencyKey"`
	CallerAgentID   string                `json:"callerAgentId"`
	WorktreeName    string                `json:"worktreeName"`
	Worktree        *agentWorktreeRequest `json:"worktree"`
	OutputSchema    any                   `json:"outputSchema"`
	AutoArchive     any                   `json:"autoArchive"`
	Env             map[string]string     `json:"env"`
	Images          []createAgentImage    `json:"images"`
	Attachments     []promptAttachment    `json:"attachments"`
	Labels          map[string]string     `json:"labels"`
	Background      *bool                 `json:"background"`
	Config          createAgentConfig     `json:"config"`
}

type createAgentCommandResult struct {
	Snapshot store.AgentRecord
	Existing bool
}

func (c *commandPort) createAgent(ctx context.Context, req createAgentRequest) (createAgentCommandResult, error) {
	s := c.s
	execution, err := req.toolExecution()
	if err != nil {
		return createAgentCommandResult{}, err
	}
	cwd := strings.TrimSpace(req.Config.Cwd)

	var reviewKey *string
	caller := strings.TrimSpace(req.CallerAgentID)
	if parentID := cmp.Or(caller, strings.TrimSpace(req.Labels[ParentAgentIDLabel])); parentID != "" {
		if parent := s.findAgentRecord(parentID); parent != nil {
			if dir := strings.TrimSpace(parent.Cwd); caller != "" && dir != "" {
				cwd = resolveChildCwd(dir, cwd)
			}
			if agentlabels.IsChiefSession(parent.Labels) {
				reviewKey = s.chief.reviewDestination(*parent)
			}
		}
	}

	const defaultCreateProvider = "pi"
	if req.LaunchSelection != nil && req.LaunchSelection.Provider == nil {
		req.LaunchSelection.Provider = new(defaultCreateProvider)
	}
	if err := s.prepareAgentLaunch(ctx, &req.Config, req.AgentProfile, req.LaunchSelection, cwd, req.WorkspaceID, req.CallerAgentID); err != nil {
		return createAgentCommandResult{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) != "" {
		if existing, ok := s.lookupIdempotentAgent(req.IdempotencyKey); ok {
			if execution != "" && (toolExecution(existing) != execution ||
				existing.Provider != strings.TrimSpace(derefOr(req.Config.Provider, "")) ||
				(req.WorkspaceID != "" && existing.WorkspaceID != req.WorkspaceID)) {
				return createAgentCommandResult{}, errors.New("tool policy does not match the existing Agent")
			}
			return createAgentCommandResult{Snapshot: existing, Existing: true}, nil
		}
	}

	var launch *agentWorktreeLaunch
	fail := func(err error) error {
		if launch != nil {
			if cleanupErr := s.rollbackAgentWorktree(context.WithoutCancel(ctx), launch); cleanupErr != nil {
				err = fmt.Errorf("%w (check worktree %s: %v)", err, launch.path, cleanupErr)
			}
		}
		return err
	}

	var ws *store.WorkspaceRecord
	if (req.Worktree != nil && strings.TrimSpace(req.Worktree.Mode) != "") || strings.TrimSpace(req.WorktreeName) != "" {
		var err error
		launch, err = s.createAgentWorktree(ctx, cwd, req.Worktree, req.WorktreeName)
		if err != nil {
			return createAgentCommandResult{}, fail(err)
		}
		cwd = launch.path
		ws = &launch.workspace
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if absCwd, err := filepath.Abs(cwd); err == nil {
		cwd = absCwd
	}

	if explicit := strings.TrimSpace(req.WorkspaceID); explicit != "" {
		ws = s.findWorkspaceRecord(explicit)
		if ws == nil || ws.ArchivedAt != nil {
			return createAgentCommandResult{}, fail(fmt.Errorf("unknown workspace: %s", explicit))
		}
		if launch == nil && strings.TrimSpace(req.Config.Cwd) == "" {
			cwd = ws.Cwd
		}
	}
	if ws == nil {
		_, inferred, ensureErr := s.ensureWorkspaceForCwd(cwd)
		if ensureErr != nil {
			return createAgentCommandResult{}, fail(ensureErr)
		}
		inferredCopy := inferred
		ws = &inferredCopy
	}
	isHomeWs := false
	if ws != nil {
		for _, lbl := range ws.Labels {
			if lbl == store.HomeWorkspaceLabel {
				isHomeWs = true
				break
			}
		}
	}
	provider := strings.TrimSpace(derefOr(req.Config.Provider, ""))
	if isHomeWs && s.chief != nil {
		chiefCfg := s.chief.loadConfig()
		if provider == "" {
			provider = chiefCfg.Provider
		}
		if (req.Config.Model == nil || strings.TrimSpace(*req.Config.Model) == "") && strings.TrimSpace(chiefCfg.Model) != "" {
			m := strings.TrimSpace(chiefCfg.Model)
			req.Config.Model = &m
		}
		if (req.Config.ThinkingOptionID == nil || strings.TrimSpace(*req.Config.ThinkingOptionID) == "") && strings.TrimSpace(chiefCfg.Thinking) != "" {
			t := strings.TrimSpace(chiefCfg.Thinking)
			req.Config.ThinkingOptionID = &t
		}
		if (req.Config.ModeID == nil || strings.TrimSpace(*req.Config.ModeID) == "") && strings.TrimSpace(chiefCfg.Mode) != "" {
			mode := strings.TrimSpace(chiefCfg.Mode)
			req.Config.ModeID = &mode
		}
	}
	if provider == "" {
		provider = defaultCreateProvider
	}
	if isHomeWs {
		if _, err := s.validateChiefProvider(provider); err != nil {
			return createAgentCommandResult{}, fail(err)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agentID := newAgentID()
	derived := agenttitle.Resolve(derefOr(req.Config.Title, ""), derefOr(req.InitialPrompt, ""))
	var title *string
	if derived.Explicit != "" {
		explicit := derived.Explicit
		title = &explicit
	} else if derived.Provisional != "" {
		provisional := derived.Provisional
		title = &provisional
	}

	agentLabels := agentlabels.StripReserved(req.Labels)
	for key := range agentLabels {
		if key == ParentAgentIDLabel || strings.HasPrefix(key, OpenAgentTabLabelPrefix) {
			continue
		}
		if strings.HasPrefix(key, "byspace.") {
			delete(agentLabels, key)
		}
	}
	if autoArchive, ok := req.AutoArchive.(bool); ok {
		agentLabels["byspace.auto-archive"] = map[bool]string{true: "true", false: "false"}[autoArchive]
	}
	if raw, ok := agentLabels[ParentAgentIDLabel]; ok && strings.TrimSpace(raw) == "" {
		delete(agentLabels, ParentAgentIDLabel)
	}
	var callerPtr *string
	if caller != "" {
		callerPtr = &caller
		agentLabels[ParentAgentIDLabel] = caller
	}

	resolveMode := s.resolveAgentMode
	if req.AgentProfile != "" {
		resolveMode = s.resolveProfileAgentMode
	}
	resolvedMode, modeErr := resolveMode(ctx, provider, cwd, req.Config.ModeID, callerPtr, false)
	if modeErr != nil {
		return createAgentCommandResult{}, fail(modeErr)
	}

	rec := store.AgentRecord{
		ID:             agentID,
		Provider:       provider,
		Cwd:            cwd,
		WorkspaceID:    ws.WorkspaceID,
		CreatedAt:      now,
		UpdatedAt:      now,
		Title:          title,
		ManualTitleSet: derived.Explicit != "",
		Labels:         agentLabels,
		LastStatus:     "idle",
		LastModeID:     resolvedMode,
		ParentAgentID:  callerPtr,
		ChiefReviewKey: reviewKey,
		Background:     req.Background != nil && *req.Background,
		Config: &store.AgentConfig{
			ToolExecution:    execution,
			Model:            req.Config.Model,
			ThinkingOptionID: req.Config.ThinkingOptionID,
			ModeID:           resolvedMode,
			SystemPrompt:     req.Config.SystemPrompt,
			ProviderOptions:  req.Config.ProviderOptions,
			FeatureValues:    req.Config.FeatureValues,
			MCPServers:       stripInternalAgentMCPServer(req.Config.MCPServers),
			Env:              req.Env,
		},
	}

	mp, err := s.startNewAgent(rec)
	if err != nil {
		return createAgentCommandResult{}, fail(err)
	}

	// Apply the attachment preference before even a synchronous first
	// turn can send a completion report.
	if req.mcpSubscribe != nil {
		action := "add"
		if !*req.mcpSubscribe {
			action = "remove"
		}
		if _, err := s.mcpSubscriptionChange(ctx, agentID, action); err != nil {
			s.discardCreatedAgent(mp, rec.ID)
			return createAgentCommandResult{}, fail(err)
		}
	}
	if req.InitialPrompt != nil && (strings.TrimSpace(*req.InitialPrompt) != "" || len(req.Images) > 0 || len(req.Attachments) > 0) {
		if req.OutputSchema != nil {
			setter, ok := mp.session.(providers.OutputSchemaSetter)
			if !ok {
				s.discardCreatedAgent(mp, rec.ID)
				return createAgentCommandResult{}, fail(fmt.Errorf("provider %q cannot honour an output schema", rec.Provider))
			}
			if err := setter.SetNextOutputSchema(req.OutputSchema); err != nil {
				s.discardCreatedAgent(mp, rec.ID)
				return createAgentCommandResult{}, fail(err)
			}
		}
		initialOptimisticMessageID := normalizeOptimisticMessageID(req.MessageID)
		mp.session.SetNextOptimisticMessageID(initialOptimisticMessageID)
		createdImages := make([]pi.ImageContent, 0, len(req.Images))
		for _, img := range req.Images {
			if img.Data == "" {
				continue
			}
			createdImages = append(createdImages, pi.ImageContent{Type: "image", Data: img.Data, MimeType: img.MimeType})
		}
		createdText := appendAttachmentHints(*req.InitialPrompt, req.Attachments)
		if s.chief != nil {
			s.chief.OnWebPromptSubmitted(mp.recordSnapshot(), createdText)
		}
		promptErr := errIdleRestartCommitted
		if s.holdPromptAdmission(mp) {
			promptErr = s.promptSession(ctx, mp, createdText, createdImages, initialOptimisticMessageID)
			s.releasePromptAdmission(mp)
		}
		if promptErr != nil {
			if req.mcpSubscribe != nil {
				promptErr = errors.Join(promptErr, s.discardCreationSubscription(mcpCallerAgentIDFromContext(ctx), rec))
			}
			s.discardCreatedAgent(mp, rec.ID)
			return createAgentCommandResult{}, fail(promptErr)
		}
		s.appendSubmittedPromptRow(mp.recordSnapshot(), mp.session, initialOptimisticMessageID, createdText)
		createdRec := mp.recordSnapshot()
		createdStatus := resolveAgentStatus(createdRec.LastStatus, mp.session.Status())
		createdNow := time.Now().UTC().Format(time.RFC3339Nano)
		_, createdUpdated, createdErr := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
			if rec.Provider != createdRec.Provider || rec.ArchivedAt != nil {
				return false
			}
			rec.LastStatus = createdStatus
			rec.UpdatedAt = createdNow
			return true
		})
		if createdErr != nil {
			slog.Warn("could not save new agent turn status", "agentId", agentID, "error", createdErr)
		} else if createdUpdated {
			mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = createdStatus
				rec.UpdatedAt = createdNow
			})
		}
		s.rememberIdempotentAgent(req.IdempotencyKey, agentID)
	}

	createdSnapshot := mp.recordSnapshot()
	s.broadcastAgentUpdate(createdSnapshot)
	// Naming uses a separate metadata session which cannot inherit this guard.
	if execution == "" && req.InitialPrompt != nil && strings.TrimSpace(*req.InitialPrompt) != "" {
		if !createdSnapshot.ManualTitleSet {
			s.scheduleAgentAutoName(createdSnapshot, *req.InitialPrompt)
		} else if ws := s.findWorkspaceRecord(createdSnapshot.WorkspaceID); ws != nil && ws.BranchAutoNameEligible {
			s.scheduleWorktreeBranchAutoName(*ws, workspaceFirstAgent{Prompt: *req.InitialPrompt})
		}
	}
	return createAgentCommandResult{Snapshot: createdSnapshot}, nil
}

type sendAgentMessageRequest struct {
	queued             *queueAttempt
	recovery           bool
	RequestID          string                   `json:"requestId"`
	AgentID            string                   `json:"agentId"`
	Text               string                   `json:"text"`
	Prompt             string                   `json:"prompt"`
	MessageID          string                   `json:"messageId"`
	ActiveTurnBehavior string                   `json:"activeTurnBehavior"`
	ProviderSwitch     *providerSwitchSelection `json:"providerSwitch"`
	Images             []createAgentImage       `json:"images"`
	Attachments        []promptAttachment       `json:"attachments"`
}

func (c *commandPort) sendAgentMessage(ctx context.Context, req sendAgentMessageRequest, chiefActor string) (bool, error) {
	s := c.s
	text := req.Text
	if text == "" {
		text = req.Prompt
	}
	optimisticMessageID := resolveOptimisticMessageID(req.MessageID, newMessageID())

	images := make([]pi.ImageContent, 0, len(req.Images))
	for _, img := range req.Images {
		if img.Data == "" {
			continue
		}
		images = append(images, pi.ImageContent{Type: "image", Data: img.Data, MimeType: img.MimeType})
	}
	text = appendAttachmentHints(text, req.Attachments)

	track := req.queued == nil && normalizeOptimisticMessageID(req.MessageID) != ""
	if track {
		rawContent, err := json.Marshal([]any{text, images, req.Attachments, req.ProviderSwitch})
		if err != nil {
			return false, err
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(rawContent))
		accepted, err := s.store.ReserveDelivery(req.AgentID, optimisticMessageID, digest)
		if err != nil {
			return false, err
		}
		if accepted {
			return true, nil
		}
		defer func() {
			if track {
				if err := s.store.FinishDelivery(req.AgentID, optimisticMessageID, false); err != nil {
					slog.Warn("could not release pending message receipt", "error", err)
				}
			}
		}()
	}

	record, readErr := s.store.GetAgent(req.AgentID)
	if readErr == nil && record != nil && record.Rewind != nil {
		return false, store.ErrRewindPending
	}
	if readErr == nil && record != nil && record.ArchivedAt != nil {
		if req.queued != nil || req.recovery {
			return false, errors.New("agent archived")
		}
		if _, archiveErr := s.unarchiveAgent(ctx, req.AgentID); archiveErr != nil {
			return false, archiveErr
		}
	}

	reporter := chiefActor
	if reporter == "" {
		reporter = mcpCallerAgentIDFromContext(ctx)
	}
	report := s.directReport(reporter, req.AgentID)
	s.reloadExternallyModifiedPiRuntime(ctx, req.AgentID)
	var mp *managedAgent
	var err error
	if req.ProviderSwitch != nil {
		var release func()
		mp, release, err = s.switchProvider(ctx, req.AgentID, *req.ProviderSwitch, req.ActiveTurnBehavior == "interrupt", chiefActor, req.queued)
		if release != nil {
			defer release()
		}
	} else {
		mp, err = s.admitPrompt(req.AgentID)
	}
	if err != nil {
		return false, err
	}
	defer s.releasePromptAdmission(mp)

	wantSteer := strings.EqualFold(strings.TrimSpace(req.ActiveTurnBehavior), "steer")
	var change *turnTransition
	if req.queued != nil || req.recovery {
		// Own the turn transition before claiming. Stop can either hold the
		// queue before that claim or observe an already committed dispatch.
		change, err = s.beginTurnTransition(ctx, mp, true)
		if err != nil {
			return false, errQueueBusy
		}
		if req.ActiveTurnBehavior == "" {
			if turn, _ := mp.session.ActiveTurn(); turn != "" || mp.session.Status() == "running" || len(mp.session.PendingPermissions()) > 0 {
				mp.transition.CompareAndSwap(change, nil)
				return false, errQueueBusy
			}
		}
		if req.recovery {
			err = s.claimRestart(mp, req)
		} else if !req.queued.claimed {
			err = s.store.ClaimQueuedPrompt(req.AgentID, req.queued.seq, s.epoch)
		}
		if err != nil {
			mp.transition.CompareAndSwap(change, nil)
			return false, err
		}
		if req.queued != nil {
			req.queued.claimed = true
		}
		if req.queued != nil && req.ActiveTurnBehavior == "interrupt" {
			if err = mp.interruptTurn(ctx); err != nil {
				mp.transition.CompareAndSwap(change, nil)
				return false, err
			}
			s.mu.Lock()
			current := s.agents[req.AgentID]
			s.mu.Unlock()
			if current != mp || mp.closing.Load() {
				mp.transition.CompareAndSwap(change, nil)
				return false, errors.New("agent runtime changed during interruption")
			}
		}
	} else if err = s.yieldChiefReview(ctx, mp); err == nil {
		change, err = s.beginTurnTransition(ctx, mp, wantSteer)
	}
	if err != nil {
		return false, err
	}

	ownerID := req.AgentID
	var reopen int64
	if req.queued == nil && !req.recovery {
		reopen = s.directQueueRevision(ownerID, text)
	}
	stamped, stampErr := s.stampPrompt(mp, req.recovery)
	if stampErr != nil {
		mp.transition.CompareAndSwap(change, nil)
		slog.Warn("could not save agent message timestamp", "agentId", ownerID, "error", stampErr)
		return false, fmt.Errorf("save message timestamp: %w", stampErr)
	}

	if req.queued != nil {
		rec := mp.recordSnapshot()
		if ctx.Err() != nil || !s.queueSenderAllowed(req.queued.sender, &rec) {
			mp.transition.CompareAndSwap(change, nil)
			return false, errors.New("queue authority changed")
		}
	}
	if s.chief != nil {
		s.chief.OnWebPromptSubmitted(mp.recordSnapshot(), text)
	}
	mp.session.SetNextOptimisticMessageID(optimisticMessageID)
	var promptErr error
	turnID, _ := mp.session.ActiveTurn()
	joinRunningTurn := wantSteer && turnID != ""
	switch {
	case joinRunningTurn:
		if req.queued != nil {
			req.queued.attempted = true
		}
		promptErr = mp.session.Steer(ctx, text, images)
	case turnID != "" || mp.session.Status() == "running":
		mp.session.SetNextOptimisticMessageID("")
		promptErr = errors.New("another turn is active")
	default:
		if req.queued != nil {
			req.queued.attempted = true
		}
		change.prompting.Store(true)
		promptErr = s.promptSession(ctx, mp, text, images, optimisticMessageID)
	}
	mp.transition.CompareAndSwap(change, nil)
	if promptErr != nil {
		if req.recovery && !providers.IsNativePromptRejection(promptErr) {
			// An error after calling Prompt is not proof of non-delivery.
			track = false
		}
		if req.queued != nil && providers.IsNativePromptRejection(promptErr) {
			req.queued.attempted = false
		}
		return false, promptErr
	}
	if report != nil {
		report()
	}
	if req.queued != nil {
		if err := s.store.CompleteQueuedPrompt(ownerID, req.queued.seq, s.epoch); err != nil {
			return false, err
		}
	} else if reopen != 0 {
		if err := s.store.ReopenAgentQueue(ownerID, reopen); err == nil {
			s.wakeAgentQueue(ownerID)
		} else if !errors.Is(err, store.ErrQueueChanged) {
			slog.Warn("could not reopen agent queue", "agentId", ownerID, "error", err)
		}
	}

	if track {
		track = false
		if err := s.store.FinishDelivery(req.AgentID, optimisticMessageID, true); err != nil {
			slog.Warn("could not confirm message receipt", "error", err)
		}
	}
	s.appendSubmittedPromptRow(mp.recordSnapshot(), mp.session, optimisticMessageID, text)
	s.persistProviderSwitchTimeline(mp)
	if chiefActor == "" {
		input := store.AgentInput{Timestamp: *stamped.LastUserMessageAt, Kind: "message", MessageID: optimisticMessageID, MessageDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
		if err := s.store.RecordAgentInput(req.AgentID, input); err != nil {
			slog.Warn("could not record direct message reference", "agentId", req.AgentID, "error", err)
		}
	}

	if !wantSteer {
		if startErr := s.waitForRunStart(ctx, req.AgentID, mp.recordSnapshot().Provider); startErr != nil {
			return false, startErr
		}
	}

	owner := mp.recordSnapshot()
	before := owner.LastStatus
	status := resolveAgentStatus(before, mp.session.Status())
	sent, sentErr := s.projectSessionUpdate(mp, owner, func(rec *store.AgentRecord) {
		if rec.LastStatus == before {
			rec.LastStatus = status
		}
	})
	if sentErr != nil {
		slog.Warn("could not save agent send status", "agentId", ownerID, "error", sentErr)
	}

	if joinRunningTurn && sentErr == nil {
		s.broadcastAgentUpdate(sent)
	}

	s.maybeScheduleAgentAutoNameOnFirstMessage(req.AgentID, text)
	return true, nil
}
