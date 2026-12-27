package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

type skillsOperationContext struct {
	sourceDir      string
	userHome       string
	selection      map[string]any
	targets        []string
	selectionSaved bool
}

// wireSkillOps strips the daemon-internal install targets from the convergence plan.
// The client protocol's AgentSkillOperation carries only kind and name; targets stays
// here for apply/removal and for the separate `targets` status summary.
func wireSkillOps(ops []skillOp) []map[string]any {
	out := make([]map[string]any, 0, len(ops))
	for _, op := range ops {
		out = append(out, map[string]any{"kind": op.Kind, "name": op.Name})
	}
	return out
}

func (s *Server) loadSkillsOperationContext(ctx context.Context, sink frameSink, requestID, requestType string) (*skillsOperationContext, bool) {
	cfg := s.store.LoadDaemonConfig()
	selection, selectionSaved := cfg["skillsSelection"].(map[string]any)
	if !selectionSaved || selection == nil {
		selection = defaultSkillSelection()
	}
	targets := []string{"agents", "claude"}
	if rawTargets, ok := cfg["skillTargets"].([]any); ok && len(rawTargets) > 0 {
		targets = nil
		for _, item := range rawTargets {
			if target, ok := item.(string); ok {
				targets = append(targets, target)
			}
		}
	}
	sourceDir, sourceErr := s.resolveSkillsSourceDir()
	if sourceErr != nil {
		s.sendSkillsFailure(ctx, sink, requestID, requestType, "skills_unavailable", sourceErr)
		return nil, false
	}
	userHome, homeErr := os.UserHomeDir()
	if homeErr != nil {
		s.sendSkillsFailure(ctx, sink, requestID, requestType, "skills_unavailable", fmt.Errorf("cannot resolve the user home for skills: %w; set HOME and retry", homeErr))
		return nil, false
	}
	return &skillsOperationContext{
		sourceDir:      sourceDir,
		userHome:       userHome,
		selection:      selection,
		targets:        targets,
		selectionSaved: selectionSaved,
	}, true
}

func (s *Server) handleSkillsGetStatus(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)
	const requestType = "agent.skills.get_status.request"
	operation, ok := s.loadSkillsOperationContext(ctx, sink, base.RequestID, requestType)
	if !ok {
		return
	}
	status := getSkillsStatus(operation.sourceDir, operation.userHome, operation.selection, operation.targets)
	response := map[string]any{
		"requestId":      base.RequestID,
		"state":          status.State,
		"ops":            wireSkillOps(status.Ops),
		"available":      status.Available,
		"installed":      status.Installed,
		"selection":      operation.selection,
		"targets":        status.Targets,
		"selectionSaved": operation.selectionSaved,
		"error":          nil,
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.skills.get_status.response", response)
}

func (s *Server) handleSkillsReconcile(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)
	const requestType = "agent.skills.reconcile.request"
	operation, ok := s.loadSkillsOperationContext(ctx, sink, base.RequestID, requestType)
	if !ok {
		return
	}
	status := getSkillsStatus(operation.sourceDir, operation.userHome, operation.selection, operation.targets)
	var applyErr any
	if err := repairSkills(operation.sourceDir, operation.userHome, status); err != nil {
		applyErr = err.Error()
	}
	status = getSkillsStatus(operation.sourceDir, operation.userHome, operation.selection, operation.targets)
	response := map[string]any{
		"requestId":      base.RequestID,
		"state":          status.State,
		"ops":            wireSkillOps(status.Ops),
		"available":      status.Available,
		"installed":      status.Installed,
		"selection":      operation.selection,
		"targets":        status.Targets,
		"selectionSaved": operation.selectionSaved,
		"error":          applyErr,
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.skills.reconcile.response", response)
}

func (s *Server) handleSkillsUninstall(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)
	const requestType = "agent.skills.uninstall.request"
	operation, ok := s.loadSkillsOperationContext(ctx, sink, base.RequestID, requestType)
	if !ok {
		return
	}
	status, err := uninstallSkills(operation.sourceDir, operation.userHome, operation.selection, operation.targets)
	var applyErr any
	if err != nil {
		applyErr = err.Error()
	} else {
		// Uninstall is the user saying "not on this host". Recording it is what makes that stick:
		// a stored selection that still says "all" gets the bundle repaired back on the next
		// startup where anything drifts, so the skills reappear after the user removed them.
		operation.selection = defaultSkillSelection()
		if err := s.store.SaveDaemonConfig(map[string]any{"skillsSelection": operation.selection}); err != nil {
			s.sendSkillsSaveFailure(ctx, sink, base.RequestID, requestType, err)
			return
		}
		operation.selectionSaved = true
		status = getSkillsStatus(operation.sourceDir, operation.userHome, operation.selection, operation.targets)
	}
	response := map[string]any{
		"requestId":      base.RequestID,
		"state":          status.State,
		"ops":            wireSkillOps(status.Ops),
		"available":      status.Available,
		"installed":      status.Installed,
		"selection":      operation.selection,
		"targets":        status.Targets,
		"selectionSaved": operation.selectionSaved,
		"error":          applyErr,
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.skills.uninstall.response", response)
}

func (s *Server) handleSkillsSaveSelection(ctx context.Context, sink frameSink, raw json.RawMessage) {
	const requestType = "agent.skills.save_selection.request"
	var req struct {
		RequestID string         `json:"requestId"`
		Selection map[string]any `json:"selection"`
		Targets   []string       `json:"targets"`
		// ConfirmedRemovals is what the user agreed to delete. A save that would remove managed
		// directories the request did not name is refused with the list, so the question and the
		// deletion cannot drift apart.
		ConfirmedRemovals []string `json:"confirmedRemovals"`
	}
	_ = json.Unmarshal(raw, &req)
	sel := req.Selection
	if sel == nil {
		sel = defaultSkillSelection()
	}
	targets := req.Targets
	sourceDir, sourceErr := s.resolveSkillsSourceDir()
	if sourceErr != nil {
		s.sendSkillsSaveFailure(ctx, sink, req.RequestID, requestType, sourceErr)
		return
	}
	userHome, homeErr := os.UserHomeDir()
	if homeErr != nil {
		s.sendSkillsSaveFailure(ctx, sink, req.RequestID, requestType, fmt.Errorf("cannot resolve the user home for skills: %w; set HOME and retry", homeErr))
		return
	}

	// Narrowing the install targets deletes the copies in the dropped homes. Ask first: the directories can
	// contain files the user put there, and the client can only show the question if the daemon names the
	// skills. Answering with a plan means nothing is deleted yet.
	pending := getSkillsStatus(sourceDir, userHome, sel, targets)
	if removals := unconfirmedRemovals(pending.Ops, req.ConfirmedRemovals); len(removals) > 0 {
		_ = s.sendSessionMsg(ctx, sink, "agent.skills.save_selection.response", map[string]any{
			"requestId":            req.RequestID,
			"state":                pending.State,
			"ops":                  wireSkillOps(pending.Ops),
			"available":            pending.Available,
			"installed":            pending.Installed,
			"selection":            sel,
			"targets":              pending.Targets,
			"selectionSaved":       true,
			"confirmationRequired": map[string]any{"removals": removals},
			"error":                nil,
		})
		return
	}

	// Copy first, record second. A failure after the record was written would leave the daemon advertising a
	// selection it never installed — and the client renders that record back as the current choice.
	if err := applySkillsStatus(sourceDir, userHome, pending); err != nil {
		// The save failed, so the request failed. A response carrying an `error` field would look like
		// success to the client — it resolves on the response type and never reads the field, so the
		// failure would surface as a silently unchanged selection. `rpc_error` is what makes the caller's
		// promise reject, which is how node's HTTP failure reaches the UI.
		s.sendSkillsSaveFailure(ctx, sink, req.RequestID, requestType, err)
		return
	}
	if err := s.store.SaveDaemonConfig(map[string]any{
		"skillsSelection": sel,
		"skillTargets":    targets,
	}); err != nil {
		s.sendSkillsSaveFailure(ctx, sink, req.RequestID, requestType, err)
		return
	}
	status := getSkillsStatus(sourceDir, userHome, sel, targets)
	_ = s.sendSessionMsg(ctx, sink, "agent.skills.save_selection.response", map[string]any{
		"requestId":            req.RequestID,
		"state":                status.State,
		"ops":                  wireSkillOps(status.Ops),
		"available":            status.Available,
		"installed":            status.Installed,
		"selection":            sel,
		"targets":              status.Targets,
		"selectionSaved":       true,
		"confirmationRequired": nil,
	})
}

func (s *Server) sendSkillsFailure(ctx context.Context, sink frameSink, requestID, requestType, code string, err error) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType,
		"error": err.Error(), "code": code,
	})
}

func (s *Server) sendSkillsSaveFailure(ctx context.Context, sink frameSink, requestID, requestType string, err error) {
	s.sendSkillsFailure(ctx, sink, requestID, requestType, "skills_save_failed", err)
}
