package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/activity"
	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/notices"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// probePiModelsInCwd probes with an explicit working directory.
//
// A checkout can carry local provider config, and changing the configured launcher
// can change the available models even in the same checkout.
func (s *Server) probePiModelsInCwd(ctx context.Context, cwd string) []pi.CatalogModel {
	return s.probePiLaunch(ctx, providers.LaunchConfig{
		Provider: "pi", ProviderConfig: s.providerConfigFor("pi"), CommandOverride: s.piCommand, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: "pi"}),
	})
}

func (s *Server) probePiLaunch(ctx context.Context, cfg providers.LaunchConfig) []pi.CatalogModel {
	if cfg.ProviderConfig["enabled"] == false {
		return nil
	}
	opts, err := providers.PiCatalogLaunch(cfg)
	if err != nil {
		return nil
	}
	launch := providerLaunchIdentity(cfg)
	cwd := opts.Cwd
	s.mu.Lock()
	hasCachedPiModels := s.cachedPiModels != nil
	isSameCwd := s.cachedPiModelsCwd == cwd
	if hasCachedPiModels && isSameCwd && s.cachedPiLaunch == launch {
		out := s.cachedPiModels
		s.mu.Unlock()
		return out
	}
	if cwd != "" && s.cachedPiModels != nil && s.cachedPiModelsCwd != cwd {
		// A different project: the cached list was probed elsewhere and must not be served.
		s.cachedPiModels = nil
	}
	s.mu.Unlock()

	// Probing spawns pi, which loads extensions; a cold or busy machine can exceed a short
	// timeout. Ten seconds is still well under any user-visible wait, and a failure is NOT
	// cached: caching the fallback pinned a placeholder model forever, so the real catalog
	// never appeared for the rest of the daemon's life.
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	models, cmds, err := pi.ProbeCatalog(pctx, opts)
	if err != nil || len(models) == 0 {
		return pi.DefaultFallbackModels()
	}

	s.mu.Lock()
	s.cachedPiModels = models
	s.cachedPiCommands = cmds
	s.cachedPiModelsCwd = cwd
	s.cachedPiLaunch = launch
	s.mu.Unlock()
	return models
}

func (s *Server) handleSetAgentModel(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		ExpectedProvider string  `json:"expectedProvider"`
		RequestID        string  `json:"requestId"`
		AgentID          string  `json:"agentId"`
		ModelID          *string `json:"modelId"`
	}
	_ = json.Unmarshal(raw, &req)

	mp, release, err := s.beginAgentControl(req.AgentID, req.ExpectedProvider)
	defer release()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	selectedModel, modelApplied, applyErr := s.applyModelControl(ctx, mp, req.ModelID)

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	if applyErr != nil && !modelApplied {
		s.syncACPSelection(ctx, mp)
		_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": applyErr.Error()})
		return
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": ownershipErr.Error()})
		return
	}

	candidate := mp.recordSnapshot()
	if candidate.Config == nil {
		candidate.Config = &store.AgentConfig{}
	}
	candidate.Config.Model = selectedModel
	applyACPSelection(&candidate, selectedState)
	if normalizedControl(req.ModelID) == nil {
		candidate.Config.Model = nil
	}
	applyEffectiveFeatures(&candidate, mp.session)
	candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	saved, persisted, saveErr := s.store.UpdateAgent(req.AgentID, func(rec *store.AgentRecord) bool {
		if rec.Provider != candidate.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil || !persisted || saved == nil {
		if saveErr == nil {
			saveErr = errors.New("agent changed before saving model")
		}
		_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": saveErr.Error(),
		})
		return
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[req.AgentID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": "agent session changed while applying settings",
		})
		return
	}
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	s.mu.Unlock()
	// The response only reaches the caller. Every other client — including this one's replicas on
	// other devices — keeps the old model until an agent_update says otherwise, which is what the
	// composer renders from.
	s.broadcastAgentUpdate(recCopy)

	_ = s.sendSessionMsg(ctx, sink, "set_agent_model_response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  applyErr == nil,
		"error":     errorText(applyErr),
	})
}

// errorText renders an error for a response payload, nil-safe.
func errorText(err error) any {
	if err == nil {
		return nil
	}
	return err.Error()
}

func (s *Server) handleSetAgentThinking(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		ExpectedProvider string  `json:"expectedProvider"`
		RequestID        string  `json:"requestId"`
		AgentID          string  `json:"agentId"`
		ThinkingOptionID *string `json:"thinkingOptionId"`
	}
	_ = json.Unmarshal(raw, &req)

	mp, release, err := s.beginAgentControl(req.AgentID, req.ExpectedProvider)
	defer release()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	selectedThinking := normalizedControl(req.ThinkingOptionID)
	level := ""
	if selectedThinking != nil {
		level = *selectedThinking
	}
	applyErr := mp.session.SetThinkingLevel(ctx, level)

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	if applyErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": applyErr.Error()})
		return
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": ownershipErr.Error()})
		return
	}

	candidate := mp.recordSnapshot()
	if candidate.Config == nil {
		candidate.Config = &store.AgentConfig{}
	}
	candidate.Config.ThinkingOptionID = selectedThinking
	applyACPSelection(&candidate, selectedState)
	candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	saved, persisted, saveErr := s.store.UpdateAgent(req.AgentID, func(rec *store.AgentRecord) bool {
		if rec.Provider != candidate.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil || !persisted || saved == nil {
		if saveErr == nil {
			saveErr = errors.New("agent changed before saving thinking level")
		}
		_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": saveErr.Error(),
		})
		return
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[req.AgentID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": "agent session changed while applying settings",
		})
		return
	}
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	// A provider keeps the running turn on its original level and applies the new one next turn.
	// Without telling the user, changing the level mid-turn looks like it did nothing.
	midTurn := recCopy.LastStatus == "running"
	s.mu.Unlock()

	s.broadcastAgentUpdate(recCopy)

	var notice *agentnotices.Notice
	if midTurn && applyErr == nil {
		notice = &agentnotices.ThinkingAppliesNextTurn
	}
	_ = s.sendSessionMsg(ctx, sink, "set_agent_thinking_response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  applyErr == nil,
		"error":     errorText(applyErr),
		// Nullable and optional: nil is the correct absent value, and an empty object fails the
		// discriminated union that validates this field.
		"notice": agentnotices.ToPayload(notice),
	})
}

func (s *Server) handleSetAgentMode(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		ExpectedProvider string `json:"expectedProvider"`
		RequestID        string `json:"requestId"`
		AgentID          string `json:"agentId"`
		ModeID           string `json:"modeId"`
	}
	_ = json.Unmarshal(raw, &req)

	mp, release, err := s.beginAgentControl(req.AgentID, req.ExpectedProvider)
	defer release()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	// Tell the provider when it can take a mode mid-session. Recording it and telling the user
	// "applies next turn" was true for none of the providers: nothing ever read the new value.
	setter, canSetMode := mp.session.(providers.ModeSetter)
	var applyErr error
	if canSetMode {
		applyErr = setter.SetMode(ctx, req.ModeID)
	} else {
		// Launch-only settings require an explicit restart, never replacement of active work.
		applyErr = fmt.Errorf("%w: %s reads its mode at launch", providers.ErrSettingNeedsRestart, mp.recordSnapshot().Provider)
	}

	var selectedState *sdk.SessionState
	if applyErr == nil {
		selectedState, applyErr = s.agentControlState(ctx, mp)
	}
	spec := providers.ResolveProviderSpecWithConfig(mp.recordSnapshot().Provider, s.providerConfigFor(mp.recordSnapshot().Provider))
	if applyErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": applyErr.Error()})
		return
	}
	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": ownershipErr.Error()})
		return
	}

	modeCopy := req.ModeID
	if selectedState != nil && selectedState.ModeID != "" {
		modeCopy = selectedState.ModeID
	}
	candidate := mp.recordSnapshot()
	if candidate.Config == nil {
		candidate.Config = &store.AgentConfig{}
	}
	candidate.Config.ModeID = &modeCopy
	candidate.LastModeID = &modeCopy
	applyACPSelection(&candidate, selectedState)
	candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	saved, persisted, saveErr := s.store.UpdateAgent(req.AgentID, func(rec *store.AgentRecord) bool {
		if rec.Provider != candidate.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.LastModeID = candidate.LastModeID
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil || !persisted || saved == nil {
		if saveErr == nil {
			saveErr = errors.New("agent changed before saving mode")
		}
		_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": saveErr.Error(),
		})
		return
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[req.AgentID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{
			"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false, "error": "agent session changed while applying settings",
		})
		return
	}
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.LastModeID = savedCopy.LastModeID
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	// Same as the thinking level: the running turn keeps its mode, and the user needs to know the
	// change is not in effect yet.
	midTurn := recCopy.LastStatus == "running"
	s.mu.Unlock()

	s.broadcastAgentUpdate(recCopy)

	var notice *agentnotices.Notice
	if midTurn && applyErr == nil && spec.Protocol != "claude-stream" {
		notice = &agentnotices.ModeAppliesNextTurn
	}
	_ = s.sendSessionMsg(ctx, sink, "set_agent_mode_response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  applyErr == nil,
		"error":     errorText(applyErr),
		"notice":    agentnotices.ToPayload(notice),
	})
}

func (s *Server) handleAgentConfigApply(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		ExpectedProvider string             `json:"expectedProvider"`
		RequestID        string             `json:"requestId"`
		AgentID          string             `json:"agentId"`
		Config           agentControlConfig `json:"config"`
	}
	_ = json.Unmarshal(raw, &req)
	var fields struct {
		Config map[string]json.RawMessage `json:"config"`
	}
	_ = json.Unmarshal(raw, &fields)
	_, modelRequested := fields.Config["modelId"]
	_, thinkingRequested := fields.Config["thinkingOptionId"]

	mp, release, err := s.beginAgentControl(req.AgentID, req.ExpectedProvider)
	defer release()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "agent.config.apply.response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	req.Config.ModelRequested = modelRequested
	req.Config.ThinkingRequested = thinkingRequested
	applyErr := s.applyAgentControls(ctx, mp, req.Config)

	_ = s.sendSessionMsg(ctx, sink, "agent.config.apply.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  applyErr == nil,
		"error":     errorText(applyErr),
	})
}

func (s *Server) handleDeleteAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
	}
	_ = json.Unmarshal(raw, &req)
	if rec, _ := s.store.GetAgent(req.AgentID); rec != nil && agentlabels.IsChiefMainSession(rec.Labels) {
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{"status": "agent_delete_failed", "requestId": req.RequestID, "agentId": req.AgentID, "error": "Chief main session cannot be deleted"})
		return
	}

	// A delete replaces the runtime: wait for a collection that is already closing it, and veto a
	// sweep that starts while this one is in flight.
	defer s.beginLifecycleMutation(req.AgentID)()
	if err := s.store.DeleteAgent(req.AgentID); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":    "agent_delete_failed",
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"error":     err.Error(),
		})
		return
	}
	s.mu.Lock()
	mp := s.agents[req.AgentID]
	delete(s.agents, req.AgentID)
	s.mu.Unlock()

	// Tell every connected client to drop this agent's subagents before the session goes away.
	// Otherwise the Subagents panel keeps rows for a parent that no longer exists, and they can
	// never be cleared because the parent they point at is gone.
	if mp != nil && mp.session != nil {
		for _, sub := range mp.session.ListSubagents(req.AgentID) {
			s.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
				"kind":          "remove",
				"parentAgentId": req.AgentID,
				"subagentId":    sub.ID,
			})
		}
		_ = mp.closeSession()
	}
	s.revokeAgentMCPTokenQuietly(req.AgentID)

	_ = s.sendSessionMsg(ctx, sink, "agent_deleted", map[string]any{
		"agentId":   req.AgentID,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleArchiveAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
	}
	_ = json.Unmarshal(raw, &req)
	if err := s.archiveAgentByID(ctx, req.AgentID, req.RequestID); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":    "agent_archive_failed",
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"error":     err.Error(),
		})
	}
}

func (s *Server) archiveAgentByID(ctx context.Context, agentID, requestID string) error {
	_, err := s.archiveAgentLifecycle(ctx, agentID, requestID)
	return err
}

// archiveAgentLifecycle owns the shared archive transition for a root agent: native archive,
// durable local archive, runtime retirement, child cascade and the broadcast that confirms it.
func (s *Server) archiveAgentLifecycle(ctx context.Context, agentID, requestID string) (*store.AgentRecord, error) {
	if rec, _ := s.store.GetAgent(agentID); rec != nil && agentlabels.IsChiefMainSession(rec.Labels) {
		return nil, fmt.Errorf("Chief main session cannot be archived")
	}

	// An archive replaces the runtime: wait for a collection that is already closing it, and veto a
	// sweep that starts while this one is in flight.
	defer s.beginLifecycleMutation(agentID)()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		s.syncPiPersistence(mp)
	}
	native := s.newNativeArchiveBatch()
	if err := native.archiveTree(ctx, agentID); err != nil {
		return nil, errors.Join(err, native.restoreAll(ctx))
	}
	// Persist the archive before unregistering or closing anything: a failed key write
	// must leave the runtime, its durable record and every subscriber untouched.
	archived, persisted, err := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
		*rec = store.BuildArchivedAgentRecord(*rec, now)
		return true
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("save archived agent: %w", err), native.restoreAll(ctx))
	}
	if !persisted || archived == nil {
		return nil, errors.Join(fmt.Errorf("agent not found: %s", agentID), native.restoreAll(ctx))
	}
	s.mu.Lock()
	delete(s.agents, agentID)
	s.mu.Unlock()

	if mp != nil && mp.session != nil {
		// Clients waiting on this turn (a `wait_for_finish`, a blocking CLI) need a terminal
		// event; otherwise they sit until their own timeout on an agent that no longer exists.
		if turnID, _ := mp.session.ActiveTurn(); turnID != "" {
			s.broadcastTurnCanceled(mp.recordSnapshot(), turnID, "agent archived")
		}
		_ = mp.closeSession()
	}
	s.revokeAgentMCPTokenQuietly(agentID)
	s.noteAgentArchived(archived.ID)
	// The archive has to reach every socket, not just the caller: the directory store on each
	// client decides which workspace tabs to keep from the archived flag, so a silent write
	// leaves the archived conversation open everywhere else.
	s.broadcastAgentUpdate(*archived)
	// Archiving a conversation must not leave its subagents running: they would keep spending
	// tokens and holding provider processes for a conversation the user removed.
	cascadeErr := s.cascadeArchiveChildren(agentID)
	compensateErr := native.restoreActive(ctx)
	if cascadeErr != nil || compensateErr != nil {
		return archived, errors.Join(cascadeErr, compensateErr)
	}

	// Broadcast rather than reply: the client that asked waits for `agent_archived` with its own
	// requestId, and every other socket needs the same fact to prune the tab.
	s.broadcastSessionMsg("agent_archived", map[string]any{
		"agentId":    agentID,
		"archivedAt": now,
		"requestId":  requestID,
	})
	return archived, nil
}

// mergeLabelPatch applies a label write on top of the agent's current labels.
//
// A label write is a patch, not a replacement. Clients post one key at a time — an open-tab marker,
// a parent link — and they expect the rest to survive. Assigning the map dropped every other label
// on the agent, including the parent link the subagent track groups by. An empty value deletes,
// matching the shape the archive cascade sends.
func mergeLabelPatch(current, patch map[string]string) map[string]string {
	merged := make(map[string]string, len(current)+len(patch))
	for key, value := range current {
		merged[key] = value
	}
	for key, value := range patch {
		if strings.TrimSpace(value) == "" {
			delete(merged, key)
			continue
		}
		merged[key] = value
	}
	return merged
}

func (s *Server) handleUpdateAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string            `json:"requestId"`
		AgentID   string            `json:"agentId"`
		Name      *string           `json:"name"`
		Labels    map[string]string `json:"labels"`
	}
	_ = json.Unmarshal(raw, &req)

	patch := agentlabels.StripReserved(req.Labels)
	var reviewKey *string
	followID, adopting := req.Labels[agentlabels.ChiefFollowAgentIDLabel]
	if adopting {
		actor, err := s.verifiedChiefActor(sink, followID, true)
		chief, readErr := s.store.GetAgent(actor)
		if err != nil || actor != followID || readErr != nil || chief == nil || chief.ArchivedAt != nil || !agentlabels.IsChiefMainSession(chief.Labels) {
			_ = s.sendSessionMsg(ctx, sink, "update_agent_response", map[string]any{
				"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false,
				"error": "Only the authenticated main Chief can adopt an Agent",
			})
			return
		}
		patch[agentlabels.ChiefFollowAgentIDLabel] = actor
		reviewKey = s.chief.reviewDestination(*chief)
	}
	updatedRec, changed, err := s.store.UpdateAgent(req.AgentID, func(rec *store.AgentRecord) bool {
		if adopting {
			if rec.ArchivedAt != nil || agentlabels.IsChiefSession(rec.Labels) {
				return false
			}
			if chiefAssociationID(*rec) != followID || rec.ChiefReviewKey == nil {
				rec.ChiefReviewKey = reviewKey
				rec.ChiefAdoptionID = newMessageID()
			}
		}
		if req.Name != nil {
			rec.Title = req.Name
			rec.ManualTitleSet = true
		}
		if req.Labels != nil {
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
		_ = s.sendSessionMsg(ctx, sink, "update_agent_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	s.mu.Lock()
	if mp, ok := s.agents[req.AgentID]; ok {
		mp.replaceRecord(*updatedRec)
	}
	s.mu.Unlock()

	// The response answers the caller; other clients keep the old title until a refetch without this.
	s.broadcastAgentUpdate(*updatedRec)
	_ = s.sendSessionMsg(ctx, sink, "update_agent_response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  true,
		"error":     nil,
	})
}

// handleListCommands answers the composer's "/" menu.
//
// An existing agent already has a provider session, so its commands come from that session. A draft
// does not: the composer is still choosing provider, model and mode, and the only way to learn which
// commands that choice offers is to start the provider once, ask it, and shut it down. Answering a
// draft from anything but the provider is why "/" listed nothing in the new-agent composer.
func (s *Server) handleListCommands(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string         `json:"requestId"`
		AgentID     string         `json:"agentId"`
		DraftConfig map[string]any `json:"draftConfig"`
	}
	_ = json.Unmarshal(raw, &req)

	commands, errText := s.listCommands(ctx, req.AgentID, req.DraftConfig)
	_ = s.sendSessionMsg(ctx, sink, "list_commands_response", map[string]any{
		"agentId":   req.AgentID,
		"commands":  commands,
		"error":     errText,
		"requestId": req.RequestID,
	})
}

func (s *Server) listCommands(ctx context.Context, agentID string, draft map[string]any) ([]sdk.SlashCommand, any) {
	if id := strings.TrimSpace(agentID); id != "" {
		mp, _, err := s.readRuntime(id)
		if err != nil {
			// New-agent composers use a placeholder id before the agent exists. Their draft is
			// authoritative; a real agent that cannot be resumed still reports the failure.
			if draft != nil {
				return s.listDraftCommands(ctx, draft)
			}
			// The client caches the answer per agent key, so a load failure reported as an empty
			// list would hide "/" for the rest of the app session.
			return []sdk.SlashCommand{}, err.Error()
		}
		if mp == nil {
			// A collected agent has no session to ask. Only its provider process knows which
			// commands it offers, so the answer is none — the composer keeps the commands it
			// always has.
			return []sdk.SlashCommand{}, nil
		}
		commands, err := mp.session.GetCommands(ctx)
		if err != nil {
			return []sdk.SlashCommand{}, err.Error()
		}
		return dedupeSlashCommands(commands), nil
	}
	return s.listDraftCommands(ctx, draft)
}

// listDraftCommands starts the provider a draft names just long enough to ask for its commands.
//
// The draft key the client caches on includes provider, model, mode and thinking, so the provider
// process is spawned once per combination the user tries, not per keystroke.
func (s *Server) listDraftCommands(ctx context.Context, draft map[string]any) ([]sdk.SlashCommand, any) {
	provider := draftString(draft, "provider")
	model := draftModelFromConfig(draft)
	if provider == "" || model == "" {
		// Nothing to ask yet. The composer asks again once a model is chosen — without one, every
		// provider would have to be spawned to guess which one the user means.
		return []sdk.SlashCommand{}, nil
	}
	if !providers.IsKnownProvider(provider) && !providers.IsConfiguredProvider(s.store.LoadDaemonConfig(), provider) {
		return []sdk.SlashCommand{}, fmt.Sprintf("Provider '%s' is not available. Please ensure the CLI is installed.", provider)
	}
	cwd := pathutil.ExpandTilde(draftString(draft, "cwd"))
	if cwd == "" {
		return []sdk.SlashCommand{}, nil
	}

	providerConfig := s.providerConfigFor(provider)
	providerOptions, err := providers.EffectiveProviderOptions(provider, providerConfig, draftMap(draft, "providerOptions"))
	if err != nil {
		return []sdk.SlashCommand{}, err.Error()
	}
	spec := providers.ResolveProviderSpecWithConfig(provider, providerConfig)
	modelProvider, modelID, err := spec.ResolveModelIdentity(model, providerOptions)
	if err != nil {
		return []sdk.SlashCommand{}, err.Error()
	}
	launch := providers.LaunchConfig{
		Provider:         provider,
		ProviderConfig:   providerConfig,
		Cwd:              cwd,
		Model:            modelID,
		ModelProvider:    modelProvider,
		ProviderOptions:  draftMap(draft, "providerOptions"),
		ModeID:           draftString(draft, "modeId"),
		ThinkingOptionID: draftString(draft, "thinkingOptionId"),
		// The provider entry's env carries its API keys and base URLs, so a draft can list commands
		// for a provider the user configured but has no agent on yet.
		Env:           s.agentEnv(store.AgentRecord{Provider: provider}),
		FeatureValues: featureValuesOfDraft(draft),
		HomeDir:       s.homeDir,
	}
	if provider == "pi" {
		launch.CommandOverride = s.piCommand
	}

	sess, err := providers.StartProviderSession(launch)
	if err != nil {
		return []sdk.SlashCommand{}, err.Error()
	}
	defer func() { _ = sess.Close() }()

	// A provider publishes its command inventory just after it starts (Claude on its init message,
	// ACP as a session update). GetCommands waits for it; a provider that never answers must not hold
	// the request open.
	listCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	commands, err := sess.GetCommands(listCtx)
	if err != nil {
		return []sdk.SlashCommand{}, err.Error()
	}
	return dedupeSlashCommands(commands), nil
}

// dedupeSlashCommands keeps the first command with a given name: a provider may announce the same
// skill twice, and two entries with one name render two identical rows.
func draftMap(draft map[string]any, key string) map[string]any {
	value, _ := draft[key].(map[string]any)
	return value
}

func dedupeSlashCommands(commands []sdk.SlashCommand) []sdk.SlashCommand {
	seen := make(map[string]struct{}, len(commands))
	out := make([]sdk.SlashCommand, 0, len(commands))
	for _, command := range commands {
		if _, ok := seen[command.Name]; ok {
			continue
		}
		seen[command.Name] = struct{}{}
		out = append(out, command)
	}
	return out
}

func draftString(draft map[string]any, key string) string {
	value, _ := draft[key].(string)
	return strings.TrimSpace(value)
}

func featureValuesOfDraft(draft map[string]any) map[string]any {
	values, _ := draft["featureValues"].(map[string]any)
	return values
}

func (s *Server) sendCreateBySpaceWorktreeFailure(ctx context.Context, sink frameSink, requestID, errorCode, errorMessage string) {
	_ = s.sendSessionMsg(ctx, sink, "create_byspace_worktree_response", map[string]any{
		"workspace":       nil,
		"error":           errorMessage,
		"errorCode":       errorCode,
		"setupTerminalId": nil,
		"requestId":       requestID,
	})
}

func (s *Server) handleCreateBySpaceWorktree(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID    string `json:"requestId"`
		Cwd          string `json:"cwd"`
		WorktreeSlug string `json:"worktreeSlug"`
		BranchName   string `json:"branchName"`
		RefName      string `json:"refName"`
		// `action` and `checkoutSource` decide *what* to create; reading only `refName`
		// meant "check out this PR" and "check out this existing branch" both became
		// "create a new branch from refName".
		Action         string `json:"action"`
		CheckoutSource *struct {
			Kind        string `json:"kind"`
			Forge       string `json:"forge"`
			Number      int    `json:"number"`
			ProjectPath string `json:"projectPath"`
		} `json:"checkoutSource"`
		// ProjectID names the project when the caller is not inside it — the sidebar creates a
		// worktree from a project row, and without the id the new worktree was registered under
		// whatever directory happened to be current.
		ProjectID string `json:"projectId"`
		// Attachments are composer files the user queued for the first agent. Dropping them
		// silently loses the images the user dragged in before the worktree even existed.
		Attachments []any `json:"attachments"`
		// NameContext is an optional string on the wire. Decode it raw so a wrong type fails
		// the request explicitly instead of being accepted as a map or silently dropped.
		NameContext       json.RawMessage `json:"nameContext"`
		FirstAgentContext map[string]any  `json:"firstAgentContext"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, req.RequestID, "invalid_request", "Invalid worktree create request: "+err.Error())
		return
	}
	// Unmarshal already validated the JSON. The field is optional, not nullable;
	// the explicit slug and branch still determine the worktree name.
	if len(req.NameContext) != 0 && req.NameContext[0] != '"' {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, req.RequestID, "invalid_request", "nameContext must be a string")
		return
	}

	// Normalize a supplied slug with the same rules the client uses, so a name that passed in
	// the UI is not rejected here and a third-party client's name is held to the same standard.
	if normalized := workspace.NormalizeWorktreeSlug(req.WorktreeSlug); normalized != "" {
		req.WorktreeSlug = normalized
	}

	intentInput := workspace.WorktreeIntentInput{
		WorktreeSlug: req.WorktreeSlug,
		BranchName:   req.BranchName,
		RefName:      req.RefName,
		Action:       req.Action,
	}
	if req.CheckoutSource != nil {
		intentInput.CheckoutSource = &workspace.CheckoutSource{
			Kind:        req.CheckoutSource.Kind,
			Forge:       req.CheckoutSource.Forge,
			Number:      req.CheckoutSource.Number,
			ProjectPath: req.CheckoutSource.ProjectPath,
		}
	}

	wsRec, prj, err := s.createWorktreeWorkspaceWithProject(ctx, req.Cwd, req.ProjectID, intentInput, req.FirstAgentContext, true)
	if err != nil {
		errMsg := err.Error()
		errCode := "worktree_create_failed"
		var conflict *store.WorkspaceConflictError
		if errors.As(err, &conflict) {
			errCode = conflict.Code
			errMsg = conflict.Error()
		} else if code, msg := workspace.ToWorktreeWireError(err); code != "" {
			errCode = code
			errMsg = msg
		}
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, req.RequestID, errCode, errMsg)
		return
	}

	var setupSkippedReason any
	if len(workspace.ReadSetupCommands(wsRec.Cwd)) == 0 {
		setupSkippedReason = "no setup commands configured"
	}
	desc := s.workspaceDescriptor(wsRec, prj)
	respPayload := map[string]any{
		"workspace":       desc,
		"error":           nil,
		"setupTerminalId": nil,
		"requestId":       req.RequestID,
	}
	if setupSkippedReason != nil {
		respPayload["setupSkippedReason"] = setupSkippedReason
	}
	_ = s.sendSessionMsg(ctx, sink, "create_byspace_worktree_response", respPayload)
}

func (s *Server) handleBySpaceWorktreeList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
		// RepoRoot names the repository when the client is not sitting in it — the sidebar asks
		// for a project's worktrees by repo root, and ignoring the field listed the daemon's own
		// directory instead.
		RepoRoot string `json:"repoRoot"`
	}
	_ = json.Unmarshal(raw, &req)
	root := strings.TrimSpace(req.RepoRoot)
	if root == "" {
		root = req.Cwd
	}
	wts, err := workspace.ListWorktrees(ctx, root)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "byspace_worktree_list_response", map[string]any{
			"worktrees": []any{},
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	if checker := s.scopeCheckerForSink(sink); checker != nil {
		filtered := make([]workspace.WorktreeEntry, 0, len(wts))
		for _, wt := range wts {
			if checker.allowsPath(wt.WorktreePath) {
				filtered = append(filtered, wt)
			}
		}
		wts = filtered
	}
	_ = s.sendSessionMsg(ctx, sink, "byspace_worktree_list_response", map[string]any{
		"worktrees": wts,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleSubscribeCheckoutDiff(ctx context.Context, sink frameSink, raw json.RawMessage) {
	if ctx.Err() != nil {
		return
	}
	var req struct {
		RequestID      string         `json:"requestId"`
		SubscriptionID string         `json:"subscriptionId"`
		Cwd            string         `json:"cwd"`
		Compare        map[string]any `json:"compare"`
	}
	_ = json.Unmarshal(raw, &req)
	cmp := req.Compare
	if cmp == nil {
		cmp = map[string]any{"mode": "uncommitted"}
	}
	files := s.initialDiff(ctx, req.Cwd, cmp)
	if ctx.Err() != nil {
		return
	}
	s.registerDiffSubscription(ctx, req.SubscriptionID, sink, req.Cwd, cmp)
	if ctx.Err() != nil {
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "subscribe_checkout_diff_response", map[string]any{
		"subscriptionId": req.SubscriptionID,
		"cwd":            req.Cwd,
		"files":          files,
		"error":          nil,
		"requestId":      req.RequestID,
	})
}

// checkoutDiffFiles computes the files for one comparison mode.
//
// The mode is the whole point of the picker: "Uncommitted" answers what is not committed yet, "Committed" answers what
// the branch carries over its base. Go ignored the field and always returned the working diff, so a clean checkout showed
// an empty Changes pane no matter which mode was selected — and a branch full of commits looked like it had no changes.
func checkoutDiffFiles(ctx context.Context, cwd string, compare map[string]any) []workspace.ParsedDiffFile {
	mode, _ := compare["mode"].(string)
	ignoreWhitespace, _ := compare["ignoreWhitespace"].(bool)
	if strings.TrimSpace(mode) == "base" {
		baseRef, _ := compare["baseRef"].(string)
		files, err := workspace.GetBaseDiff(ctx, cwd, baseRef, ignoreWhitespace)
		if err == nil {
			return files
		}
		// A failed base diff falls back to the working diff rather than an empty pane: showing the uncommitted
		// changes is closer to the truth than showing nothing at all.
	}
	files, _ := workspace.GetWorkingDiff(ctx, cwd, ignoreWhitespace)
	if files == nil {
		return []workspace.ParsedDiffFile{}
	}
	return files
}

func (s *Server) handleCheckoutCommit(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
		Message   string `json:"message"`
		AddAll    *bool  `json:"addAll"`
	}
	_ = json.Unmarshal(raw, &req)
	addAll := req.AddAll == nil || *req.AddAll

	message := strings.TrimSpace(req.Message)
	if message == "" {
		// An empty -m makes git open an editor, which hangs a daemon that has no terminal —
		// and the UI offers Commit without requiring the user to type a message. Generate one
		// from the diff instead of failing or hanging.
		diff, diffErr := workspace.GetDiffSummaryForPrompt(ctx, req.Cwd)
		if diffErr == nil && strings.TrimSpace(diff) != "" {
			genCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			generated, genErr := s.generateCommitMessage(genCtx, req.Cwd, diff)
			cancel()
			if genErr == nil {
				message = generated
			}
		}
	}
	if strings.TrimSpace(message) == "" {
		_ = s.sendSessionMsg(ctx, sink, "checkout_commit_response", map[string]any{
			"cwd":     req.Cwd,
			"success": false,
			"error": map[string]any{
				"code":    "message_required",
				"message": "A commit message is required",
			},
			"requestId": req.RequestID,
		})
		return
	}

	err := workspace.CommitWithOptions(ctx, req.Cwd, message, addAll)
	// The commit empties the working comparison; the watcher would also report it, but a pane must
	// not depend on a watcher that may be degraded.
	s.diffEngine.InvalidateCwd(req.Cwd)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "checkout_commit_response", map[string]any{
			"cwd":       req.Cwd,
			"success":   false,
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "checkout_commit_response", map[string]any{
		"cwd":       req.Cwd,
		"success":   true,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleCheckoutDiscardChanges(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string   `json:"requestId"`
		Cwd       string   `json:"cwd"`
		Paths     []string `json:"paths"`
	}
	_ = json.Unmarshal(raw, &req)
	err := workspace.DiscardPaths(ctx, req.Cwd, req.Paths)
	s.diffEngine.InvalidateCwd(req.Cwd)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "checkout.discard_changes.response", map[string]any{
			"cwd":       req.Cwd,
			"success":   false,
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "checkout.discard_changes.response", map[string]any{
		"cwd":       req.Cwd,
		"success":   true,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleScheduleMessage(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID  string `json:"requestId"`
		ScheduleID string `json:"scheduleId"`
		ID         string `json:"id"`
	}
	_ = json.Unmarshal(raw, &base)
	schedID := base.ScheduleID
	if schedID == "" {
		schedID = base.ID
	}

	emitErr := func(err error) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId":   base.RequestID,
			"requestType": msgType,
			"error":       err.Error(),
			"code":        "schedule_request_failed",
		})
	}

	switch msgType {
	case "schedule/create":
		var req struct {
			Name        *string          `json:"name"`
			Prompt      string           `json:"prompt"`
			Cadence     schedule.Cadence `json:"cadence"`
			Target      schedule.Target  `json:"target"`
			MaxRuns     *int             `json:"maxRuns"`
			ExpiresAt   *string          `json:"expiresAt"`
			RunOnCreate *bool            `json:"runOnCreate"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			emitErr(err)
			return
		}
		// A "self" target is the agent asking, which the request names.
		if req.Target.Type == "self" {
			req.Target = schedule.Target{Type: "agent", AgentID: req.Target.AgentID}
		}
		created, err := s.schedules.Create(schedule.CreateInput{
			Name:        req.Name,
			Prompt:      req.Prompt,
			Cadence:     req.Cadence,
			Target:      req.Target,
			MaxRuns:     req.MaxRuns,
			ExpiresAt:   req.ExpiresAt,
			RunOnCreate: req.RunOnCreate,
		})
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/create/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  created.ToSummary(),
			"error":     nil,
		})

	case "schedule/list":
		list, err := s.schedules.List()
		if err != nil {
			emitErr(err)
			return
		}
		checker := s.scopeCheckerForSink(sink)
		summaries := make([]schedule.Summary, 0, len(list))
		for _, item := range list {
			if checker != nil && !checker.allowsScheduleTarget(item.Target) {
				continue
			}
			summaries = append(summaries, item.ToSummary())
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/list/response", map[string]any{
			"requestId": base.RequestID,
			"schedules": summaries,
			"error":     nil,
		})

	case "schedule/inspect":
		sched, err := s.schedules.Inspect(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/inspect/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  sched,
			"error":     nil,
		})

	case "schedule/logs":
		runs, err := s.schedules.Logs(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/logs/response", map[string]any{
			"requestId": base.RequestID,
			"runs":      runs,
			"error":     nil,
		})

	case "schedule/pause":
		sched, err := s.schedules.Pause(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/pause/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  sched.ToSummary(),
			"error":     nil,
		})

	case "schedule/resume":
		sched, err := s.schedules.Resume(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/resume/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  sched.ToSummary(),
			"error":     nil,
		})

	case "schedule/delete":
		if err := s.schedules.Delete(schedID); err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/delete/response", map[string]any{
			"requestId":  base.RequestID,
			"scheduleId": schedID,
			"error":      nil,
		})

	case "schedule/run-once":
		// The run belongs to the daemon, not to this connection: a client that goes away mid-run
		// must not cancel the agent it started.
		sched, err := s.schedules.RunOnce(context.WithoutCancel(ctx), schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/run-once/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  sched,
			"error":     nil,
		})

	case "schedule/update":
		update, err := parseScheduleUpdate(raw, schedID)
		if err != nil {
			emitErr(err)
			return
		}
		sched, err := s.schedules.Update(update)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule/update/response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  sched,
			"error":     nil,
		})
	}
}

// parseScheduleUpdate reads a schedule/update request. A field that is absent stays as it is and a
// null one is cleared, so presence is read from the raw object rather than from pointers.
func parseScheduleUpdate(raw json.RawMessage, schedID string) (schedule.UpdateInput, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return schedule.UpdateInput{}, err
	}
	update := schedule.UpdateInput{ID: schedID}
	var err error
	if value, ok := fields["name"]; ok {
		if update.Name, err = decodeOptional[string](value); err != nil {
			return update, err
		}
	}
	if value, ok := fields["prompt"]; ok {
		var prompt *string
		if err := json.Unmarshal(value, &prompt); err != nil {
			return update, err
		}
		if prompt == nil {
			prompt = new(string)
		}
		update.Prompt = prompt
	}
	if value, ok := fields["cadence"]; ok && string(value) != "null" {
		var cadence schedule.Cadence
		if err := json.Unmarshal(value, &cadence); err != nil {
			return update, err
		}
		update.Cadence = &cadence
	}
	if value, ok := fields["maxRuns"]; ok {
		if update.MaxRuns, err = decodeOptional[int](value); err != nil {
			return update, err
		}
	}
	if value, ok := fields["expiresAt"]; ok {
		if update.ExpiresAt, err = decodeOptional[string](value); err != nil {
			return update, err
		}
	}
	if value, ok := fields["newAgentConfig"]; ok && string(value) != "null" {
		var config map[string]json.RawMessage
		if err := json.Unmarshal(value, &config); err != nil {
			return update, err
		}
		patch := &schedule.NewAgentConfigPatch{}
		decodeString := func(key string) (*string, error) {
			value, ok := config[key]
			if !ok || string(value) == "null" {
				return nil, nil
			}
			var text string
			if err := json.Unmarshal(value, &text); err != nil {
				return nil, err
			}
			return &text, nil
		}
		if patch.Provider, err = decodeString("provider"); err != nil {
			return update, err
		}
		if patch.Cwd, err = decodeString("cwd"); err != nil {
			return update, err
		}
		if patch.Isolation, err = decodeString("isolation"); err != nil {
			return update, err
		}
		for key, into := range map[string]*schedule.Optional[string]{
			"model":            &patch.Model,
			"modeId":           &patch.ModeID,
			"thinkingOptionId": &patch.ThinkingOptionID,
		} {
			if value, ok := config[key]; ok {
				if *into, err = decodeOptional[string](value); err != nil {
					return update, err
				}
			}
		}
		if value, ok := config["archiveOnFinish"]; ok && string(value) != "null" {
			var archive bool
			if err := json.Unmarshal(value, &archive); err != nil {
				return update, err
			}
			patch.ArchiveOnFinish = &archive
		}
		update.NewAgentConfig = patch
	}
	return update, nil
}

// decodeOptional reads a field that is present: null clears it, anything else sets it.
func decodeOptional[T any](value json.RawMessage) (schedule.Optional[T], error) {
	if string(value) == "null" {
		return schedule.Present[T](nil), nil
	}
	var decoded T
	if err := json.Unmarshal(value, &decoded); err != nil {
		return schedule.Optional[T]{}, err
	}
	return schedule.Present(&decoded), nil
}

func (s *Server) handleAgentPermissionResponse(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		AgentID   string         `json:"agentId"`
		RequestID string         `json:"requestId"`
		Response  map[string]any `json:"response"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.AgentID == "" || req.RequestID == "" {
		return
	}
	reject := func(problem string) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "agent.permission.respond.request", "error": problem,
		})
	}
	if req.Response["behavior"] != "allow" && req.Response["behavior"] != "deny" {
		reject("Invalid permission response")
		return
	}
	actor, _ := s.verifiedChiefActor(sink, "", false)
	mp := s.runtimeForRead(req.AgentID)
	if mp == nil {
		reject("Request is no longer pending")
		return
	}
	mp.permissionMu.Lock()
	defer mp.permissionMu.Unlock()
	var pending map[string]any
	for _, p := range mp.session.PendingPermissions() {
		if p["id"] == req.RequestID {
			pending = p
			break
		}
	}
	if pending == nil {
		reject("Request is no longer pending")
		return
	}
	if actor != "" && !canAnswerQuestion(actor, mp.recordSnapshot(), pending, req.Response) {
		reject("Only the user can decide this permission request")
		return
	}
	if err := mp.session.RespondToPermission(req.RequestID, req.Response); err != nil {
		reject(err.Error())
		return
	}
	input := store.AgentInput{ActorAgentID: actor, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), RequestID: req.RequestID}
	input.Kind = "response"
	input.RequestKind, _ = pending["kind"].(string)
	input.Behavior, _ = req.Response["behavior"].(string)
	input.SelectedActionID, _ = req.Response["selectedActionId"].(string)
	if input.RequestKind == "question" && input.Behavior == "allow" {
		updated, _ := req.Response["updatedInput"].(map[string]any)
		input.Answers, _ = updated["answers"].(map[string]any)
	}
	if err := s.store.RecordAgentInput(req.AgentID, input); err != nil {
		slog.Warn("could not record permission decision", "agentId", req.AgentID, "error", err)
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.permission.respond.response", map[string]any{
		"agentId": req.AgentID, "requestId": req.RequestID,
	})
	// Native admission does not imply settlement (or that the current stage is final).
	if admission, ok := mp.session.(interface{ PermissionResponsesAreAdmissions() bool }); ok && admission.PermissionResponsesAreAdmissions() {
		return
	}
	// An accepted response need not produce a separate provider resolution event.
	if len(mp.session.PendingPermissions()) == 0 {
		s.clearAgentPermissionAttention(req.AgentID)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	s.broadcastSessionMsg("agent_stream", map[string]any{
		"agentId":   req.AgentID,
		"provider":  mp.recordSnapshot().Provider,
		"timestamp": nowStr,
		"event": map[string]any{
			"type":       "permission_resolved",
			"provider":   mp.recordSnapshot().Provider,
			"requestId":  req.RequestID,
			"resolution": req.Response,
		},
	})
	// The permission store keys off this dedicated message; the stream event only updates the
	// inline card.
	s.broadcastSessionMsg("agent_permission_resolved", map[string]any{
		"agentId":    req.AgentID,
		"requestId":  req.RequestID,
		"resolution": req.Response,
	})
}

func (s *Server) handlePiManageBackgroundTerminal(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
		TaskID    string `json:"taskId"`
	}
	var tasks []sdk.BackgroundTask
	var responseError any
	if err := json.Unmarshal(raw, &req); err != nil {
		responseError = err.Error()
	} else if req.TaskID != "" && !s.authorizationForSink(sink).Has("workspace.write") {
		responseError = "Permission denied: stopping background work requires workspace.write"
	} else {
		// Use the replacement lane without loading a cold runtime. A background control
		// must never resurrect a session, and a response belongs only to this generation.
		s.mu.Lock()
		mp := s.agents[req.AgentID]
		s.mu.Unlock()
		release := s.beginLifecycleMutation(req.AgentID)
		defer release()
		var session interface {
			ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error)
		}
		ok := false
		if mp != nil {
			session, ok = mp.session.(interface {
				ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error)
			})
		}
		if !ok {
			responseError = "Background work requires a running agent with native task support"
		} else if err := s.checkAgentControl(mp); err != nil {
			responseError = err.Error()
		} else {
			// Do not trust a stale client row, even if its native ID still looks valid.
			var err error
			tasks, err = session.ManageBackgroundTerminal(ctx, "")
			if err == nil && req.TaskID != "" {
				allowed := false
				for _, task := range tasks {
					if task.ID == req.TaskID && task.Status == "running" && task.CanStop {
						allowed = true
						break
					}
				}
				if !s.authorizationForSink(sink).Has("workspace.write") {
					err = fmt.Errorf("Permission denied: stopping background work requires workspace.write")
				} else if err = s.checkAgentControl(mp); err == nil {
					if !allowed {
						err = fmt.Errorf("Background task is no longer stoppable: %s", req.TaskID)
					} else {
						tasks, err = session.ManageBackgroundTerminal(ctx, req.TaskID)
					}
				}
			}
			if err == nil && req.TaskID != "" && !s.authorizationForSink(sink).Has("workspace.write") {
				err = fmt.Errorf("Permission denied: stopping background work requires workspace.write")
			}
			if err == nil {
				err = s.checkAgentControl(mp)
			}
			if err != nil {
				tasks = nil
				responseError = err.Error()
			}
		}
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.pi.manage_background_terminal.response", map[string]any{
		"requestId": req.RequestID,
		"tasks":     tasks,
		"error":     responseError,
	})
}

func (s *Server) handleProviderSubagentsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID     string `json:"requestId"`
		ParentAgentID string `json:"parentAgentId"`
	}
	_ = json.Unmarshal(raw, &req)
	mp, _, err := s.readRuntime(req.ParentAgentID)
	if err != nil || mp == nil {
		// The roster lives in the running provider process; a collected agent has none to report.
		// An agent that cannot be resumed at all still says why.
		var responseError any
		if err != nil {
			responseError = err.Error()
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.provider_subagents.list.response", map[string]any{
			"requestId":     req.RequestID,
			"parentAgentId": req.ParentAgentID,
			"subagents":     []any{},
			"error":         responseError,
		})
		return
	}
	subs := mp.session.ListSubagents(req.ParentAgentID)
	_ = s.sendSessionMsg(ctx, sink, "agent.provider_subagents.list.response", map[string]any{
		"requestId":     req.RequestID,
		"parentAgentId": req.ParentAgentID,
		"subagents":     subs,
		"error":         nil,
	})
}

func (s *Server) handleProviderSubagentTimeline(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID     string `json:"requestId"`
		ParentAgentID string `json:"parentAgentId"`
		SubagentID    string `json:"subagentId"`
		Direction     string `json:"direction"`
		// Limit is omitted for "all"; the node store defaults it to 200 and treats 0 as all.
		Limit *int `json:"limit"`
		// Cursor is the sequence to resume from, for both `before` and `after`. Asking for a
		// window without a cursor means "the end of the timeline".
		Cursor *int `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &req)
	dir := req.Direction
	if dir == "" {
		dir = "tail"
	}

	mp, _, err := s.readRuntime(req.ParentAgentID)
	if err != nil || mp == nil {
		// A subagent's transcript is only reachable through the parent's provider process, so a
		// collected parent answers with an empty window. An agent that cannot be resumed at all
		// still says why.
		var responseError any
		if err != nil {
			responseError = err.Error()
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.provider_subagents.timeline.get.response", map[string]any{
			"requestId":     req.RequestID,
			"parentAgentId": req.ParentAgentID,
			"subagentId":    req.SubagentID,
			"provider":      nil,
			"direction":     dir,
			"epoch":         "",
			"reset":         false,
			"staleCursor":   false,
			"gap":           false,
			"window":        map[string]any{"minSeq": 0, "maxSeq": 0, "nextSeq": 0},
			"hasOlder":      false,
			"hasNewer":      false,
			"rows":          []any{},
			"error":         responseError,
		})
		return
	}

	sub, ok := mp.session.GetSubagent(req.ParentAgentID, req.SubagentID)
	if !ok {
		_ = s.sendSessionMsg(ctx, sink, "agent.provider_subagents.timeline.get.response", map[string]any{
			"requestId":     req.RequestID,
			"parentAgentId": req.ParentAgentID,
			"subagentId":    req.SubagentID,
			"provider":      nil,
			"direction":     dir,
			"epoch":         "",
			"reset":         false,
			"staleCursor":   false,
			"gap":           false,
			"window":        map[string]any{"minSeq": 0, "maxSeq": 0, "nextSeq": 0},
			"hasOlder":      false,
			"hasNewer":      false,
			"rows":          []any{},
			"error":         "Provider subagent not found",
		})
		return
	}

	var entries []sdk.TimelineEntry
	// A transcript the provider could not hand over is reported. An empty window would read as a
	// subagent that said nothing.
	var transcriptError any
	if file := pi.LocateSubagentSessionFile(sub, s.piSessionDir); sub.Provider == "pi" && file != "" {
		entries, _ = pi.LoadTimelineFromJSONL(file)
	} else if native, ok := mp.session.(interface {
		SubagentTimeline(string, string) ([]sdk.TimelineEntry, error)
	}); ok {
		loaded, nativeErr := native.SubagentTimeline(req.ParentAgentID, req.SubagentID)
		if nativeErr != nil {
			transcriptError = nativeErr.Error()
		}
		entries = loaded
	}
	rows := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, map[string]any{
			"item":      e.Item,
			"timestamp": e.Timestamp,
			"seq":       e.Seq,
		})
	}

	// The window semantics are what make the panel usable for a long subagent: `tail` shows the
	// most recent N with hasOlder set, `head` the first N with hasNewer set. Returning everything
	// ignores both the limit and the direction, so a subagent that ran for an hour ships its whole
	// transcript on every poll.
	total := len(rows)
	minSeq, maxSeq := 0, total
	hasOlder, hasNewer := false, false
	if req.Limit != nil {
		limit := *req.Limit
		if limit < 0 {
			limit = 0
		}
		// A cursor restricts the window to one side of it. Without this the two directions behave
		// identically whenever the timeline is shorter than the limit, and a client paging
		// backwards sees the newest rows again instead of the ones before its cursor.
		if req.Cursor != nil && *req.Cursor > 0 && *req.Cursor <= total && dir != "tail" {
			cursor := *req.Cursor
			if dir == "after" {
				rows = rows[cursor:]
				hasOlder = cursor > 0
			} else {
				rows = rows[:cursor]
				hasNewer = true
			}
			total = len(rows)
			minSeq = 0
		}

		if limit > 0 && limit < total {
			// The protocol's directions are tail (newest N), before (older than a cursor) and
			// after (newer than a cursor). `after` reads forward from the cursor, so it keeps the
			// leading rows and reports that newer ones remain; `tail` and `before` keep the
			// trailing rows and report older ones.
			if dir == "after" {
				rows = rows[:limit]
				hasNewer = true
			} else {
				rows = rows[total-limit:]
				hasOlder = true
			}
		}
		if len(rows) > 0 {
			minSeq = 1
		}
	}

	_ = s.sendSessionMsg(ctx, sink, "agent.provider_subagents.timeline.get.response", map[string]any{
		"requestId":     req.RequestID,
		"parentAgentId": req.ParentAgentID,
		"subagentId":    req.SubagentID,
		"provider":      sub.Provider,
		"direction":     dir,
		"epoch":         "ep_sub_1",
		"reset":         false,
		"staleCursor":   false,
		"gap":           false,
		"window": map[string]any{
			"minSeq":  minSeq,
			"maxSeq":  maxSeq,
			"nextSeq": total + 1,
		},
		"hasOlder": hasOlder,
		"hasNewer": hasNewer,
		"rows":     rows,
		"error":    transcriptError,
	})
}

// hostedAppBaseURL is the web app origin that pairs with this build's release channel.
//
// A beta build has to hand out the beta app: the two channels are separate deployments, and a link
// that opens the stable app for a beta daemon sends the tester to a client of the other channel.
// The relay endpoint cannot decide this. Both channels default to the hosted relay, and pointing a
// daemon at another one is an operator choice that says nothing about which app the tester wants.
func hostedAppBaseURL(version string) string {
	if strings.Contains(version, "-") {
		return "https://app-beta.byspace.cc.cd"
	}
	return "https://app.byspace.cc.cd"
}

type PairingOfferIdentity struct {
	ServerID     string
	PublicKeyB64 string
	Version      string
}

type PairingOfferTarget struct {
	RelayEndpoint string
	UseTLS        bool
	AppBaseURL    string
	Label         string
}

// BuildPairingOfferURL constructs a ConnectionOfferV2 fragment URL (#offer=<base64url>).
func (s *Server) BuildPairingOfferURL(target PairingOfferTarget) (string, error) {
	return BuildPairingOfferURLForHome(PairingOfferIdentity{
		ServerID:     s.serverID,
		PublicKeyB64: s.pubKeyB64,
		Version:      s.version,
	}, target)
}

// BuildPairingOfferURLForHome mints a pairing offer from a home's identity alone.
//
// The offer needs the server id, the public key, the version, the relay endpoint, its label and
// the Web base URL — nothing else. The CLI calls this to mint links when no daemon is reachable,
// and it must not construct a Server to do so: server.New runs the daemon's boot path (ensuring
// the home workspace, writing the CLI credential, rebuilding the workspace registry, restoring
// terminal sessions), so a `byspace pair` against an unreachable daemon would mutate a home it was
// only asked to read. Reading the two identity files keeps the command side-effect free.
func BuildPairingOfferURLForHome(identity PairingOfferIdentity, target PairingOfferTarget) (string, error) {
	ep := strings.TrimSpace(target.RelayEndpoint)
	if ep == "" {
		return "", errors.New("relay endpoint is required")
	}
	useTLS := target.UseTLS
	normalized, resolvedTLS, err := store.NormalizeRelayAddress(ep, &useTLS)
	if err != nil {
		return "", fmt.Errorf("relay endpoint %q: %w", target.RelayEndpoint, err)
	}
	ep = normalized
	useTLS = resolvedTLS
	baseURL := strings.TrimSpace(target.AppBaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("BYSPACE_APP_BASE_URL"))
	}
	if baseURL == "" {
		baseURL = hostedAppBaseURL(identity.Version)
	}

	hostname, _ := os.Hostname()
	offer := map[string]any{
		"v":                  2,
		"serverId":           identity.ServerID,
		"daemonPublicKeyB64": identity.PublicKeyB64,
		"relay": map[string]any{
			"endpoint": ep,
			"useTls":   useTLS,
		},
		"hostname": hostname,
	}
	if trimmedLabel := strings.TrimSpace(target.Label); trimmedLabel != "" {
		offer["label"] = trimmedLabel
	}
	b, err := json.Marshal(offer)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(b)
	return strings.TrimRight(baseURL, "/") + "/#offer=" + encoded, nil
}

// StoredAppBaseURL is the app origin this home is configured for.
//
// Exported because the CLI mints pairing offers in-process when no daemon is reachable, and it has
// to name the same origin the running daemon would.
func StoredAppBaseURL(cfg map[string]any) string {
	return storedAppBaseURL(cfg)
}

func storedAppBaseURL(cfg map[string]any) string {
	if app, ok := cfg["app"].(map[string]any); ok {
		if v, ok := app["baseUrl"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *Server) handleGetPairingOffer(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)

	// Pairing offers exist only for enabled Relay endpoints: a disabled endpoint cannot be dialled,
	// and a scanned QR that silently fails is worse than reporting no offer.
	endpoints, err := s.effectiveRelayEndpoints()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "daemon.get_pairing_offer.request",
			"error": err.Error(), "code": "relay_config_invalid",
		})
		return
	}
	built, err := BuildPairingOffers(PairingOfferBuildInput{
		Identity: PairingOfferIdentity{
			ServerID:     s.serverID,
			PublicKeyB64: s.pubKeyB64,
			Version:      s.version,
		},
		AppBaseURL: storedAppBaseURL(s.store.LoadDaemonConfig()),
		Endpoints:  endpoints,
	})
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "daemon.get_pairing_offer.request",
			"error": err.Error(), "code": "pairing_offer_failed",
		})
		return
	}
	offers := make([]map[string]any, 0, len(built))
	for _, offer := range built {
		offers = append(offers, map[string]any{
			"endpointId": offer.EndpointID,
			"label":      offer.Label,
			"address":    offer.Address,
			"useTls":     offer.UseTLS,
			"url":        offer.URL,
		})
	}
	_ = s.sendSessionMsg(ctx, sink, "daemon.get_pairing_offer.response", map[string]any{
		"requestId": req.RequestID,
		"offers":    offers,
	})
}

func (s *Server) handleDiagnostics(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	_ = s.sendSessionMsg(ctx, sink, "diagnostics.response", map[string]any{
		"requestId":  req.RequestID,
		"diagnostic": s.buildDaemonDiagnosticsReport(),
	})
}

// broadcastTurnCanceled tells clients a turn will never produce a result.
//
// Ported from prepareAgentForClosure, which cancels every waiter with `turn_canceled` when an
// agent closes. Without it a `wait_for_finish` blocks until its own timeout even though the
// agent is already gone.
func (s *Server) broadcastTurnCanceled(rec store.AgentRecord, turnID, reason string) {
	s.broadcastSessionMsg("agent_stream", map[string]any{
		"agentId":   rec.ID,
		"provider":  rec.Provider,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"event": map[string]any{
			"type":     "turn_canceled",
			"provider": rec.Provider,
			"turnId":   turnID,
			"reason":   reason,
		},
	})
}

// firstAgentContextSeed extracts the prompt text the naming model should read.
func firstAgentContextSeed(ctx map[string]any) string {
	if ctx == nil {
		return ""
	}
	for _, key := range []string{"prompt", "text", "message", "initialPrompt"} {
		if value, ok := ctx[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// namingModel returns the configured metadata-generation model, or "" for pi's default.
func (s *Server) namingModel() string {
	cfg := s.store.LoadDaemonConfig()
	if cfg == nil {
		return ""
	}
	meta, ok := cfg["metadataGeneration"].(map[string]any)
	if !ok {
		return ""
	}
	if model, ok := meta["model"].(string); ok {
		return strings.TrimSpace(model)
	}
	return ""
}

func (s *Server) registerAgentWorktreeWorkspace(ctx context.Context, prj store.ProjectRecord, wtPath string) (store.WorkspaceRecord, error) {
	absWt, err := filepath.Abs(wtPath)
	if err == nil {
		wtPath = absWt
	}
	branch := ""
	var branchPtr *string
	if b, bErr := workspace.BranchName(ctx, wtPath); bErr == nil {
		if trimmed := strings.TrimSpace(b); trimmed != "" && !strings.EqualFold(trimmed, "HEAD") {
			branch = trimmed
			branchPtr = &branch
		}
	}
	if conflict, cErr := s.store.FindActiveWorkspaceConflict(wtPath, prj.ProjectID, prj.Kind, branch, prj.RootPath, ""); cErr != nil {
		return store.WorkspaceRecord{}, cErr
	} else if conflict != nil {
		return store.WorkspaceRecord{}, conflict
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	wtCopy := wtPath
	repoRoot := prj.RootPath
	wsRec := store.WorkspaceRecord{
		WorkspaceID:            store.NewWorkspaceID(),
		ProjectID:              prj.ProjectID,
		Cwd:                    wtPath,
		Kind:                   "worktree",
		DisplayName:            store.DeriveWorkspaceDisplayName(wtPath),
		Branch:                 branchPtr,
		WorktreeRoot:           &wtCopy,
		MainRepoRoot:           &repoRoot,
		IsBySpaceOwnedWorktree: true,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := s.store.UpsertWorkspace(wsRec); err != nil {
		return store.WorkspaceRecord{}, err
	}
	s.broadcastCheckoutStatusUpdate(ctx, wsRec.Cwd)
	s.broadcastWorkspaceUpsert(wsRec, prj)
	return wsRec, nil
}

// worktreesBaseDir is where BySpace-owned worktrees live.
func (s *Server) worktreesBaseDir() string {
	return filepath.Join(s.homeDir, "worktrees")
}

type agentWorktreeRequest struct {
	Mode      string `json:"mode"`
	NewBranch string `json:"newBranch"`
	Base      string `json:"base"`
	Branch    string `json:"branch"`
	PrNumber  int    `json:"prNumber"`
	Slug      string `json:"slug"`
}

// scheduledRunOutput picks what a schedule run reports.
//
// Ported from buildRunOutput: the assistant's last message, then the curated timeline. The fallback
// matters because a turn that produced only tool calls has no assistant text, and reporting nothing
// makes a successful run look like it did not happen. The curated timeline is what tells the user
// which tools ran.
func scheduledRunOutput(lastMessage string, timeline []sdk.TimelineItem) *string {
	if text := strings.TrimSpace(lastMessage); text != "" {
		return &text
	}
	if curated := activity.CurateAgentActivity(timeline, activity.CuratorOptions{}); curated != "No activity to display." {
		trimmed := strings.TrimSpace(curated)
		if trimmed != "" {
			return &trimmed
		}
	}
	return nil
}
