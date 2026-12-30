package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/notices"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func (c *commandPort) setAgentModel(ctx context.Context, expectedProvider, agentID string, modelID *string) (bool, error) {
	s := c.s
	mp, release, err := s.beginAgentControl(agentID, expectedProvider)
	defer release()
	if err != nil {
		return false, err
	}

	owner := mp.recordSnapshot()
	selectedModel, modelApplied, applyErr := s.applyModelControl(ctx, mp, modelID, nil)

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	if applyErr != nil && !modelApplied {
		if s.checkProviderControlAccess(ctx, mp, nil) == nil {
			s.syncACPSelection(ctx, mp)
		}
		return false, applyErr
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		return false, ownershipErr
	}

	projection := agentControlProjection{
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		Model:        selectedModel,
		ModelApplied: true,
		ResetModel:   normalizedControl(modelID) == nil,
		State:        selectedState,
	}
	projection.EffectiveFeatures, projection.FeatureUpdates, projection.SyncFeatures = effectiveFeatureSnapshot(mp.session)
	recCopy, _, saveErr := s.persistAgentControlProjection(mp, owner, projection, false)
	if saveErr != nil {
		return false, saveErr
	}
	s.broadcastAgentUpdate(recCopy)
	return applyErr == nil, applyErr
}

func (c *commandPort) setAgentThinking(ctx context.Context, expectedProvider, agentID string, thinkingOptionID *string) (bool, *agentnotices.Notice, error) {
	s := c.s
	mp, release, err := s.beginAgentControl(agentID, expectedProvider)
	defer release()
	if err != nil {
		return false, nil, err
	}

	owner := mp.recordSnapshot()
	selectedThinking := normalizedControl(thinkingOptionID)
	level := ""
	if selectedThinking != nil {
		level = *selectedThinking
	}
	applyErr := mp.session.SetThinkingLevel(ctx, level)
	thinkingApplied := applyErr == nil

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	if applyErr != nil && !thinkingApplied {
		s.syncACPSelection(ctx, mp)
		return false, nil, applyErr
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		return false, nil, ownershipErr
	}

	projection := agentControlProjection{
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339Nano),
		ThinkingOptionID: selectedThinking,
		ThinkingApplied:  true,
		State:            selectedState,
	}
	recCopy, _, saveErr := s.persistAgentControlProjection(mp, owner, projection, false)
	if saveErr != nil {
		return false, nil, saveErr
	}
	midTurn := recCopy.LastStatus == "running"
	s.broadcastAgentUpdate(recCopy)
	var notice *agentnotices.Notice
	if midTurn && applyErr == nil {
		notice = &agentnotices.ThinkingAppliesNextTurn
	}
	return applyErr == nil, notice, applyErr
}

func (c *commandPort) setAgentMode(ctx context.Context, expectedProvider, agentID, modeID string) (bool, *agentnotices.Notice, error) {
	s := c.s
	mp, release, err := s.beginAgentControl(agentID, expectedProvider)
	defer release()
	if err != nil {
		return false, nil, err
	}

	owner := mp.recordSnapshot()
	setter, canSetMode := mp.session.(providers.ModeSetter)
	var applyErr error
	if canSetMode {
		applyErr = setter.SetMode(ctx, modeID)
	} else {
		applyErr = fmt.Errorf("%w: %s reads its mode at launch", providers.ErrSettingNeedsRestart, mp.recordSnapshot().Provider)
	}
	modeApplied := applyErr == nil

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	if applyErr != nil && !modeApplied {
		s.syncACPSelection(ctx, mp)
		return false, nil, applyErr
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		return false, nil, ownershipErr
	}

	modeCopy := modeID
	if selectedState != nil && selectedState.ModeID != "" {
		modeCopy = selectedState.ModeID
	}
	projection := agentControlProjection{
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		ModeID:      &modeCopy,
		ModeApplied: true,
		State:       selectedState,
	}
	recCopy, _, saveErr := s.persistAgentControlProjection(mp, owner, projection, false)
	if saveErr != nil {
		return false, nil, saveErr
	}
	midTurn := recCopy.LastStatus == "running"
	s.broadcastAgentUpdate(recCopy)
	var notice *agentnotices.Notice
	if midTurn && applyErr == nil && s.recordProtocol(recCopy) != sdk.ProtocolClaudeStream {
		notice = &agentnotices.ModeAppliesNextTurn
	}
	return applyErr == nil, notice, applyErr
}

func (c *commandPort) applyAgentConfig(ctx context.Context, expectedProvider, agentID string, config agentControlConfig) (bool, error) {
	s := c.s
	mp, release, err := s.beginAgentControl(agentID, expectedProvider)
	defer release()
	if err != nil {
		return false, err
	}
	applyErr := s.applyAgentControls(ctx, mp, config, nil)
	return applyErr == nil, applyErr
}

// cancelAgent performs the shared agent cancellation transition and returns the requester
// snapshot. It does not send transport frames; adapters send only their own correlated response.
func (c *commandPort) cancelAgent(ctx context.Context, agentID string) (any, error) {
	s := c.s
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.finishRestart(agentID, "", ""); err != nil {
		return nil, err
	}
	if err := s.store.HoldAgentQueue(agentID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	var cancelError error
	if mp != nil && mp.session != nil {
		change, err := s.beginTurnTransition(ctx, mp, false)
		if err != nil {
			cancelError = err
		} else {
			defer mp.transition.CompareAndSwap(change, nil)
		}
	}
	s.mu.Lock()
	var snapshotRecord *store.AgentRecord
	if mp2 := s.agents[agentID]; mp2 != nil {
		rec := mp2.recordSnapshot()
		snapshotRecord = &rec
	}
	s.mu.Unlock()
	var agentSnapshot any
	if snapshotRecord != nil {
		agentSnapshot = s.buildAgentSnapshotPayload(*snapshotRecord)
	}
	return agentSnapshot, cancelError
}

func (c *commandPort) archiveAgent(ctx context.Context, agentID, requestID string) (archiveCommit, error) {
	return c.s.archiveAgentLifecycle(ctx, agentID, requestID)
}

type agentRemovalError struct {
	code    string
	message string
	cause   error
}

func (e *agentRemovalError) Error() string { return e.message }
func (e *agentRemovalError) Unwrap() error { return e.cause }

func deleteRPCFailure(err error) (code, message string, cause error) {
	var removal *agentRemovalError
	if errors.As(err, &removal) {
		return removal.code, removal.message, removal.cause
	}
	return "agent_delete_storage", "Could not delete agent", err
}

func (c *commandPort) deleteAgent(ctx context.Context, agentID string) error {
	s := c.s
	defer s.beginLifecycleMutation(agentID)()
	rec, err := s.store.GetAgent(agentID)
	if err == nil && rec != nil && agentlabels.IsChiefMainSession(rec.Labels) {
		return &agentRemovalError{code: "chief_main_session", message: "Chief main session cannot be deleted"}
	}
	if err == nil {
		err = s.store.DeleteAgent(agentID)
	}
	if err != nil {
		return &agentRemovalError{code: "agent_delete_storage", message: "Could not delete agent", cause: err}
	}
	// Retire the caller before provider shutdown, which can block on callbacks.
	s.revokeAgentMCPTokenQuietly(agentID)
	s.revokeAgentCredentialQuietly(agentID)
	s.mu.Lock()
	mp := s.agentRuntime.take(agentID)
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		for _, sub := range mp.session.ListSubagents(agentID) {
			s.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
				"kind":          "remove",
				"parentAgentId": agentID,
				"subagentId":    sub.ID,
			})
		}
		_ = mp.closeSession()
	}
	return nil
}

type agentAdoption struct {
	Actor     string
	FollowID  string
	ReviewKey *string
}

type agentUpdateInput struct {
	AgentID string
	Name    *string
	Labels  map[string]string
	Adopt   *agentAdoption
}

func (c *commandPort) updateAgent(input agentUpdateInput) error {
	s := c.s
	defer s.beginLifecycleMutation(input.AgentID)()
	patch := agentlabels.StripReserved(input.Labels)
	adopting := input.Adopt != nil
	followID := ""
	var reviewKey *string
	if adopting {
		followID = input.Adopt.FollowID
		patch[agentlabels.ChiefFollowAgentIDLabel] = input.Adopt.Actor
		reviewKey = input.Adopt.ReviewKey
	} else if input.Labels != nil {
		if _, claimed := input.Labels[agentlabels.ChiefFollowAgentIDLabel]; claimed {
			return errors.New("Only the authenticated main Chief can adopt an Agent")
		}
	}
	updatedRec, changed, err := s.store.UpdateAgent(input.AgentID, func(rec *store.AgentRecord) bool {
		if adopting {
			if rec.ArchivedAt != nil || agentlabels.IsChiefSession(rec.Labels) {
				return false
			}
			if chiefAssociationID(*rec) != followID || rec.ChiefReviewKey == nil {
				rec.ChiefReviewKey = reviewKey
				rec.ChiefAdoptionID = newMessageID()
			}
		}
		if input.Name != nil {
			rec.Title = input.Name
			rec.ManualTitleSet = true
		}
		if input.Labels != nil {
			rec.Labels = mergeLabelPatch(rec.Labels, patch)
		}
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return true
	})
	if err == nil && updatedRec == nil {
		err = errors.New("Agent not found")
	} else if err == nil && !changed {
		err = errors.New("Cannot adopt a Chief session or an archived Agent")
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	if mp, ok := s.agents[input.AgentID]; ok {
		mp.replaceRecord(*updatedRec)
	}
	s.mu.Unlock()
	s.broadcastAgentUpdate(*updatedRec)
	return nil
}

func (c *commandPort) respondPermission(ctx context.Context, agentID, requestID string, response map[string]any, caller permissionCaller) error {
	actor := caller.actor
	s := c.s
	if response["behavior"] != "allow" && response["behavior"] != "deny" {
		return errors.New("Invalid permission response")
	}
	mp := s.runtimeForRead(agentID)
	if mp == nil {
		return errors.New("Request is no longer pending")
	}
	mp.permissionMu.Lock()
	defer mp.permissionMu.Unlock()
	var pending map[string]any
	var rawID string
	for _, p := range mp.session.PendingPermissions() {
		if view := mp.permissions.project(p); view != nil && view["id"] == requestID {
			pending = p
			rawID, _ = p["id"].(string)
			break
		}
	}
	if pending == nil {
		return errors.New("Request is no longer pending")
	}
	rec, err := s.store.GetAgent(agentID)
	owner := mp.recordSnapshot()
	unavailable := err != nil || rec == nil || rec.Internal || isClientHiddenAgent(*rec)
	if unavailable || !sameActiveSegment(rec, owner) || rec.WorkspaceID != owner.WorkspaceID || rec.Cwd != owner.Cwd {
		return errors.New("Request is no longer pending")
	}
	if actor != "" && !canAnswerQuestion(actor, *rec, pending, response) {
		return errors.New("Only the user can decide this permission request")
	}
	if !mp.permissions.claim(rawID, requestID) {
		return errors.New("Request is no longer pending")
	}
	retired := ctx.Err() != nil || s.runtimeForRead(agentID) != mp || mp.closing.Load()
	if retired || caller.current == nil || !caller.current(*rec) {
		mp.permissions.finish(rawID, requestID, true)
		return errors.New("Request is no longer pending")
	}
	delete(response, "metadata")
	if metadata, ok := pending["metadata"].(map[string]any); ok && metadata["requirementId"] != nil {
		response["metadata"] = map[string]any{"requirementId": metadata["requirementId"]}
	}
	if adapter, ok := mp.session.(interface {
		RespondToPendingPermission(string, map[string]any, map[string]any) error
	}); ok {
		err = adapter.RespondToPendingPermission(rawID, response, pending)
	} else {
		err = mp.session.RespondToPermission(rawID, response)
	}
	delete(response, "metadata")
	if err != nil {
		mp.permissions.finish(rawID, requestID, true)
		return errors.New("Permission response failed")
	}
	input := store.AgentInput{ActorAgentID: actor, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), RequestID: requestID}
	input.Kind = "response"
	input.RequestKind, _ = pending["kind"].(string)
	input.Behavior, _ = response["behavior"].(string)
	input.SelectedActionID, _ = response["selectedActionId"].(string)
	if input.RequestKind == "question" && input.Behavior == "allow" {
		updated, _ := response["updatedInput"].(map[string]any)
		input.Answers, _ = updated["answers"].(map[string]any)
	}
	if err := s.store.RecordAgentInput(agentID, input); err != nil {
		slog.Warn("could not record permission decision", "agentId", agentID, "error", err)
	}
	if admission, ok := mp.session.(interface{ PermissionResponsesAreAdmissions() bool }); ok && admission.PermissionResponsesAreAdmissions() {
		return nil
	}
	if mp.permissions.finish(rawID, requestID, false) == "" {
		return nil
	}
	if len(mp.session.PendingPermissions()) == 0 {
		s.clearAgentPermissionAttention(agentID)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	s.broadcastSessionMsg("agent_stream", map[string]any{
		"agentId":   agentID,
		"provider":  mp.recordSnapshot().Provider,
		"timestamp": nowStr,
		"event": map[string]any{
			"type":       "permission_resolved",
			"provider":   mp.recordSnapshot().Provider,
			"requestId":  requestID,
			"resolution": response,
		},
	})
	s.broadcastSessionMsg("agent_permission_resolved", map[string]any{
		"agentId":    agentID,
		"requestId":  requestID,
		"resolution": response,
	})
	return nil
}
