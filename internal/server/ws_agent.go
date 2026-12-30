package server

import (
	"bytes"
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
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func (s *Server) handleSetAgentModel(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		ExpectedProvider string  `json:"expectedProvider"`
		RequestID        string  `json:"requestId"`
		AgentID          string  `json:"agentId"`
		ModelID          *string `json:"modelId"`
	}
	_ = json.Unmarshal(raw, &req)
	accepted, err := s.commands().setAgentModel(ctx, req.ExpectedProvider, req.AgentID, req.ModelID)
	_ = s.sendSessionMsg(ctx, sink, "agent.model.set.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  accepted,
		"error":     errorText(err),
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
	accepted, notice, err := s.commands().setAgentThinking(ctx, req.ExpectedProvider, req.AgentID, req.ThinkingOptionID)
	_ = s.sendSessionMsg(ctx, sink, "agent.thinking.set.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  accepted,
		"error":     errorText(err),
		"notice":    agentnotices.ToPayload(notice),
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
	accepted, notice, err := s.commands().setAgentMode(ctx, req.ExpectedProvider, req.AgentID, req.ModeID)
	_ = s.sendSessionMsg(ctx, sink, "agent.mode.set.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  accepted,
		"error":     errorText(err),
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
	req.Config.ModelRequested = modelRequested
	req.Config.ThinkingRequested = thinkingRequested

	accepted, err := s.commands().applyAgentConfig(ctx, req.ExpectedProvider, req.AgentID, req.Config)
	_ = s.sendSessionMsg(ctx, sink, "agent.config.apply.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  accepted,
		"error":     errorText(err),
	})
}

func (s *Server) handleDeleteAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
	}
	_ = json.Unmarshal(raw, &req)
	if err := s.commands().deleteAgent(ctx, req.AgentID); err != nil {
		code, message, cause := deleteRPCFailure(err)
		logErr := err
		if cause != nil {
			logErr = cause
		}
		slog.Warn("could not delete agent", "agentId", req.AgentID, "code", code, "error", logErr)
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "agent.delete.request",
			"code": code, "error": message,
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "agent_deleted", map[string]any{
		"agentId":   req.AgentID,
		"requestId": req.RequestID,
	})
	_ = s.sendSessionMsg(ctx, sink, "agent.delete.response", map[string]any{
		"agentId":   req.AgentID,
		"requestId": req.RequestID,
		"error":     nil,
	})
}

var (
	errArchiveChiefMain = errors.New("Chief main session cannot be archived")
	errArchiveNotFound  = errors.New("agent not found")
)

// Only stable categories and safe explanations cross the wire. Provider
// failures and filesystem errors can contain private paths or command output.
func archiveRPCFailure(err error) (code, message string) {
	switch {
	case errors.Is(err, errArchiveChiefMain):
		return "chief_main_session", errArchiveChiefMain.Error()
	case errors.Is(err, errArchiveNotFound):
		return "agent_not_found", "Agent not found"
	case isAgentArchivePersistenceError(err):
		return "agent_archive_storage", "Could not save archived agent"
	default:
		return "agent_archive_failed", "Could not archive agent"
	}
}

func (s *Server) handleArchiveAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
	}
	_ = json.Unmarshal(raw, &req)
	committed, err := s.commands().archiveAgent(ctx, req.AgentID, req.RequestID)
	if err != nil {
		code, message := archiveRPCFailure(err)
		slog.Warn("could not archive agent", "agentId", req.AgentID, "code", code, "error", err)
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "agent.archive.request", "code": code, "error": message,
		})
		return
	}
	archivedAt := any(nil)
	if committed.Root != nil && committed.Root.ArchivedAt != nil {
		archivedAt = *committed.Root.ArchivedAt
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.archive.response", map[string]any{
		"requestId":  req.RequestID,
		"agentId":    req.AgentID,
		"archivedAt": archivedAt,
		"error":      nil,
	})
}

func (s *Server) archiveAgentByID(ctx context.Context, agentID, requestID string) error {
	committed, err := s.archiveAgentLifecycle(ctx, agentID, requestID)
	if err != nil {
		return err
	}
	return committed.shutdownErr
}

func (s *Server) archiveAgentLifecycle(ctx context.Context, agentID, requestID string) (archiveCommit, error) {
	plan, err := s.store.PlanAgentArchive(agentID)
	if err != nil {
		return archiveCommit{}, wrapAgentArchivePersistenceError(err)
	}
	if plan.Root == nil {
		return archiveCommit{}, errArchiveNotFound
	}
	if agentlabels.IsChiefMainSession(plan.Root.Labels) {
		return archiveCommit{}, errArchiveChiefMain
	}
	committed, err := s.commitArchive(ctx, plan, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return committed, err
	}
	// Duplicate requests acknowledge the existing stamp, even when no new
	// changes were necessary. Workspace Undo depends on that exact identity.
	if isClientHiddenAgent(*committed.Root) {
		return committed, nil
	}
	s.broadcastSessionMsg("agent_archived", map[string]any{
		"agentId":    agentID,
		"archivedAt": *committed.Root.ArchivedAt,
		"requestId":  requestID,
	})
	return committed, nil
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

	var adoption *agentAdoption
	if followID, adopting := req.Labels[agentlabels.ChiefFollowAgentIDLabel]; adopting {
		actor, err := s.verifiedChiefActor(sink, followID, true)
		chief, readErr := s.store.GetAgent(actor)
		if err != nil || actor != followID || readErr != nil || chief == nil || chief.ArchivedAt != nil || !agentlabels.IsChiefMainSession(chief.Labels) {
			_ = s.sendSessionMsg(ctx, sink, "agent.update.response", map[string]any{
				"requestId": req.RequestID, "agentId": req.AgentID, "accepted": false,
				"error": "Only the authenticated main Chief can adopt an Agent",
			})
			return
		}
		adoption = &agentAdoption{Actor: actor, FollowID: followID, ReviewKey: s.chief.reviewDestination(*chief)}
	}
	err := s.commands().updateAgent(agentUpdateInput{
		AgentID: req.AgentID,
		Name:    req.Name,
		Labels:  req.Labels,
		Adopt:   adoption,
	})
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "agent.update.response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.update.response", map[string]any{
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
	_ = s.sendSessionMsg(ctx, sink, "agent.commands.list.response", map[string]any{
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
	spec, _, err := providers.ProviderSpecForLaunch(provider, providerConfig)
	if err != nil {
		return []sdk.SlashCommand{}, err.Error()
	}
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
		Env:           s.agentEnvForConfig(store.AgentRecord{Provider: provider}, "", os.Environ(), providerConfig),
		FeatureValues: featureValuesOfDraft(draft),
		HomeDir:       s.homeDir,
	}
	launch.PiCommand = s.piCommand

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
	_ = s.sendSessionMsg(ctx, sink, "workspace.worktree.create.response", map[string]any{
		"workspace":       nil,
		"error":           errorMessage,
		"errorCode":       errorCode,
		"setupTerminalId": nil,
		"requestId":       requestID,
	})
}

func rawWorktreeCreateFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("request body must be a JSON object")
	}
	return fields, nil
}

func rawWorktreeCreateString(fields map[string]json.RawMessage, key string) string {
	value, _ := rawWorktreeCreateOptionalString(fields, key)
	return value
}

func rawWorktreeCreateOptionalString(fields map[string]json.RawMessage, key string) (string, bool) {
	raw, present := fields[key]
	if !present {
		return "", true
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", true
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func rawWorktreeCreateNameContext(fields map[string]json.RawMessage) (string, bool) {
	raw, present := fields["nameContext"]
	if !present {
		return "", true
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	return rawWorktreeCreateString(fields, "nameContext"), true
}

func decodeWorktreeCreateRequest(
	fields map[string]json.RawMessage,
	firstAgent *workspaceFirstAgent,
) (protocoldto.CreateBySpaceWorktreeRequest, error) {
	normalized := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		normalized[key] = value
	}
	if firstAgent != nil {
		context := make(map[string]any, 2)
		if firstAgent.Prompt != "" {
			context["prompt"] = firstAgent.Prompt
		}
		if firstAgent.Attachments != nil {
			context["attachments"] = firstAgent.Attachments
		}
		encodedContext, err := json.Marshal(context)
		if err != nil {
			return protocoldto.CreateBySpaceWorktreeRequest{}, err
		}
		normalized["firstAgentContext"] = encodedContext
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return protocoldto.CreateBySpaceWorktreeRequest{}, err
	}
	var req protocoldto.CreateBySpaceWorktreeRequest
	if err := json.Unmarshal(encoded, &req); err != nil {
		return protocoldto.CreateBySpaceWorktreeRequest{}, err
	}
	return req, nil
}

func (s *Server) handleCreateBySpaceWorktree(ctx context.Context, sink frameSink, raw json.RawMessage) {
	fields, fieldsErr := rawWorktreeCreateFields(raw)
	if fieldsErr != nil {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, "", "invalid_request", "Invalid worktree create request: "+fieldsErr.Error())
		return
	}
	requestID := rawWorktreeCreateString(fields, "requestId")
	branchName, branchNameValid := rawWorktreeCreateOptionalString(fields, "branchName")
	// Unmarshal already validated the JSON. The field is optional, not nullable;
	// the explicit slug and branch still determine the worktree name.
	if _, valid := rawWorktreeCreateNameContext(fields); !valid {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "nameContext must be a string")
		return
	}
	if !branchNameValid {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "Invalid worktree create request: branchName must be a string")
		return
	}

	firstAgent, firstAgentErr := parseWorkspaceFirstAgent(fields["firstAgentContext"])
	if firstAgentErr != nil {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", firstAgentErr.Error())
		return
	}

	var req protocoldto.CreateBySpaceWorktreeRequest
	decodeErr := json.Unmarshal(raw, &req)
	if decodeErr != nil {
		// The generated first-agent contract validates the semantic rules. Its flattened union DTO
		// needs this adapter for variant-specific extra fields and equivalent JSON numbers.
		if retryReq, retryErr := decodeWorktreeCreateRequest(fields, firstAgent); retryErr == nil {
			req = retryReq
			decodeErr = nil
		}
	}
	if decodeErr != nil {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "Invalid worktree create request: "+decodeErr.Error())
		return
	}
	if req.RequestId != "" {
		requestID = req.RequestId
	}
	if req.Type != "" && req.Type != "workspace.worktree.create.request" {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "Invalid worktree create request: unexpected type")
		return
	}
	if len(bytes.TrimSpace(fields["nameContext"])) > 0 && req.NameContext == nil {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "nameContext must be a string")
		return
	}
	if (firstAgent != nil) != (req.FirstAgentContext != nil) {
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, "invalid_request", "Invalid firstAgentContext")
		return
	}

	worktreeSlug := derefString(req.WorktreeSlug)
	// Normalize a supplied slug with the same rules the client uses, so a name that passed in
	// the UI is not rejected here and a third-party client's name is held to the same standard.
	if normalized := workspace.NormalizeWorktreeSlug(worktreeSlug); normalized != "" {
		worktreeSlug = normalized
	}

	intentInput := workspace.WorktreeIntentInput{
		WorktreeSlug: worktreeSlug,
		BranchName:   branchName,
		RefName:      derefString(req.RefName),
		Action:       derefString(req.Action),
	}
	if req.CheckoutSource != nil {
		intentInput.CheckoutSource = &workspace.CheckoutSource{
			Kind:        req.CheckoutSource.Kind,
			Forge:       derefString(req.CheckoutSource.Forge),
			Number:      req.CheckoutSource.Number,
			ProjectPath: derefString(req.CheckoutSource.ProjectPath),
		}
	}

	wsRec, prj, err := s.createWorktreeWorkspaceWithProject(ctx, req.Cwd, derefString(req.ProjectId), intentInput, firstAgent, true)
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
		s.sendCreateBySpaceWorktreeFailure(ctx, sink, requestID, errCode, errMsg)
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
		"requestId":       requestID,
	}
	if setupSkippedReason != nil {
		respPayload["setupSkippedReason"] = setupSkippedReason
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.worktree.create.response", respPayload)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefBool(value *bool) bool {
	return value != nil && *value
}

func derefInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func (s *Server) handleBySpaceWorktreeList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.BySpaceWorktreeListRequest
	_ = json.Unmarshal(raw, &req)
	if req.Type != "" && req.Type != "workspace.worktree.list.request" {
		return
	}
	root := strings.TrimSpace(derefString(req.RepoRoot))
	if root == "" {
		root = derefString(req.Cwd)
	}
	wts, err := workspace.ListWorktrees(ctx, root)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.worktree.list.response", map[string]any{
			"worktrees": []any{},
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestId,
		})
		return
	}
	if checker := s.scopeCheckerForRequest(ctx, sink); checker != nil {
		filtered := make([]workspace.WorktreeEntry, 0, len(wts))
		for _, wt := range wts {
			if checker.allowsPath(wt.WorktreePath) {
				filtered = append(filtered, wt)
			}
		}
		wts = filtered
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.worktree.list.response", map[string]any{
		"worktrees": wts,
		"error":     nil,
		"requestId": req.RequestId,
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
	_ = s.sendSessionMsg(ctx, sink, "checkout.diff.subscribe.response", map[string]any{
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

var errCommitMessageRequired = errors.New("A commit message is required")

func (s *Server) checkoutCommitMessage(ctx context.Context, cwd, message string) string {
	if trimmed := strings.TrimSpace(message); trimmed != "" {
		return trimmed
	}
	// The Commit action can omit a message. Never launch a Git editor from
	// the daemon when there is no diff or generation is unavailable.
	diff, err := workspace.GetDiffSummaryForPrompt(ctx, cwd)
	hasDiff := err == nil && strings.TrimSpace(diff) != ""
	if !hasDiff {
		return ""
	}
	genCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	generated, err := s.generateCommitMessage(genCtx, cwd, diff)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(generated)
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

	// Acquire before reading the index, even when generating a message. A
	// request that sees a squash in progress must not run later against its
	// recovery state. Release before publishing the result.
	err := workspace.WithCheckoutMutation(ctx, req.Cwd, func() error {
		message := s.checkoutCommitMessage(ctx, req.Cwd, req.Message)
		if message == "" {
			return errCommitMessageRequired
		}
		return workspace.CommitWithOptions(ctx, req.Cwd, message, addAll)
	})
	// The commit empties the working comparison; the watcher would also report it, but a pane must
	// not depend on a watcher that may be degraded.
	s.diffEngine.InvalidateCwd(req.Cwd)
	if err != nil {
		code := "git_error"
		if errors.Is(err, errCommitMessageRequired) {
			code = "message_required"
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.commit.response", map[string]any{
			"cwd":       req.Cwd,
			"success":   false,
			"error":     map[string]any{"code": code, "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "checkout.commit.response", map[string]any{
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
	err := json.Unmarshal(raw, &req)
	if err != nil || strings.TrimSpace(req.Cwd) == "" || len(req.Paths) == 0 {
		err = errors.New("discard requires a checkout and selected paths")
	} else {
		err = workspace.WithCheckoutMutation(ctx, req.Cwd, func() error {
			checker := s.scopeCheckerForRequest(ctx, sink)
			if checker == nil {
				return workspace.DiscardPaths(ctx, req.Cwd, req.Paths)
			}
			return workspace.DiscardPathsInScope(ctx, req.Cwd, req.Paths, checker.allowsPath)
		})
		s.diffEngine.InvalidateCwd(req.Cwd)
	}
	var failure any
	if err != nil {
		failure = map[string]any{"code": "git_error", "message": err.Error()}
	}
	_ = s.sendSessionMsg(ctx, sink, "checkout.discard_changes.response", map[string]any{
		"cwd": req.Cwd, "success": err == nil, "error": failure, "requestId": req.RequestID,
	})
}

func (s *Server) handleScheduleMessage(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID        string `json:"requestId"`
		ScheduleID       string `json:"scheduleId"`
		ID               string `json:"id"`
		ExpectedRevision string `json:"expectedRevision"`
	}
	_ = json.Unmarshal(raw, &base)
	schedID := base.ScheduleID
	if schedID == "" {
		schedID = base.ID
	}

	emitErr := func(err error) {
		code := "schedule_request_failed"
		switch {
		case errors.Is(err, schedule.ErrEditConflict):
			code = "schedule_edit_conflict"
		case errors.Is(err, schedule.ErrEditDenied):
			code = "access_denied"
		}
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId":   base.RequestID,
			"requestType": msgType,
			"error":       err.Error(),
			"code":        code,
		})
	}

	visibleSummary := func(summary schedule.Summary) schedule.Summary {
		summary.Revision = schedule.EditRevision(s.serverID, summary.ID, summary.Revision)
		return summary
	}
	// Resolve grants after execution, when the new Workspace is durable.
	visibleSchedule := func(sched *schedule.StoredSchedule) schedule.StoredSchedule {
		result := *sched
		result.Revision = schedule.EditRevision(s.serverID, result.ID, result.Revision)
		result.Runs = s.scopeCheckerForRequest(ctx, sink).visibleScheduleRuns(sched.Runs)
		return result
	}
	switch msgType {
	case "schedule.create.request":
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
		created, err := s.commands().createSchedule(schedule.CreateInput{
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
		_ = s.sendSessionMsg(ctx, sink, "schedule.create.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSummary(created.ToSummary()),
			"error":     nil,
		})

	case "schedule.list.request":
		checker := s.scopeCheckerForRequest(ctx, sink)
		summaries, err := s.queries().listSchedules(checker)
		if err != nil {
			emitErr(err)
			return
		}
		for i, item := range summaries {
			summaries[i] = visibleSummary(item)
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.list.response", map[string]any{
			"requestId": base.RequestID,
			"schedules": summaries,
			"error":     nil,
		})

	case "schedule.inspect.request":
		sched, err := s.queries().inspectSchedule(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.inspect.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSchedule(sched),
			"error":     nil,
		})

	case "schedule.logs.request":
		runs, err := s.queries().scheduleLogs(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.logs.response", map[string]any{
			"requestId": base.RequestID,
			"runs":      s.scopeCheckerForRequest(ctx, sink).visibleScheduleRuns(runs),
			"error":     nil,
		})

	case "schedule.pause.request":
		sched, err := s.commands().pauseSchedule(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.pause.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSummary(sched.ToSummary()),
			"error":     nil,
		})

	case "schedule.resume.request":
		sched, err := s.commands().resumeSchedule(schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.resume.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSummary(sched.ToSummary()),
			"error":     nil,
		})

	case "schedule.delete.request":
		if err := s.commands().deleteSchedule(schedID); err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.delete.response", map[string]any{
			"requestId":  base.RequestID,
			"scheduleId": schedID,
			"error":      nil,
		})

	case "schedule.run_once.request":
		// The run belongs to the daemon, not to this connection: a client that goes away mid-run
		// must not cancel the agent it started.
		sched, err := s.commands().runScheduleOnce(ctx, schedID)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.run_once.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSchedule(sched),
			"error":     nil,
		})

	case "schedule.update.request":
		update, err := parseScheduleUpdate(raw, schedID)
		if err != nil {
			emitErr(err)
			return
		}
		if base.ExpectedRevision == "" {
			emitErr(errors.New("expectedRevision is required"))
			return
		}
		checker := s.scopeCheckerForRequest(ctx, sink)
		update.Edit = &schedule.EditPrecondition{HostID: s.serverID, ExpectedRevision: base.ExpectedRevision, Allowed: func(target schedule.Target) bool {
			return (checker == nil || checker.allowsScheduleTarget(target)) && s.requestAccessCurrent(ctx)
		}}
		sched, err := s.commands().updateSchedule(update)
		if err != nil {
			emitErr(err)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "schedule.update.response", map[string]any{
			"requestId": base.RequestID,
			"schedule":  visibleSchedule(sched),
			"error":     nil,
		})
	}
}

// parseScheduleUpdate reads a schedule.update.request request. A field that is absent stays as it is and a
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
	caller := s.wsPermissionCaller(ctx, sink)
	if err := s.commands().respondPermission(ctx, req.AgentID, req.RequestID, req.Response, caller); err != nil {
		reject(err.Error())
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.permission.respond.response", map[string]any{
		"agentId": req.AgentID, "requestId": req.RequestID,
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
	usedPiTranscript := false
	if s.recordIsPiBacked(mp.recordSnapshot()) {
		if file := pi.LocateSubagentSessionFile(sub, s.piSessionDir); file != "" {
			entries, _ = pi.LoadTimelineFromJSONL(file)
			usedPiTranscript = true
		}
	}
	if !usedPiTranscript {
		if native, ok := mp.session.(interface {
			SubagentTimeline(string, string) ([]sdk.TimelineEntry, error)
		}); ok {
			loaded, nativeErr := native.SubagentTimeline(req.ParentAgentID, req.SubagentID)
			if nativeErr != nil {
				transcriptError = nativeErr.Error()
			}
			entries = loaded
		}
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

func (s *Server) registerAgentWorktreeWorkspace(ctx context.Context, prj store.ProjectRecord, wtPath, verifiedBranch string, source *store.UntrustedSource) (store.WorkspaceRecord, error) {
	absWt, err := filepath.Abs(wtPath)
	if err == nil {
		wtPath = absWt
	}
	branch := verifiedBranch
	var branchPtr *string
	if verifiedBranch != "" {
		branchPtr = &branch
	} else if b, bErr := workspace.BranchName(ctx, wtPath); bErr == nil {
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
		UntrustedSource:        source,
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
	if verifiedBranch != "" {
		err = workspace.WithCheckoutMutation(ctx, prj.RootPath, func() error {
			if _, err := workspace.VerifyWorktreeBranch(ctx, wtPath, verifiedBranch); err != nil {
				return err
			}
			return s.store.UpsertWorkspace(wsRec)
		})
	} else {
		err = s.store.UpsertWorkspace(wsRec)
	}
	if err != nil {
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
